//go:build integration

package objectstore

// Step 2.7 of docs/archive/object-storage/plan.md: the spec's integration cases
// (docs/archive/object-storage/spec.md#integration-tests-testcontainers), run the
// same way on SeaweedFS and on Azurite.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// The catalog tables have the spec's required columns and status check.
const catalogDDL = `
CREATE SCHEMA testmod;
CREATE SCHEMA othermod;
CREATE TABLE testmod.uploads (
	upload_row_id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	public_id          uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
	object_key         text UNIQUE,
	status             text NOT NULL CHECK (status IN ('pending', 'recorded')),
	size_bytes         bigint NOT NULL CHECK (size_bytes > 0),
	checksum_algorithm text NOT NULL,
	checksum           bytea NOT NULL,
	content_type       text NOT NULL,
	created_at         timestamptz NOT NULL DEFAULT now(),
	recorded_at        timestamptz,
	system_updated_at  timestamptz NOT NULL DEFAULT now(),
	trace_id           varchar(32),
	CONSTRAINT chk_status_logic CHECK (
		(status = 'pending' AND object_key IS NULL AND recorded_at IS NULL) OR
		(status = 'recorded' AND object_key IS NOT NULL AND recorded_at IS NOT NULL))
);
CREATE TABLE othermod.files (LIKE testmod.uploads INCLUDING ALL);
`

var (
	uploadsPurpose = Purpose{
		Module: "testmod", Name: "uploads",
		MaxSize:      128 << 20,
		ContentTypes: []string{"application/octet-stream", "text/plain"},
		Checksums:    []Algorithm{SHA256},
		CatalogTable: "testmod.uploads", CatalogID: "upload_row_id",
	}
	// shortPurpose signs one-second URLs, to test expiry.
	shortPurpose = Purpose{
		Module: "testmod", Name: "short-lived",
		MaxSize:      1 << 20,
		ContentTypes: []string{"text/plain"},
		Checksums:    []Algorithm{SHA256},
		CatalogTable: "testmod.uploads", CatalogID: "upload_row_id",
		URLLifetime: time.Second,
	}
	// otherPurpose belongs to another module and shares the bucket.
	otherPurpose = Purpose{
		Module: "othermod", Name: "files",
		MaxSize:      1 << 20,
		ContentTypes: []string{"text/plain"},
		Checksums:    []Algorithm{SHA256},
		CatalogTable: "othermod.files", CatalogID: "upload_row_id",
	}
)

// hostEnv is one store host with every purpose opened on one bucket.
type hostEnv struct {
	name   string
	store  *Store
	raw    *blob.Bucket // the shared bucket, for assertions
	client *http.Client // a plain client that reaches the store
	// bindsUpload is true where the signed URL makes the store refuse a
	// body of the wrong size or checksum (S3); elsewhere record catches it.
	bindsUpload bool
	db          *pgxpool.Pool
}

func newRegistry(t *testing.T) *Registry {
	t.Helper()
	r := &Registry{}
	for _, p := range []Purpose{uploadsPurpose, shortPurpose, otherPurpose} {
		if err := r.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func catalogDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.EmptyDatabase(t).Pool(t)
	if _, err := pool.Exec(context.Background(), catalogDDL); err != nil {
		t.Fatal(err)
	}
	return pool
}

// openHost opens every purpose through openAll, as a service would, with
// one bucket URL for all of them.
func openHost(t *testing.T, name, bucketURL string, o openOptions, client *http.Client, binds bool) hostEnv {
	t.Helper()
	r := newRegistry(t)
	settings := map[string]string{}
	for _, p := range r.Purposes() {
		settings[SettingName("TEST_RUNNER", p)] = bucketURL
	}
	s, err := openAll(context.Background(), envconfig.FromMap(settings), "TEST_RUNNER", r, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return hostEnv{
		name: name, store: s, raw: s.buckets[uploadsPurpose.String()].blob,
		client: client, bindsUpload: binds, db: catalogDB(t),
	}
}

func seaweedHost(t *testing.T) hostEnv {
	sw := testutil.StartSeaweedFS(t)
	testutil.SetSeaweedFSCredentials(t)
	return openHost(t, "seaweedfs", sw.BucketURL(sw.NewBucket(t)), openOptions{}, http.DefaultClient, true)
}

func azuriteHost(t *testing.T) hostEnv {
	az := testutil.StartAzurite(t)
	ctx := context.Background()
	svc, err := service.NewClient(az.ServiceURL, az.Credential, &service.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: az.HTTPClient},
	})
	if err != nil {
		t.Fatal(err)
	}
	name := "c" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := svc.NewContainerClient(name).Create(ctx, nil); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(az.ServiceURL)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(u.Host)
	bucketURL := "azblob://" + name + "?storage_account=" + testutil.AzuriteAccount + "&domain=blob.localhost:" + port
	return openHost(t, "azurite", bucketURL,
		openOptions{httpClient: az.HTTPClient, azureCredential: az.Credential}, az.HTTPClient, false)
}

func TestObjectStore(t *testing.T) {
	for _, open := range []func(*testing.T) hostEnv{seaweedHost, azuriteHost} {
		h := open(t)
		t.Run(h.name, func(t *testing.T) { h.run(t) })
	}
}

func (h hostEnv) run(t *testing.T) {
	// An object that isn't civil-os's shares the bucket and must survive.
	ctx := context.Background()
	foreign := []byte(`{"name": "synthetic instance"}`)
	if err := h.raw.WriteAll(ctx, "instance-metadata.json", foreign, nil); err != nil {
		t.Fatal(err)
	}

	t.Run("upload, record and download", h.testRoundTrip)
	t.Run("64 MiB upload streams", h.testLarge)
	t.Run("wrong checksum", h.testWrongChecksum)
	t.Run("wrong size", h.testWrongSize)
	t.Run("expired URL", h.testExpired)
	t.Run("record twice and resume after the copy", h.testRecordTwice)
	t.Run("rolled-back record, then another upload", h.testRollback)
	t.Run("pending upload has no download", h.testPendingDownload)
	t.Run("unsupported checksum algorithm", h.testUnsupportedChecksum)
	t.Run("stale ETag fails the read and the copy", h.testETagPinning)
	t.Run("server-side write and read", h.testWriteRead)
	t.Run("ranged reads", h.testOpenAt)
	t.Run("purposes keep to their prefixes", h.testPrefixes)

	if got, err := h.raw.ReadAll(ctx, "instance-metadata.json"); err != nil || !bytes.Equal(got, foreign) {
		t.Errorf("object outside civil-os's prefixes changed: %q, %v", got, err)
	}
}

// --- helpers ---

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func randomBytes(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, seed))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// issue asks for an upload URL in its own committed transaction.
func (h hostEnv) issue(t *testing.T, p Purpose, size int64, contentType, checksumHex string) UploadTarget {
	t.Helper()
	ctx := context.Background()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	target, err := h.store.IssueUpload(ctx, tx, p, UploadRequest{
		Size: size, ContentType: contentType,
		Checksums: []DeclaredChecksum{{SHA256, checksumHex}},
		TraceID:   "0af7651916cd43dd8448eb211c80319c",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return target
}

// put sends exactly the signed request with body, and returns the status.
func (h hostEnv) put(t *testing.T, req SignedRequest, body []byte) int {
	t.Helper()
	r, err := http.NewRequestWithContext(context.Background(), req.Method, req.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range req.Headers {
		r.Header.Set(k, v)
	}
	res, err := h.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode >= 300 {
		t.Logf("%s %d: %.400s", req.Method, res.StatusCode, msg)
	}
	return res.StatusCode
}

// record runs the three record steps, committing MarkRecorded.
func (h hostEnv) record(t *testing.T, p Purpose, id uuid.UUID, featurePath, ext string) (string, error) {
	t.Helper()
	ctx := context.Background()
	key, err := h.store.VerifyAndCopy(ctx, h.db, p, id, featurePath, ext)
	if err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		return h.store.MarkRecorded(ctx, tx, p, id, key, "1bf7651916cd43dd8448eb211c80319c")
	})
	if err != nil {
		return "", err
	}
	if err := h.store.DeletePending(ctx, p, id); err != nil {
		t.Errorf("DeletePending: %v", err)
	}
	return key, nil
}

func (h hostEnv) exists(t *testing.T, key string) bool {
	t.Helper()
	ok, err := h.raw.Exists(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func (h hostEnv) status(t *testing.T, p Purpose, id uuid.UUID) (status, key string) {
	t.Helper()
	row, err := getRow(context.Background(), h.db, p, id)
	if err != nil {
		t.Fatal(err)
	}
	return row.status, row.objectKey
}

func wantCode(t *testing.T, err error, code connect.Code, contains string) {
	t.Helper()
	if err == nil || CodeOf(err) != code || !strings.Contains(err.Error(), contains) {
		t.Fatalf("error = %v (code %v), want %v containing %q", err, CodeOf(err), code, contains)
	}
}

// --- cases ---

func (h hostEnv) testRoundTrip(t *testing.T) {
	ctx := context.Background()
	body := []byte("synthetic,roll\n1,2\n")
	target := h.issue(t, uploadsPurpose, int64(len(body)), "Text/Plain", sha256Hex(body))
	if target.Single.Method != http.MethodPut || target.UploadID == uuid.Nil || target.CatalogID == 0 {
		t.Fatalf("target = %+v", target)
	}
	if d := time.Until(target.ExpiresAt); d < 14*time.Minute || d > 15*time.Minute {
		t.Errorf("expires in %s, want 15 minutes", d)
	}
	if got := h.put(t, target.Single, body); got >= 300 {
		t.Fatalf("PUT status %d", got)
	}
	pending := pendingKey(uploadsPurpose, target.UploadID)
	if !h.exists(t, pending) {
		t.Fatalf("no pending object at %s", pending)
	}

	feature := uuid.NewString()
	key, err := h.record(t, uploadsPurpose, target.UploadID, feature, "csv")
	if err != nil {
		t.Fatal(err)
	}
	if want := "testmod/uploads/" + feature + "/" + target.UploadID.String() + ".csv"; key != want {
		t.Errorf("key %q, want %q", key, want)
	}
	if got, err := h.raw.ReadAll(ctx, key); err != nil || !bytes.Equal(got, body) {
		t.Errorf("recorded object = %q, %v", got, err)
	}
	if h.exists(t, pending) {
		t.Error("pending object still there after record")
	}
	if status, k := h.status(t, uploadsPurpose, target.UploadID); status != statusRecorded || k != key {
		t.Errorf("row = %s %q", status, k)
	}
	var recordedAt *time.Time
	var ct string
	if err := h.db.QueryRow(ctx, `SELECT recorded_at, content_type FROM testmod.uploads WHERE public_id = $1`, target.UploadID).Scan(&recordedAt, &ct); err != nil {
		t.Fatal(err)
	}
	if recordedAt == nil || ct != "text/plain" {
		t.Errorf("recorded_at %v, content_type %q", recordedAt, ct)
	}

	dl, err := h.store.IssueDownload(ctx, h.db, uploadsPurpose, target.UploadID, "Roll 2026 é.csv")
	if err != nil {
		t.Fatal(err)
	}
	if dl.Checksum.Hex() != sha256Hex(body) || dl.Checksum.Algorithm != SHA256 {
		t.Errorf("download checksum %s %s", dl.Checksum.Algorithm, dl.Checksum.Hex())
	}
	req, _ := http.NewRequestWithContext(ctx, dl.Request.Method, dl.Request.URL, nil)
	for k, v := range dl.Request.Headers {
		req.Header.Set(k, v)
	}
	res, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !bytes.Equal(got, body) {
		t.Fatalf("download %d: %q", res.StatusCode, got)
	}
	if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "Roll%202026%20%C3%A9.csv") {
		t.Errorf("Content-Disposition = %q", cd)
	}
}

func (h hostEnv) testLarge(t *testing.T) {
	body := randomBytes(64<<20, 64)
	target := h.issue(t, uploadsPurpose, int64(len(body)), "application/octet-stream", sha256Hex(body))
	if got := h.put(t, target.Single, body); got >= 300 {
		t.Fatalf("PUT status %d", got)
	}
	key, err := h.record(t, uploadsPurpose, target.UploadID, "large", "bin")
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := h.raw.Attributes(context.Background(), key)
	if err != nil || attrs.Size != int64(len(body)) {
		t.Errorf("recorded object: %v, %v", attrs, err)
	}
}

// refusedOrCaught checks a bad upload is refused by the store where the URL
// binds it, and otherwise by record, which deletes it. Either way the row
// stays pending and nothing reaches a permanent key.
func (h hostEnv) refusedOrCaught(t *testing.T, target UploadTarget, body []byte, reason string) {
	t.Helper()
	status := h.put(t, target.Single, body)
	if h.bindsUpload && status < 300 {
		t.Fatalf("store accepted the upload (%d), but the URL binds it", status)
	}
	if !h.bindsUpload && status >= 300 {
		t.Fatalf("PUT status %d; this host can't bind the upload, so it should accept it", status)
	}
	_, err := h.record(t, uploadsPurpose, target.UploadID, "bad", "")
	if status < 300 {
		wantCode(t, err, connect.CodeFailedPrecondition, reason)
	} else {
		wantCode(t, err, connect.CodeFailedPrecondition, "not found in the store")
	}
	if h.exists(t, pendingKey(uploadsPurpose, target.UploadID)) {
		t.Error("bad upload left at its pending key")
	}
	if s, _ := h.status(t, uploadsPurpose, target.UploadID); s != statusPending {
		t.Errorf("row is %s", s)
	}
	if keys := h.list(t, "testmod/uploads/bad/"); len(keys) != 0 {
		t.Errorf("bad upload copied: %v", keys)
	}
}

func (h hostEnv) testWrongChecksum(t *testing.T) {
	body := []byte("synthetic body A")
	other := []byte("synthetic body B") // same length
	target := h.issue(t, uploadsPurpose, int64(len(body)), "text/plain", sha256Hex(other))
	h.refusedOrCaught(t, target, body, "doesn't match its declared sha256 checksum")
}

func (h hostEnv) testWrongSize(t *testing.T) {
	body := []byte("synthetic body, one byte longer than declared")
	target := h.issue(t, uploadsPurpose, int64(len(body)-1), "text/plain", sha256Hex(body[:len(body)-1]))
	h.refusedOrCaught(t, target, body, "declared")
}

func (h hostEnv) testExpired(t *testing.T) {
	body := []byte("synthetic, too late")
	target := h.issue(t, shortPurpose, int64(len(body)), "text/plain", sha256Hex(body))
	time.Sleep(2500 * time.Millisecond)
	if got := h.put(t, target.Single, body); got != http.StatusForbidden {
		t.Errorf("PUT after expiry: status %d, want 403", got)
	}
	if h.exists(t, pendingKey(shortPurpose, target.UploadID)) {
		t.Error("expired URL stored an object")
	}
}

func (h hostEnv) testRecordTwice(t *testing.T) {
	ctx := context.Background()
	body := []byte("synthetic, recorded twice")
	target := h.issue(t, uploadsPurpose, int64(len(body)), "text/plain", sha256Hex(body))
	if got := h.put(t, target.Single, body); got >= 300 {
		t.Fatalf("PUT status %d", got)
	}
	// A crash between the copy and the row update: VerifyAndCopy ran, the
	// row is still pending, and a restarted job runs it again.
	key, err := h.store.VerifyAndCopy(ctx, h.db, uploadsPurpose, target.UploadID, "twice", "")
	if err != nil {
		t.Fatal(err)
	}
	first, err := h.raw.Attributes(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // so a second copy would change the modification time
	again, err := h.record(t, uploadsPurpose, target.UploadID, "twice", "")
	if err != nil || again != key {
		t.Fatalf("resumed record = %q, %v; want %q", again, err, key)
	}
	second, err := h.raw.Attributes(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if !second.ModTime.Equal(first.ModTime) || second.ETag != first.ETag {
		t.Errorf("object copied again: %v/%s then %v/%s", first.ModTime, first.ETag, second.ModTime, second.ETag)
	}
	// Recording a recorded upload changes nothing.
	if k, err := h.record(t, uploadsPurpose, target.UploadID, "twice", ""); err != nil || k != key {
		t.Errorf("record again = %q, %v", k, err)
	}
	if n := len(h.list(t, "testmod/uploads/twice/")); n != 1 {
		t.Errorf("%d permanent objects, want 1", n)
	}
}

func (h hostEnv) testRollback(t *testing.T) {
	ctx := context.Background()
	feature := "rolled-back-" + uuid.NewString()
	body := []byte("synthetic, first attempt")
	first := h.issue(t, uploadsPurpose, int64(len(body)), "text/plain", sha256Hex(body))
	if got := h.put(t, first.Single, body); got >= 300 {
		t.Fatalf("PUT status %d", got)
	}
	key1, err := h.store.VerifyAndCopy(ctx, h.db, uploadsPurpose, first.UploadID, feature, "")
	if err != nil {
		t.Fatal(err)
	}
	// The feature's own validation fails after MarkRecorded, and its
	// transaction rolls back.
	errValidation := errors.New("synthetic validation failure")
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := h.store.MarkRecorded(ctx, tx, uploadsPurpose, first.UploadID, key1, ""); err != nil {
			return err
		}
		return errValidation
	})
	if !errors.Is(err, errValidation) {
		t.Fatal(err)
	}

	corrected := []byte("synthetic, second attempt, corrected")
	second := h.issue(t, uploadsPurpose, int64(len(corrected)), "text/plain", sha256Hex(corrected))
	if got := h.put(t, second.Single, corrected); got >= 300 {
		t.Fatalf("PUT status %d", got)
	}
	key2, err := h.record(t, uploadsPurpose, second.UploadID, feature, "")
	if err != nil {
		t.Fatal(err)
	}
	if key2 == key1 {
		t.Fatalf("second upload reused the first's key %s", key1)
	}
	if got, _ := h.raw.ReadAll(ctx, key2); !bytes.Equal(got, corrected) {
		t.Errorf("second object = %q", got)
	}
	if got, _ := h.raw.ReadAll(ctx, key1); !bytes.Equal(got, body) {
		t.Errorf("first copy = %q, want it left as it was", got)
	}
	if s, _ := h.status(t, uploadsPurpose, first.UploadID); s != statusPending {
		t.Errorf("first row is %s, want pending (unrecorded orphan copy)", s)
	}
}

func (h hostEnv) testPendingDownload(t *testing.T) {
	ctx := context.Background()
	body := []byte("synthetic, never recorded")
	target := h.issue(t, uploadsPurpose, int64(len(body)), "text/plain", sha256Hex(body))
	h.put(t, target.Single, body)
	_, err := h.store.IssueDownload(ctx, h.db, uploadsPurpose, target.UploadID, "")
	wantCode(t, err, connect.CodeFailedPrecondition, "not recorded")
	_, err = h.store.IssueDownload(ctx, h.db, uploadsPurpose, uuid.New(), "")
	wantCode(t, err, connect.CodeNotFound, "not found")
}

func (h hostEnv) testUnsupportedChecksum(t *testing.T) {
	restore := registerTestAlgorithm("test-fake", 4)
	defer restore()
	tx, err := h.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	_, err = h.store.IssueUpload(context.Background(), tx, uploadsPurpose, UploadRequest{
		Size: 1, ContentType: "text/plain", Checksums: []DeclaredChecksum{{"test-fake", "0a0b0c0d"}},
	})
	var unsupported *UnsupportedChecksumError
	if !errors.As(err, &unsupported) || !slices.Equal(unsupported.Accepted, []Algorithm{SHA256}) {
		t.Fatalf("IssueUpload = %v, want UnsupportedChecksum listing sha256", err)
	}
}

func (h hostEnv) testETagPinning(t *testing.T) {
	ctx := context.Background()
	b := h.store.buckets[uploadsPurpose.String()]
	key := pendingKey(uploadsPurpose, uuid.New())
	if err := h.raw.WriteAll(ctx, key, []byte("synthetic v1"), nil); err != nil {
		t.Fatal(err)
	}
	v1, err := h.raw.Attributes(ctx, key)
	if err != nil || v1.ETag == "" {
		t.Fatalf("attributes: %v, %v", v1, err)
	}
	// The pinned read and copy work while the object is unchanged.
	if _, err := h.store.hash(ctx, b, key, v1.ETag, SHA256); err != nil {
		t.Fatalf("read pinned to the current ETag: %v", err)
	}
	if err := h.raw.WriteAll(ctx, key, []byte("synthetic v2"), nil); err != nil {
		t.Fatal(err)
	}
	_, err = h.store.hash(ctx, b, key, v1.ETag, SHA256)
	wantCode(t, err, connect.CodeFailedPrecondition, "changed while it was being checked")
	dst := "testmod/uploads/pinned/" + uuid.NewString()
	err = h.raw.Copy(ctx, dst, key, &blob.CopyOptions{BeforeCopy: b.host.copyIfMatch(v1.ETag)})
	if gcerrors.Code(err) != gcerrors.FailedPrecondition {
		t.Fatalf("copy pinned to a stale ETag = %v, want FailedPrecondition", err)
	}
	if h.exists(t, dst) {
		t.Error("copy with a stale ETag wrote its destination")
	}
}

func (h hostEnv) testWriteRead(t *testing.T) {
	ctx := context.Background()
	key, err := RecordedKey(uploadsPurpose, "exports", uuid.New(), "txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Write(ctx, uploadsPurpose, key, "text/plain", strings.NewReader("synthetic export")); err != nil {
		t.Fatal(err)
	}
	r, err := h.store.Read(ctx, uploadsPurpose, key)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "synthetic export" {
		t.Errorf("read %q", got)
	}
	err = h.store.Write(ctx, uploadsPurpose, key, "text/plain", strings.NewReader("overwrite"))
	wantCode(t, err, connect.CodeFailedPrecondition, "write")
	if got, _ := h.raw.ReadAll(ctx, key); string(got) != "synthetic export" {
		t.Errorf("recorded object overwritten: %q", got)
	}
}

func (h hostEnv) testOpenAt(t *testing.T) {
	ctx := context.Background()
	key, err := RecordedKey(uploadsPurpose, "ranged", uuid.New(), "bin")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.store.OpenAt(ctx, uploadsPurpose, key)
	wantCode(t, err, connect.CodeNotFound, "open")

	body := randomBytes(2*readAheadSize+100, 7)
	if err := h.store.Write(ctx, uploadsPurpose, key, "application/octet-stream", bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	r, err := h.store.OpenAt(ctx, uploadsPurpose, key)
	if err != nil {
		t.Fatal(err)
	}
	if r.Size() != int64(len(body)) {
		t.Errorf("size %d, want %d", r.Size(), len(body))
	}
	for _, c := range []struct{ off, n int }{
		{len(body) - 8, 8}, {0, 4}, {readAheadSize - 5, 50}, {10, 2 * readAheadSize},
	} {
		p := make([]byte, c.n)
		if _, err := r.ReadAt(p, int64(c.off)); err != nil || !bytes.Equal(p, body[c.off:c.off+c.n]) {
			t.Errorf("%d bytes at %d: %v, or the bytes differ", c.n, c.off, err)
		}
	}

	_, err = h.store.OpenAt(ctx, uploadsPurpose, pendingKey(uploadsPurpose, uuid.New()))
	if err == nil || CodeOf(err) == connect.CodeNotFound {
		t.Errorf("opening a key outside the purpose: %v", err)
	}

	// A reader never mixes two versions of an object.
	if err := h.raw.WriteAll(ctx, key, randomBytes(len(body), 8), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadAt(make([]byte, 10), 0); err == nil {
		t.Error("read a changed object")
	}
}

func (h hostEnv) testPrefixes(t *testing.T) {
	body := []byte("synthetic, other module")
	target := h.issue(t, otherPurpose, int64(len(body)), "text/plain", sha256Hex(body))
	if u, err := url.Parse(target.Single.URL); err != nil || !strings.HasSuffix(u.Path, "/pending/othermod/files/"+target.UploadID.String()) {
		t.Errorf("other purpose's URL %s isn't under its pending prefix", target.Single.URL)
	}
	if got := h.put(t, target.Single, body); got >= 300 {
		t.Fatalf("PUT status %d", got)
	}
	key, err := h.record(t, otherPurpose, target.UploadID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "othermod/files/") {
		t.Errorf("key %q", key)
	}
	// Every object in the bucket is under one purpose's prefixes, or is
	// the foreign object written at the start.
	for _, k := range h.list(t, "") {
		if k == "instance-metadata.json" {
			continue
		}
		owners := 0
		for _, p := range []Purpose{uploadsPurpose, shortPurpose, otherPurpose} {
			if ownsKey(p, k) {
				owners++
			}
		}
		if owners != 1 {
			t.Errorf("key %q is under %d purposes' prefixes", k, owners)
		}
	}
	// One purpose's upload ID means nothing to another.
	_, err = h.store.VerifyAndCopy(context.Background(), h.db, uploadsPurpose, target.UploadID, "", "")
	wantCode(t, err, connect.CodeNotFound, "not found")
}

func (h hostEnv) list(t *testing.T, prefix string) []string {
	t.Helper()
	var keys []string
	it := h.raw.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := it.Next(context.Background())
		if errors.Is(err, io.EOF) {
			return keys
		}
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, obj.Key)
	}
}

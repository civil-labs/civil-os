package objectstore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gocloud.dev/blob/s3blob"

	"github.com/civil-labs/civil-os/internal/envconfig"
)

// offlineS3Signer presigns against an endpoint nothing listens on:
// presigning needs no network.
func offlineS3Signer(t *testing.T) s3Signer {
	t.Helper()
	client := s3.New(s3.Options{
		Region:                     "us-east-1",
		BaseEndpoint:               aws.String("http://s3.invalid:8333"),
		UsePathStyle:               true,
		Credentials:                credentials.NewStaticCredentialsProvider("test-key", "test-secret", ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	})
	b, err := s3blob.OpenBucket(context.Background(), client, "civil-os-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return s3Signer{bucket: b}
}

func TestS3SignPut(t *testing.T) {
	sum := sha256.Sum256([]byte("synthetic"))
	req, err := offlineS3Signer(t).signPut(context.Background(), "pending/assessment/roll-uploads/x", putParams{
		contentType: "text/csv",
		size:        9,
		checksum:    Checksum{SHA256, sum[:]},
		lifetime:    15 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != http.MethodPut {
		t.Errorf("method %q", req.Method)
	}
	if len(req.Headers) != 1 || req.Headers["Content-Type"] != "text/csv" {
		t.Errorf("headers = %v, want Content-Type only", req.Headers)
	}
	u, err := url.Parse(req.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/civil-os-test/pending/assessment/roll-uploads/x" {
		t.Errorf("path %q", u.Path)
	}
	q := u.Query()
	if got := q.Get("X-Amz-SignedHeaders"); got != "content-length;content-type;host" {
		t.Errorf("signed headers %q", got)
	}
	if got, want := q.Get("X-Amz-Checksum-Sha256"), base64.StdEncoding.EncodeToString(sum[:]); got != want {
		t.Errorf("checksum %q, want %q", got, want)
	}
	if got := q.Get("X-Amz-Expires"); got != "900" {
		t.Errorf("expires %q, want 900", got)
	}
}

func TestS3SignGet(t *testing.T) {
	s := offlineS3Signer(t)
	req, err := s.signGet(context.Background(), "assessment/roll-uploads/x", getParams{fileName: "Roll 2026 é.parquet", lifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(req.URL)
	if req.Method != http.MethodGet || len(req.Headers) != 0 {
		t.Errorf("request = %+v", req)
	}
	cd := u.Query().Get("response-content-disposition")
	if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "filename*=utf-8''Roll%202026%20%C3%A9.parquet") {
		t.Errorf("response-content-disposition = %q", cd)
	}

	req, err = s.signGet(context.Background(), "k", getParams{lifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(req.URL, "response-content-disposition") {
		t.Errorf("no file name, but URL sets a disposition: %s", req.URL)
	}
}

// fakeKeySource counts fetches and hands out distinct (empty) credentials.
type fakeKeySource struct {
	mu    sync.Mutex
	calls []service.KeyInfo
	err   error
}

func (f *fakeKeySource) GetUserDelegationCredential(_ context.Context, info service.KeyInfo, _ *service.GetUserDelegationCredentialOptions) (*service.UserDelegationCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, info)
	if f.err != nil {
		return nil, f.err
	}
	return new(service.UserDelegationCredential), nil
}

func TestDelegationKeyCache(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	src := &fakeKeySource{}
	c := &delegationKeyCache{source: src, now: func() time.Time { return now }}
	ctx := context.Background()

	first, err := c.get(ctx, DefaultURLLifetime)
	if err != nil {
		t.Fatal(err)
	}
	if got := *src.calls[0].Start; got != "2026-01-02T02:59:05Z" {
		t.Errorf("key start %s, want five minutes back", got)
	}
	if got := *src.calls[0].Expiry; got != "2026-01-02T04:04:05Z" {
		t.Errorf("key expiry %s, want an hour on", got)
	}

	// Reused while a 15-minute SAS (plus skew) still ends before the key.
	now = now.Add(delegationKeyLifetime - DefaultURLLifetime - clockSkew - time.Second)
	if again, _ := c.get(ctx, DefaultURLLifetime); again != first || len(src.calls) != 1 {
		t.Fatalf("key not reused: %d fetches", len(src.calls))
	}
	// A shorter SAS still fits a little later.
	now = now.Add(2 * time.Second)
	if again, _ := c.get(ctx, time.Minute); again != first || len(src.calls) != 1 {
		t.Fatalf("key not reused for a short SAS: %d fetches", len(src.calls))
	}
	// Renewed once a 15-minute SAS could outlive it.
	renewed, err := c.get(ctx, DefaultURLLifetime)
	if err != nil {
		t.Fatal(err)
	}
	if renewed == first || len(src.calls) != 2 {
		t.Fatalf("key not renewed: %d fetches", len(src.calls))
	}

	// A failed fetch is an error, and the next call tries again.
	src.err = errors.New("synthetic failure")
	now = now.Add(time.Hour)
	if _, err := c.get(ctx, DefaultURLLifetime); err == nil || CodeOf(err) != connect.CodeInternal {
		t.Errorf("failed fetch: %v", err)
	}
	src.err = nil
	if _, err := c.get(ctx, DefaultURLLifetime); err != nil || len(src.calls) != 4 {
		t.Errorf("retry after failure: %v, %d fetches", err, len(src.calls))
	}
}

func TestOpenBucketRefuses(t *testing.T) {
	t.Setenv("AZURE_STORAGE_ACCOUNT", "devstoreaccount1")
	ctx := context.Background()
	for raw, want := range map[string]string{
		"gs://civil-os-test":                "unsupported bucket URL scheme",
		"file:///tmp/x":                     "unsupported bucket URL scheme",
		"mem://":                            "unsupported bucket URL scheme",
		"s3://bucket/some/key":              "has a path",
		"azblob://c?localemu=true":          `unsupported parameter "localemu"`,
		"azblob://c?domain=localhost:10000": "path-style",
		"azblob://c?domain=127.0.0.1:10000": "path-style",
		"azblob://c?domain=a&domain=b":      "more than once",
		"azblob://c?protocol=ftp":           "invalid protocol",
	} {
		if _, err := openBucket(ctx, raw, openOptions{azureCredential: nilCredential{}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("openBucket(%q) = %v, want an error containing %q", raw, err, want)
		}
	}
}

func TestOpenAllNamesEverySetting(t *testing.T) {
	var r Registry
	a, b, c := testPurpose(), testPurpose(), testPurpose()
	b.Name, c.Name = "exports", "certificates"
	for _, p := range []Purpose{a, b, c} {
		if err := r.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	env := envconfig.FromMap(map[string]string{
		"CIVIL_OS_WRITER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL": "gs://civil-os-test",
	})
	_, err := openAll(context.Background(), env, envconfig.Writer, &r, openOptions{})
	if err == nil || !strings.Contains(err.Error(), "CIVIL_OS_WRITER_ASSESSMENT_EXPORTS_BUCKET_URL") ||
		!strings.Contains(err.Error(), "CIVIL_OS_WRITER_ASSESSMENT_CERTIFICATES_BUCKET_URL") {
		t.Errorf("missing settings: %v", err)
	}

	env = envconfig.FromMap(map[string]string{
		"CIVIL_OS_WRITER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL": "gs://civil-os-test",
		"CIVIL_OS_WRITER_ASSESSMENT_EXPORTS_BUCKET_URL":      "s3://civil-os-test/x",
		"CIVIL_OS_WRITER_ASSESSMENT_CERTIFICATES_BUCKET_URL": "azblob://c?nope=1",
	})
	_, err = openAll(context.Background(), env, envconfig.Writer, &r, openOptions{})
	for _, want := range []string{
		"CIVIL_OS_WRITER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL: unsupported bucket URL scheme",
		"CIVIL_OS_WRITER_ASSESSMENT_EXPORTS_BUCKET_URL: bucket URL s3://civil-os-test has a path",
		"CIVIL_OS_WRITER_ASSESSMENT_CERTIFICATES_BUCKET_URL: azblob URL: unsupported parameter",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("unopenable settings: %v, want it to contain %q", err, want)
		}
	}
}

// nilCredential stands in for DefaultAzureCredential in tests that never
// reach the network.
type nilCredential struct{}

func (nilCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{}, errors.New("no credential in unit tests")
}

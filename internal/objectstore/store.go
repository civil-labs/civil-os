package objectstore

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
)

// UploadRequest is what a client declares when it asks for an upload URL.
type UploadRequest struct {
	Size        int64
	ContentType string
	Checksums   []DeclaredChecksum
	// TraceID goes in the catalog row's trace_id, as on every table.
	TraceID string
}

// UploadTarget is where and how the client uploads.
type UploadTarget struct {
	// UploadID is the catalog row's public_id: the client passes it to the
	// feature's RPC that uses the upload.
	UploadID uuid.UUID
	// CatalogID is the row's bigint ID, for the feature's own columns and
	// foreign keys.
	CatalogID int64
	ExpiresAt time.Time
	// Single is one PUT with the whole file, the only method today.
	Single SignedRequest
}

// DownloadTarget is a signed GET for a recorded object.
type DownloadTarget struct {
	Request   SignedRequest
	ExpiresAt time.Time
	// Checksum is as recorded, so the client can check what it downloaded.
	Checksum Checksum
}

// handle returns the registered purpose and its bucket.
func (s *Store) handle(p Purpose) (Purpose, *bucket, error) {
	reg, ok := s.registry.lookup(p.Module, p.Name)
	if !ok {
		return Purpose{}, nil, newError(connect.CodeInternal, "purpose %s is not registered", p)
	}
	b, ok := s.buckets[reg.String()]
	if !ok {
		return Purpose{}, nil, newError(connect.CodeInternal, "purpose %s has no open bucket", p)
	}
	return reg, b, nil
}

// IssueUpload validates the request against the purpose, inserts a pending
// catalog row in tx, and signs a PUT for its pending key. The feature
// authorizes the call first and may fill its own columns in the same tx.
//
// A size outside 1 to the purpose's maximum, a content type the purpose
// doesn't accept, or a bad checksum is InvalidArgument; a request with no
// accepted checksum algorithm is an *UnsupportedChecksumError.
func (s *Store) IssueUpload(ctx context.Context, tx pgx.Tx, p Purpose, req UploadRequest) (UploadTarget, error) {
	p, b, err := s.handle(p)
	if err != nil {
		return UploadTarget{}, err
	}
	if req.Size < 1 || req.Size > p.MaxSize {
		return UploadTarget{}, newError(connect.CodeInvalidArgument, "size %d must be from 1 to %d bytes", req.Size, p.MaxSize)
	}
	ct := strings.ToLower(strings.TrimSpace(req.ContentType))
	if !slices.Contains(p.ContentTypes, ct) {
		return UploadTarget{}, newError(connect.CodeInvalidArgument, "content type %q is not accepted; accepted: %s", req.ContentType, strings.Join(p.ContentTypes, ", "))
	}
	checksum, err := chooseChecksum(p, req.Checksums)
	if err != nil {
		return UploadTarget{}, err
	}
	// The row comes first, so the URL names its upload ID. If signing then
	// fails, the row is a pending row that never gets an upload.
	id, uploadID, err := insertPending(ctx, tx, p, req.Size, checksum, ct, req.TraceID)
	if err != nil {
		return UploadTarget{}, err
	}
	lifetime := p.urlLifetime()
	expires := s.now().Add(lifetime)
	signed, err := b.signer.signPut(ctx, pendingKey(p, uploadID), putParams{
		contentType: ct,
		size:        req.Size,
		checksum:    checksum,
		lifetime:    lifetime,
	})
	if err != nil {
		return UploadTarget{}, err
	}
	return UploadTarget{UploadID: uploadID, CatalogID: id, ExpiresAt: expires, Single: signed}, nil
}

// IssueDownload signs a GET for a recorded upload. fileName, if set, is the
// name the browser saves it as. A missing row is NotFound; a pending one
// has no download and is FailedPrecondition.
func (s *Store) IssueDownload(ctx context.Context, q Querier, p Purpose, uploadID uuid.UUID, fileName string) (DownloadTarget, error) {
	p, b, err := s.handle(p)
	if err != nil {
		return DownloadTarget{}, err
	}
	row, err := getRow(ctx, q, p, uploadID)
	if err != nil {
		return DownloadTarget{}, err
	}
	if row.status != statusRecorded {
		return DownloadTarget{}, newError(connect.CodeFailedPrecondition, "upload %s is not recorded", uploadID)
	}
	lifetime := p.urlLifetime()
	expires := s.now().Add(lifetime)
	signed, err := b.signer.signGet(ctx, row.objectKey, getParams{fileName: fileName, lifetime: lifetime})
	if err != nil {
		return DownloadTarget{}, err
	}
	return DownloadTarget{Request: signed, ExpiresAt: expires, Checksum: row.checksum}, nil
}

// RecordedKey returns the permanent key for an object of the purpose, for
// server-side producers that write with Write. It always ends with the
// upload ID; featurePath is built from public IDs and may be empty, and ext
// is an optional extension without its dot.
func RecordedKey(p Purpose, featurePath string, uploadID uuid.UUID, ext string) (string, error) {
	return recordedKey(p, featurePath, uploadID, ext)
}

// Read opens a recorded object of the purpose for a server-side reader.
// Keys outside the purpose's recorded prefix are refused.
func (s *Store) Read(ctx context.Context, p Purpose, key string) (io.ReadCloser, error) {
	p, b, err := s.handle(p)
	if err != nil {
		return nil, err
	}
	if err := checkRecordedKey(p, key); err != nil {
		return nil, err
	}
	r, err := b.blob.NewReader(ctx, key, nil)
	if err != nil {
		return nil, storeError(err, "read %s", key)
	}
	return r, nil
}

// Write stores a new object for a server-side producer, such as an export
// job writing a file it then offers for download. Recorded objects are
// immutable: a key that already exists is FailedPrecondition where the host
// can check, and keys outside the purpose's recorded prefix are refused.
func (s *Store) Write(ctx context.Context, p Purpose, key, contentType string, r io.Reader) error {
	p, b, err := s.handle(p)
	if err != nil {
		return err
	}
	if err := checkRecordedKey(p, key); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w, err := b.blob.NewWriter(ctx, key, &blob.WriterOptions{ContentType: contentType, IfNotExist: true})
	if err != nil {
		return storeError(err, "write %s", key)
	}
	if _, err := io.Copy(w, r); err != nil {
		cancel() // abandon the write rather than store a partial object
		w.Close()
		return wrapError(connect.CodeInternal, err, "write %s", key)
	}
	if err := w.Close(); err != nil {
		return storeError(err, "write %s", key)
	}
	return nil
}

// checkRecordedKey refuses a key outside the purpose's recorded prefix, or
// one that could step out of it.
func checkRecordedKey(p Purpose, key string) error {
	rest, ok := strings.CutPrefix(key, recordedPrefix(p))
	if !ok || rest == "" {
		return newError(connect.CodeInternal, "key %q is outside %s's recorded prefix", key, p)
	}
	return checkFeaturePath(rest)
}

// storeError maps a gocloud error to the package's codes.
func storeError(err error, format string, args ...any) error {
	switch gcerrors.Code(err) {
	case gcerrors.NotFound:
		return wrapError(connect.CodeNotFound, err, format, args...)
	case gcerrors.FailedPrecondition:
		return wrapError(connect.CodeFailedPrecondition, err, format, args...)
	}
	return wrapError(connect.CodeInternal, err, format, args...)
}

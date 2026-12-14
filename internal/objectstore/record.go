package objectstore

import (
	"bytes"
	"context"
	"io"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
)

// Recording follows docs/archive/object-storage/spec.md#recording, split so no
// database transaction stays open while a file is hashed:
//
//  1. VerifyAndCopy, outside any transaction: check the pending object's
//     size and checksum by streaming it, and copy it to its permanent key.
//  2. MarkRecorded, in the feature's transaction, with whatever the feature
//     writes.
//  3. DeletePending, after that transaction commits. If it fails, log it:
//     the pending/ lifecycle rule removes the object.
//
// Every step is safe to run again, and a job that restarts may resume
// anywhere. VerifyAndCopy reads the whole object, up to 5000 MiB, so
// features that record large files do it in a job, not in a request.

// VerifyAndCopy checks a pending upload and copies it to its permanent key,
// which it returns. featurePath and ext make the key, as for RecordedKey.
//
// A row already recorded returns its key and does nothing else. A missing
// row is NotFound. A pending object that is missing, or whose size or
// checksum differs from the declared ones, is FailedPrecondition; a
// mismatched object is deleted so it can never be recorded. An object
// already at the permanent key can only be this upload's, copied by an
// earlier attempt, so it is reused if its size matches.
//
// The read and the copy are both pinned to the ETag seen when the object
// was first inspected, so the bytes copied are the bytes checked even if
// the client uploads again while its URL is still valid.
func (s *Store) VerifyAndCopy(ctx context.Context, q Querier, p Purpose, uploadID uuid.UUID, featurePath, ext string) (string, error) {
	p, b, err := s.handle(p)
	if err != nil {
		return "", err
	}
	row, err := getRow(ctx, q, p, uploadID)
	if err != nil {
		return "", err
	}
	if row.status == statusRecorded {
		return row.objectKey, nil
	}
	key, err := recordedKey(p, featurePath, uploadID, ext)
	if err != nil {
		return "", err
	}
	pk := pendingKey(p, uploadID)

	attrs, err := b.blob.Attributes(ctx, pk)
	if gcerrors.Code(err) == gcerrors.NotFound {
		// A racing attempt may have recorded it and deleted the pending
		// object since the row was read.
		if again, err := getRow(ctx, q, p, uploadID); err == nil && again.status == statusRecorded {
			return again.objectKey, nil
		}
		return "", newError(connect.CodeFailedPrecondition, "upload %s not found in the store", uploadID)
	}
	if err != nil {
		return "", storeError(err, "inspect upload %s", uploadID)
	}
	if attrs.Size != row.size {
		s.deleteQuietly(ctx, b, pk)
		return "", newError(connect.CodeFailedPrecondition, "upload %s is %d bytes, declared %d", uploadID, attrs.Size, row.size)
	}

	sum, err := s.hash(ctx, b, pk, attrs.ETag, row.checksum.Algorithm)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(sum, row.checksum.Value) {
		s.deleteQuietly(ctx, b, pk)
		return "", newError(connect.CodeFailedPrecondition, "upload %s doesn't match its declared %s checksum", uploadID, row.checksum.Algorithm)
	}

	existing, err := b.blob.Attributes(ctx, key)
	switch {
	case err == nil && existing.Size == row.size:
		return key, nil // copied by an earlier attempt
	case err == nil:
		return "", newError(connect.CodeInternal, "%s already holds %d bytes, but upload %s is %d", key, existing.Size, uploadID, row.size)
	case gcerrors.Code(err) != gcerrors.NotFound:
		return "", storeError(err, "inspect %s", key)
	}
	var opts *blob.CopyOptions
	if attrs.ETag != "" {
		opts = &blob.CopyOptions{BeforeCopy: b.host.copyIfMatch(attrs.ETag)}
	}
	if err := b.blob.Copy(ctx, key, pk, opts); err != nil {
		if gcerrors.Code(err) == gcerrors.FailedPrecondition {
			return "", wrapError(connect.CodeFailedPrecondition, err, "upload %s changed while it was being checked; record it again", uploadID)
		}
		return "", storeError(err, "copy upload %s to %s", uploadID, key)
	}
	return key, nil
}

// hash streams an object and returns its digest. A non-empty etag pins the
// read to that version of the object.
func (s *Store) hash(ctx context.Context, b *bucket, key, etag string, alg Algorithm) ([]byte, error) {
	var opts *blob.ReaderOptions
	if etag != "" {
		opts = &blob.ReaderOptions{BeforeRead: b.host.readIfMatch(etag)}
	}
	r, err := b.blob.NewReader(ctx, key, opts)
	if err != nil {
		if gcerrors.Code(err) == gcerrors.FailedPrecondition {
			return nil, wrapError(connect.CodeFailedPrecondition, err, "%s changed while it was being checked; record it again", key)
		}
		return nil, storeError(err, "read %s", key)
	}
	defer r.Close()
	h := alg.newHash()
	if _, err := io.Copy(h, r); err != nil {
		return nil, wrapError(connect.CodeInternal, err, "read %s", key)
	}
	return h.Sum(nil), nil
}

// deleteQuietly deletes a pending object that can never be recorded. If it
// fails, the pending/ lifecycle rule removes it.
func (s *Store) deleteQuietly(ctx context.Context, b *bucket, key string) {
	_ = b.blob.Delete(ctx, key)
}

// MarkRecorded records the upload under key, in the feature's transaction,
// so the row is recorded together with whatever the feature writes. key is
// what VerifyAndCopy returned. A row already recorded under the same key is
// a no-op; under another key it is Internal.
func (s *Store) MarkRecorded(ctx context.Context, tx pgx.Tx, p Purpose, uploadID uuid.UUID, key, traceID string) error {
	p, _, err := s.handle(p)
	if err != nil {
		return err
	}
	if err := checkRecordedKey(p, key); err != nil {
		return err
	}
	if base, _, _ := strings.Cut(key[strings.LastIndexByte(key, '/')+1:], "."); base != uploadID.String() {
		return newError(connect.CodeInternal, "key %q isn't upload %s's", key, uploadID)
	}
	changed, err := markRecorded(ctx, tx, p, uploadID, key, traceID)
	if err != nil || changed {
		return err
	}
	row, err := getRow(ctx, tx, p, uploadID)
	if err != nil {
		return err
	}
	if row.status == statusRecorded && row.objectKey == key {
		return nil
	}
	return newError(connect.CodeInternal, "upload %s is %s under %q, not %q", uploadID, row.status, row.objectKey, key)
}

// DeletePending deletes an upload's pending object. Call it after the
// transaction that ran MarkRecorded commits; an object already gone is not
// an error. If it fails, log it and go on: the pending/ lifecycle rule
// removes the object.
func (s *Store) DeletePending(ctx context.Context, p Purpose, uploadID uuid.UUID) error {
	p, b, err := s.handle(p)
	if err != nil {
		return err
	}
	if err := b.blob.Delete(ctx, pendingKey(p, uploadID)); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
		return storeError(err, "delete pending upload %s", uploadID)
	}
	return nil
}

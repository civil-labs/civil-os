package objectstore

import (
	"context"
	"errors"
	"io"
	"sync"

	"connectrpc.com/connect"
	"gocloud.dev/blob"
)

// readAheadSize is how much an ObjectReader asks the store for at least.
// Formats with a footer, such as Parquet, are read a few kilobytes at a time,
// and each request to the store costs milliseconds.
const readAheadSize = 1 << 20

// ObjectReader reads a recorded object at any offset. It keeps the last block
// it fetched, so reading forward in small steps makes few requests. Its
// methods are safe to call at the same time, but reads that jump between
// distant offsets fetch a block each.
type ObjectReader struct {
	size int64
	// fetch opens the object's bytes [off, off+n).
	fetch func(off, n int64) (io.ReadCloser, error)

	mu       sync.Mutex
	block    []byte
	blockOff int64
}

// OpenAt opens a recorded object of the purpose for a server-side reader that
// needs random access, such as a Parquet reader. Keys outside the purpose's
// recorded prefix are refused, and a missing object is NotFound. Every read
// uses ctx, and is pinned to the version of the object opened here. There's
// nothing to close.
func (s *Store) OpenAt(ctx context.Context, p Purpose, key string) (*ObjectReader, error) {
	p, b, err := s.handle(p)
	if err != nil {
		return nil, err
	}
	if err := checkRecordedKey(p, key); err != nil {
		return nil, err
	}
	attrs, err := b.blob.Attributes(ctx, key)
	if err != nil {
		return nil, storeError(err, "open %s", key)
	}
	var opts *blob.ReaderOptions
	if attrs.ETag != "" {
		opts = &blob.ReaderOptions{BeforeRead: b.host.readIfMatch(attrs.ETag)}
	}
	return &ObjectReader{size: attrs.Size, fetch: func(off, n int64) (io.ReadCloser, error) {
		r, err := b.blob.NewRangeReader(ctx, key, off, n, opts)
		if err != nil {
			return nil, storeError(err, "read %s at %d", key, off)
		}
		return r, nil
	}}, nil
}

// Size is the object's size in bytes.
func (r *ObjectReader) Size() int64 { return r.size }

// ReadAt implements io.ReaderAt.
func (r *ObjectReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, newError(connect.CodeInternal, "read at negative offset %d", off)
	}
	if off >= r.size {
		return 0, io.EOF
	}
	// Past the end, ReadAt returns what there is, and io.EOF.
	var end error
	if left := r.size - off; int64(len(p)) > left {
		p, end = p[:left], io.EOF
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	if at := off - r.blockOff; at >= 0 && at < int64(len(r.block)) {
		n = copy(p, r.block[at:])
	}
	if n == len(p) {
		return n, end
	}
	rest, off := p[n:], off+int64(n)
	if len(rest) >= readAheadSize {
		got, err := r.read(rest, off)
		if err != nil {
			return n + got, err
		}
		return n + got, end
	}
	// The old block's array is reused, so it's unusable until the read is done.
	block := r.block[:0]
	r.block = nil
	if block == nil {
		block = make([]byte, 0, min(readAheadSize, r.size))
	}
	block = block[:min(int64(cap(block)), r.size-off)]
	if _, err := r.read(block, off); err != nil {
		return n, err
	}
	r.block, r.blockOff = block, off
	return n + copy(rest, block), end
}

// read fills p with the object's bytes from off, in one request.
func (r *ObjectReader) read(p []byte, off int64) (int, error) {
	body, err := r.fetch(off, int64(len(p)))
	if err != nil {
		return 0, err
	}
	defer body.Close()
	n, err := io.ReadFull(body, p)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		// Never io.EOF: a caller would take it for the object's end.
		return n, newError(connect.CodeInternal, "the store sent %d of the %d bytes at %d", n, len(p), off)
	}
	if err != nil {
		return n, wrapError(connect.CodeInternal, err, "read %d bytes at %d", len(p), off)
	}
	return n, nil
}

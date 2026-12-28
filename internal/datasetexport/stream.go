package datasetexport

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"sync"

	"connectrpc.com/connect"
)

// StoreFunc stores one file, reading r to its end. If r returns an error, the
// file is incomplete and must not be stored.
type StoreFunc func(ctx context.Context, name string, format Format, r io.Reader) error

// stored is what was stored of one file.
type stored struct {
	size   int64
	sha256 []byte
}

// errStoppedEarly is a StoreFunc returning before the end of the file.
var errStoppedEarly = errors.New("the file wasn't read to its end")

// storeStream runs write and store together, joined by a pipe, so nothing
// holds the whole file. An error on either side stops both, and the first is
// returned. A file over maxSize is FailedPrecondition.
func storeStream(ctx context.Context, store StoreFunc, name string, format Format, maxSize int64, write func(io.Writer) error) (stored, error) {
	storeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		once  sync.Once
		first error
	)
	fail := func(err error) { once.Do(func() { first = err }) }

	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := &endReader{r: pr}
		err := store(storeCtx, name, format, r)
		if err == nil && !r.ended {
			err = errStoppedEarly
		}
		if err != nil {
			err = fmt.Errorf("store %s: %w", name, err)
			fail(err)
			pr.CloseWithError(err) // the writer's next write fails
		}
	}()

	m := &meter{w: pw, hash: sha256.New(), name: name, max: maxSize}
	if err := write(m); err != nil {
		fail(err)
		pw.CloseWithError(err)
		cancel() // the store may be waiting on the network, not on the pipe
	} else {
		pw.Close()
	}
	<-done
	if first != nil {
		return stored{}, first
	}
	return stored{size: m.size, sha256: m.hash.Sum(nil)}, nil
}

// endReader notes whether its reader was read to its end.
type endReader struct {
	r     io.Reader
	ended bool
}

func (e *endReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err == io.EOF {
		e.ended = true
	}
	return n, err
}

// meter counts and hashes what goes through it, up to max bytes.
type meter struct {
	w    io.Writer
	hash hash.Hash
	name string
	size int64
	max  int64
}

func (m *meter) Write(p []byte) (int, error) {
	if m.size+int64(len(p)) > m.max {
		return 0, connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("file %s is larger than the limit of %d bytes", m.name, m.max))
	}
	n, err := m.w.Write(p)
	m.hash.Write(p[:n])
	m.size += int64(n)
	return n, err
}

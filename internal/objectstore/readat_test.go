package objectstore

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"sync"
	"testing"
	"testing/iotest"
)

// fakeObject serves data to an ObjectReader and counts the requests.
type fakeObject struct {
	data []byte

	mu       sync.Mutex
	requests int
	// body, if set, changes what a request returns.
	body func(io.Reader) io.Reader
}

func (f *fakeObject) open() *ObjectReader {
	return &ObjectReader{size: int64(len(f.data)), fetch: func(off, n int64) (io.ReadCloser, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests++
		if off < 0 || n <= 0 || off+n > int64(len(f.data)) {
			return nil, errors.New("range outside the object")
		}
		var r io.Reader = bytes.NewReader(f.data[off : off+n])
		if f.body != nil {
			r = f.body(r)
		}
		return io.NopCloser(r), nil
	}}
}

func testObject(size int) *fakeObject {
	rng := rand.NewPCG(1, 2)
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(rng.Uint64())
	}
	return &fakeObject{data: data}
}

func TestReadAtContract(t *testing.T) {
	for _, size := range []int{0, 1, 1000, readAheadSize + 17} {
		f := testObject(size)
		if err := iotest.TestReader(io.NewSectionReader(f.open(), 0, int64(size)), f.data); err != nil {
			t.Errorf("%d bytes: %v", size, err)
		}
	}
}

func TestReadAtOffsets(t *testing.T) {
	f := testObject(3*readAheadSize + 17)
	r, size := f.open(), int64(len(f.data))
	for _, c := range []struct{ off, n int64 }{
		{size - 8, 8}, {size - 500, 492}, {0, 4}, {4, 100}, {readAheadSize - 3, 10},
		{5, 2*readAheadSize + 1}, {100, readAheadSize}, {size - 3, 10}, {size, 1}, {size + 5, 1}, {7, 0},
	} {
		p := make([]byte, c.n)
		n, err := r.ReadAt(p, c.off)
		want := f.data[min(c.off, size):min(c.off+c.n, size)]
		if !bytes.Equal(p[:n], want) {
			t.Errorf("%d bytes at %d: got %d bytes, want %d, or they differ", c.n, c.off, n, len(want))
		}
		if past := c.off+c.n > size; past != errors.Is(err, io.EOF) || !past && err != nil {
			t.Errorf("%d bytes at %d: error %v", c.n, c.off, err)
		}
	}
	if _, err := r.ReadAt(make([]byte, 1), -1); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("negative offset: error %v", err)
	}
}

func TestReadAtReadsAhead(t *testing.T) {
	f := testObject(4 * readAheadSize)
	r := f.open()
	p := make([]byte, 1000)
	for off := int64(0); off < r.Size(); off += int64(len(p)) {
		if _, err := r.ReadAt(p, off); err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	}
	if f.requests > 5 {
		t.Errorf("%d requests to read 4 blocks in steps of 1000 bytes", f.requests)
	}

	// A large read is one request of its own.
	f.requests = 0
	if _, err := f.open().ReadAt(make([]byte, 3*readAheadSize), 0); err != nil || f.requests != 1 {
		t.Errorf("large read: %d requests, %v", f.requests, err)
	}
}

func TestReadAtAtOnce(t *testing.T) {
	f := testObject(2*readAheadSize + 5)
	r := f.open()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(i), 0))
			for range 50 {
				off := rng.Int64N(r.Size() - 2000)
				p := make([]byte, 2000)
				if _, err := r.ReadAt(p, off); err != nil || !bytes.Equal(p, f.data[off:off+2000]) {
					t.Errorf("read at %d: %v, or the bytes differ", off, err)
				}
			}
		})
	}
	wg.Wait()
}

// A response that ends early or fails is an error, never io.EOF, and leaves
// nothing behind for the next read.
func TestReadAtBadResponse(t *testing.T) {
	for name, body := range map[string]func(io.Reader) io.Reader{
		"short": func(r io.Reader) io.Reader { return io.LimitReader(r, 10) },
		"empty": func(r io.Reader) io.Reader { return io.LimitReader(r, 0) },
		"fails": func(io.Reader) io.Reader { return iotest.ErrReader(errors.New("connection reset")) },
	} {
		t.Run(name, func(t *testing.T) {
			f := testObject(3 * readAheadSize)
			r := f.open()
			if _, err := r.ReadAt(make([]byte, 10), 0); err != nil { // a block to lose
				t.Fatal(err)
			}
			// The large read first: it leaves no block for the small one.
			for _, n := range []int{readAheadSize, 100} {
				f.body = body
				if _, err := r.ReadAt(make([]byte, n), 2*readAheadSize); err == nil || errors.Is(err, io.EOF) {
					t.Errorf("%d bytes: error %v", n, err)
				}
				f.body = nil
				p := make([]byte, n)
				if _, err := r.ReadAt(p, 2*readAheadSize); err != nil || !bytes.Equal(p, f.data[2*readAheadSize:2*readAheadSize+n]) {
					t.Errorf("%d bytes after the failure: %v, or the bytes differ", n, err)
				}
			}
		})
	}
}

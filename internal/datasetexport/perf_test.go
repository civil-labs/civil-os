//go:build perf

package datasetexport

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/objectstore"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// TestMemory is the memory check (docs/archive/modeling-datasets/plan.md, step 2.4):
// an export takes a bounded heap, whatever the county's size. It also logs
// each file's size and time, for the spec's Size and time.
//
//	mise run perf:datasets
//
// The heap grows until the batches and the store's upload buffers are full,
// which the smaller county never gets to, then stays level. So the counties
// are only held to the limit and to being roughly level, and generated files
// long enough to fill every buffer show that it stays level.
const (
	perfMaxHeap        = 512 << 20
	perfMaxCountyRatio = 1.5
	perfMaxLongRatio   = 1.25
	perfRuns           = 2 // of each measurement; the highest peak counts
)

func TestMemory(t *testing.T) {
	counties := []int{100_000, 250_000}
	pools := make([]*pgxpool.Pool, len(counties))
	for i := range counties {
		pools[i] = openPool(t, tu.FixtureDatabase(t))
	}
	store, purpose := openStore(t)

	var wg sync.WaitGroup
	errs := make([]error, len(counties))
	for i, parcels := range counties {
		wg.Go(func() {
			start := time.Now()
			errs[i] = loadCounty(pools[i], parcels)
			t.Logf("loaded %d parcels in %s", parcels, time.Since(start).Round(time.Second))
		})
	}
	// Loading takes no heap here, so the long files can stream meanwhile.
	level(t, perfMaxLongRatio, []int{500_000, 2_000_000}, func(_, rows int) uint64 {
		return streamLong(t, store, purpose, rows)
	})
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	level(t, perfMaxCountyRatio, counties, func(i, parcels int) uint64 {
		return exportCounty(t, pools[i], store, purpose, parcels)
	})
}

// level measures the peak heap at two sizes, and checks each against the
// limit and the larger's against the smaller's.
func level(t *testing.T, maxRatio float64, sizes []int, measure func(i, size int) uint64) {
	t.Helper()
	peaks := make([]uint64, len(sizes))
	for i, size := range sizes {
		for range perfRuns {
			peaks[i] = max(peaks[i], measure(i, size))
		}
		if peaks[i] > perfMaxHeap {
			t.Errorf("size %d: peak heap %d MiB; want at most %d", size, peaks[i]>>20, perfMaxHeap>>20)
		}
	}
	ratio := float64(peaks[1]) / float64(peaks[0])
	t.Logf("peak heap at %d is %.2f times that at %d", sizes[1], ratio, sizes[0])
	if ratio > maxRatio {
		t.Errorf("ratio %.2f; want at most %.2f", ratio, maxRatio)
	}
}

// peakHeap runs f and returns the highest heap seen meanwhile.
func peakHeap(f func()) uint64 {
	debug.FreeOSMemory()
	stop, done := make(chan struct{}), make(chan uint64)
	go func() {
		sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		var peak uint64
		for {
			metrics.Read(sample)
			peak = max(peak, sample[0].Value.Uint64())
			select {
			case <-stop:
				done <- peak
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	f()
	close(stop)
	return <-done
}

// storeIn returns a StoreFunc that writes to the bucket.
func storeIn(store *objectstore.Store, purpose objectstore.Purpose) StoreFunc {
	dataset := uuid.NewString()
	return func(ctx context.Context, _ string, format Format, r io.Reader) error {
		key, err := objectstore.RecordedKey(purpose, dataset, uuid.New(), format.Extension())
		if err != nil {
			return err
		}
		return store.Write(ctx, purpose, key, format.ContentType(), r)
	}
}

// longRows is a rowSource of random parcel_geometry rows.
type longRows struct{ left int }

func (r *longRows) Next() bool { r.left--; return r.left >= 0 }
func (r *longRows) Err() error { return nil }
func (r *longRows) RawValues() [][]byte {
	number := func(v float64) []byte { return binary.BigEndian.AppendUint64(nil, math.Float64bits(v)) }
	polygon := make([]byte, 177) // ten vertices
	for i := range polygon {
		polygon[i] = byte(rand.Uint32())
	}
	return [][]byte{[]byte(uuid.NewString()), make([]byte, 8), nil, polygon,
		number(rand.Float64()), number(rand.Float64()), number(rand.Float64()), number(0), number(0), number(1), number(1)}
}

// streamLong writes and stores one long file and returns the peak heap.
func streamLong(t *testing.T, store *objectstore.Store, purpose objectstore.Purpose, rows int) uint64 {
	t.Helper()
	def := files[slices.IndexFunc(files, func(f fileDef) bool { return f.name == "parcel_geometry" })]
	var (
		st  stored
		err error
	)
	start := time.Now()
	peak := peakHeap(func() {
		st, err = storeStream(context.Background(), storeIn(store, purpose), "long", def.format, purpose.MaxSize, func(w io.Writer) error {
			_, err := writeParquet(w, def, &longRows{left: rows}, batchLimits{maxBatchRows, maxBatchBytes})
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("long file of %d rows, %d MB in %s; peak heap %d MiB", rows, st.size/1e6, time.Since(start).Round(100*time.Millisecond), peak>>20)
	return peak
}

func loadCounty(pool *pgxpool.Pool, parcels int) error {
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, fmt.Sprintf("SET perf.parcels = %d", parcels)); err != nil {
		return err
	}
	if err := tu.ExecFiles(ctx, conn.Conn(), filepath.Join(tu.RepoRoot(), "dev", "perf", "dataset-county.sql")); err != nil {
		return err
	}
	_, err = conn.Exec(ctx, "VACUUM ANALYZE")
	return err
}

// exportCounty exports the county and returns the peak heap.
func exportCounty(t *testing.T, pool *pgxpool.Pool, store *objectstore.Store, purpose objectstore.Purpose, parcels int) uint64 {
	t.Helper()
	valuation := uuid.MustParse(tu.FixtureID(tu.ValuationPrefix, 1))
	req := Request{
		DatasetID: uuid.New(), ValuationID: &valuation,
		LegalAsOf: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), SalesSince: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	var (
		got   Dataset
		err   error
		times []time.Duration
	)
	start := time.Now()
	last := start
	peak := peakHeap(func() {
		got, err = Export(context.Background(), pool, req, storeIn(store, purpose), Options{MaxFileSize: purpose.MaxSize, Progress: func(int, int) {
			times = append(times, time.Since(last))
			last = time.Now()
		}})
	})
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)

	var size, rows int64
	for i, f := range got.Files {
		var n int64
		if f.RowCount != nil {
			n = *f.RowCount
		}
		size, rows = size+f.SizeBytes, rows+n
		t.Logf("  %-26s %9d rows %11d bytes %6.1f bytes/parcel %8s", f.Name, n, f.SizeBytes,
			float64(f.SizeBytes)/float64(parcels), times[i+1].Round(time.Millisecond))
	}
	t.Logf("%d parcels: %d rows, %.1f MB (%.0f bytes/parcel) in %s, of which the snapshot's sets %s; peak heap %d MiB on %d CPUs",
		parcels, rows, float64(size)/1e6, float64(size)/float64(parcels), elapsed.Round(100*time.Millisecond),
		times[0].Round(100*time.Millisecond), peak>>20, runtime.NumCPU())
	return peak
}

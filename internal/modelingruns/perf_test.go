//go:build perf

package modelingruns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"
)

// TestMemory is the memory check (docs/archive/modeling-runs/plan.md, step 2.4): checking
// a run takes a bounded heap. It also logs each file's size and the time taken,
// for the spec's Storage.
//
//	mise run perf:runs
//
// The checker holds the IDs and a few numbers for each row, so its heap grows
// with the county.
const (
	perfMaxHeap     = 512 << 20
	perfGroups      = 5
	perfModels      = 3
	perfVariables   = 30
	perfRunMade     = 10 // of the variables, the ones in the features files
	perfSalesShare  = 5  // one sale for this many parcels
	perfRepetitions = 2  // of each measurement; the highest peak counts
)

func TestMemory(t *testing.T) {
	counties := []int{100_000, 250_000}
	runs := make([]perfRun, len(counties))
	errs := make([]error, len(counties))
	var wg sync.WaitGroup
	for i, parcels := range counties {
		dir := t.TempDir()
		wg.Go(func() { runs[i], errs[i] = generateRun(dir, parcels) })
	}
	wg.Wait()
	for i, parcels := range counties {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		for range perfRepetitions {
			if peak := runs[i].measure(t, parcels); peak > perfMaxHeap {
				t.Errorf("%d parcels: peak heap %d MiB; want at most %d", parcels, peak>>20, perfMaxHeap>>20)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(runs[i].files)) {
			size := runs[i].files[name].Size()
			t.Logf("  %-22s %11d bytes %6.1f bytes/parcel", name, size, float64(size)/float64(parcels))
		}
	}
}

// perfRun is a generated run and its dataset, on disk.
type perfRun struct {
	manifest       []byte
	files, dataset Files
}

func (r perfRun) measure(t *testing.T, parcels int) uint64 {
	t.Helper()
	var (
		found  []Problem
		err    error
		opened time.Duration
	)
	start := time.Now()
	peak := peakHeap(func() {
		var (
			d *Dataset
			m *Manifest
		)
		if d, err = OpenDataset(context.Background(), r.dataset); err != nil {
			return
		}
		opened = time.Since(start)
		if m, found = ParseManifest(r.manifest); found == nil {
			_, found, err = Check(context.Background(), m, r.files, d, nil)
		}
	})
	if err != nil || found != nil {
		t.Fatalf("%v, %v", describe(found), err)
	}
	size := int64(0)
	for _, f := range r.files {
		size += f.Size()
	}
	t.Logf("%d parcels: %.1f MB in %s, of which the dataset %s; peak heap %d MiB on %d CPUs", parcels, float64(size)/1e6,
		time.Since(start).Round(100*time.Millisecond), opened.Round(100*time.Millisecond), peak>>20, runtime.NumCPU())
	return peak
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

// generateRun writes a run whose groups are each a median of three models, and
// its dataset, in which one parcel in four has two versions.
func generateRun(dir string, parcels int) (perfRun, error) {
	r := perfRun{files: Files{}, dataset: Files{datasetManifest: bytes.NewReader([]byte(datasetManifestJSON))}}
	var err error
	r.manifest, err = perfManifest()
	if err != nil {
		return r, err
	}
	r.files[fileManifest] = bytes.NewReader(r.manifest)
	r.files[fileSettings] = bytes.NewReader([]byte(`{"seed": 7}`))

	// Random IDs, as the dataset's are.
	rng := rand.New(rand.NewPCG(1, uint64(parcels)))
	newIDs := func(n int) []string {
		ids := make([]string, n)
		for i := range ids {
			ids[i] = fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", rng.Uint32(), rng.Uint32()>>16, rng.Uint32()>>20, rng.Uint32()>>20, rng.Uint64()>>16)
		}
		return ids
	}
	parcelIDs, saleIDs := newIDs(parcels), newIDs(parcels/perfSalesShare)

	write := func(into Files, name string, columns []arrow.Field, rows int, value func(row, column int) any) {
		if err != nil {
			return
		}
		var folder string
		if folder, err = os.MkdirTemp(dir, name); err != nil { // both have a sales file
			return
		}
		into[name], err = writeRows(filepath.Join(folder, "rows.parquet"), columns, rows, value)
	}

	legal := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	write(r.dataset, datasetParcels, []arrow.Field{field("parcel_id", textType), field("valid_from", timeType), field("valid_to", timeType)},
		parcels+parcels/4, func(row, column int) any {
			switch {
			case column == 0:
				return parcelIDs[row%parcels]
			case row >= parcels && column == 2, row < parcels/4 && column == 1:
				return legal.AddDate(-1, 0, 0) // where the first version ends
			}
			return nil
		})
	write(r.dataset, datasetSales, []arrow.Field{field("sale_id", textType)}, len(saleIDs), func(row, _ int) any { return saleIDs[row] })
	write(r.dataset, datasetDefinitions, []arrow.Field{field("neighborhood_definition_id", textType)}, 1, func(int, int) any { return definitionID })

	group := func(row int) string { return fmt.Sprint("group_", row%perfGroups) }
	amount := func() float64 { return rng.Float64() * 10_000 }
	var variables, runMade []arrow.Field
	for i := range perfVariables {
		variables = append(variables, field(fmt.Sprint("variable_", i), floatType))
	}
	runMade = variables[:perfRunMade]

	// Each row's contributions are its value, less what the last one makes up.
	contributions := func(name, id string, ids []string, extra []arrow.Field, values []float64) {
		columns := append(append([]arrow.Field{field(id, textType), field("base_value", floatType)}, extra...), variables...)
		sum := 0.0
		write(r.files, name, columns, len(ids), func(row, column int) any {
			switch {
			case column == 0:
				return ids[row]
			case columns[column].Name == "prediction":
				return values[row]
			case column == len(columns)-1:
				return values[row] - sum
			}
			v := amount()
			if column == 1 {
				sum = 0
			}
			sum += v
			return v
		})
	}
	values := func(n int) []float64 {
		out := make([]float64, n)
		for i := range out {
			out[i] = 100_000 + rng.Float64()*900_000
		}
		return out
	}
	features := func(name, id string, ids []string) {
		write(r.files, name, append([]arrow.Field{field(id, textType)}, runMade...), len(ids), func(row, column int) any {
			if column == 0 {
				return ids[row]
			}
			return amount()
		})
	}
	weights := func(name, id string, ids []string) {
		write(r.files, name, []arrow.Field{field(id, textType), field("model", textType), field("weight", floatType)}, len(ids),
			func(row, column int) any {
				return []any{ids[row], fmt.Sprint("model_", row%perfModels), 1.0}[column]
			})
	}

	parcelValues, saleValues := values(parcels), values(len(saleIDs))
	write(r.files, filePredictions, []arrow.Field{field("parcel_id", textType), field("model_group", textType), field("value", floatType)},
		parcels, func(row, column int) any { return []any{parcelIDs[row], group(row), parcelValues[row]}[column] })
	write(r.files, fileSales, []arrow.Field{field("sale_id", textType), field("model_group", textType), field("adjusted_price", floatType),
		field("fold", intType), field("held_out_value", floatType), field("in_ratio_study", boolType), field("is_vacant", boolType)},
		len(saleIDs), func(row, column int) any {
			return []any{saleIDs[row], group(row), saleValues[row] * 1.01, row % 5, saleValues[row] * 0.98, row%3 > 0, row%10 == 0}[column]
		})
	contributions(fileContributionsParcel, "parcel_id", parcelIDs, nil, parcelValues)
	contributions(fileContributionsSale, "sale_id", saleIDs, []arrow.Field{field("prediction", floatType)}, saleValues)
	features(fileParcelFeatures, "parcel_id", parcelIDs)
	features(fileSaleFeatures, "sale_id", saleIDs)
	weights(fileParcelWeights, "parcel_id", parcelIDs)
	weights(fileSaleWeights, "sale_id", saleIDs)
	return r, err
}

func perfManifest() ([]byte, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(propertyManifest), &m); err != nil {
		return nil, err
	}
	var groups, variables []any
	for i := range perfGroups {
		var models []string
		for j := range perfModels {
			models = append(models, fmt.Sprint("model_", j))
		}
		groups = append(groups, map[string]any{"id": fmt.Sprint("group_", i), "name": fmt.Sprint("Group ", i), "models": models, "ensemble": EnsembleMedian})
	}
	for i := range perfVariables {
		from := map[string]any{"source": "dataset", "name": "parcels.land_area_sq_m"}
		if i < perfRunMade {
			from = map[string]any{"source": "run", "unit": nil}
		}
		v := map[string]any{"name": fmt.Sprint("variable_", i), "label": fmt.Sprint("Variable ", i), "type": "number", "field": from}
		if i < perfRunMade {
			v["description"] = "Made by the generator"
		}
		variables = append(variables, v)
	}
	m["model_groups"], m["variables"] = groups, variables
	return json.Marshal(m)
}

// writeRows writes a Parquet file a batch at a time. value is called for each
// row's columns in turn.
func writeRows(path string, columns []arrow.Field, rows int, value func(row, column int) any) (File, error) {
	out, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	schema := arrow.NewSchema(columns, nil)
	w, err := pqarrow.NewFileWriter(schema, out, parquet.NewWriterProperties(parquet.WithCompression(compress.Codecs.Snappy)), pqarrow.DefaultWriterProps())
	if err != nil {
		return nil, err
	}
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for row := range rows {
		for i := range columns {
			appendTo(b.Field(i), value(row, i))
		}
		if (row+1)%10_000 == 0 || row == rows-1 {
			rec := b.NewRecordBatch()
			err := w.WriteBuffered(rec)
			rec.Release()
			if err != nil {
				return nil, err
			}
		}
	}
	if err := w.Close(); err != nil { // also closes the file
		return nil, err
	}
	in, err := os.Open(path) // until the test ends
	if err != nil {
		return nil, err
	}
	info, err := in.Stat()
	if err != nil {
		return nil, err
	}
	return io.NewSectionReader(in, 0, info.Size()), nil
}

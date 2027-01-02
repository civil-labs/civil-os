// Package runfiles builds small modeling runs of the synthetic data, for tests
// that upload one (docs/archive/modeling-runs/spec.md, The files).
package runfiles

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"

	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Column types.
var (
	Text    = arrow.BinaryTypes.String
	Number  = arrow.PrimitiveTypes.Float64
	Integer = arrow.PrimitiveTypes.Int32
	Boolean = arrow.FixedWidthTypes.Boolean
)

// Table is a Parquet file's rows. A missing value is null.
type Table struct {
	Columns []arrow.Field
	Rows    []map[string]any
}

// NewTable returns a table with no rows. columns alternates names and types.
func NewTable(columns ...any) *Table {
	t := &Table{}
	for i := 0; i < len(columns); i += 2 {
		t.Columns = append(t.Columns, arrow.Field{Name: columns[i].(string), Type: columns[i+1].(arrow.DataType), Nullable: true})
	}
	return t
}

// Add adds a row, with a value for each column. nil is null.
func (t *Table) Add(values ...any) {
	row := map[string]any{}
	for i, v := range values {
		row[t.Columns[i].Name] = v
	}
	t.Rows = append(t.Rows, row)
}

// Parquet writes the table.
func (t *Table) Parquet(tb testing.TB) []byte {
	tb.Helper()
	rows, err := json.Marshal(append([]map[string]any{}, t.Rows...)) // [] for none, not null
	if err != nil {
		tb.Fatal(err)
	}
	schema := arrow.NewSchema(t.Columns, nil)
	rec, _, err := array.RecordFromJSON(memory.DefaultAllocator, schema, bytes.NewReader(rows))
	if err != nil {
		tb.Fatal(err)
	}
	defer rec.Release()
	var out bytes.Buffer
	w, err := pqarrow.NewFileWriter(schema, &out, parquet.NewWriterProperties(parquet.WithCompression(compress.Codecs.Zstd)),
		pqarrow.DefaultWriterProps())
	if err != nil {
		tb.Fatal(err)
	}
	if err := w.WriteBuffered(rec); err != nil {
		tb.Fatal(err)
	}
	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}
	return out.Bytes()
}

// Run is a run to upload, valid until a test changes it.
type Run struct {
	Manifest map[string]any
	Settings string
	// Tables are the Parquet files, by name without the extension.
	Tables map[string]*Table
}

// Files returns the run's files by name without the extension.
func (r *Run) Files(tb testing.TB) map[string][]byte {
	tb.Helper()
	manifest, err := json.MarshalIndent(r.Manifest, "", "  ")
	if err != nil {
		tb.Fatal(err)
	}
	out := map[string][]byte{"manifest": manifest, "settings": []byte(r.Settings)}
	for name, t := range r.Tables {
		out[name] = t.Parquet(tb)
	}
	return out
}

// Group returns a model group of the manifest, by its place.
func (r *Run) Group(i int) map[string]any { return r.Manifest["model_groups"].([]map[string]any)[i] }

// Keep drops every table but these.
func (r *Run) Keep(names ...string) {
	maps.DeleteFunc(r.Tables, func(name string, _ *Table) bool { return !slices.Contains(names, name) })
}

// What Property holds.
const (
	Parcels        = 12   // parcels 1 to 12, half in each group
	Sales          = 4    // transfers 1, 2, 5 and 7: all but one of houses
	NegativeValues = 1    // parcel 12, a condo
	OffParcel      = 1    // a house whose contributions don't add up to its value
	OffRatio       = 0.25 // and by how much of it
)

// Property returns a property run of the dataset, which has the synthetic
// parcels and sales. It has every file but allocations: a group of houses,
// valued by the median of two models, and one of condos, valued by one.
func Property(datasetID string) *Run {
	r := &Run{
		Manifest: map[string]any{
			"format": "civil-os.modeling-run", "format_version": "1.0",
			"dataset_id": datasetID, "revises_id": nil,
			"value_kind": "property", "property_run_id": nil, "land_method": nil, "land_method_description": nil,
			"valuation_date": "2025-06-01",
			"tool":           map[string]any{"name": "Fixture tool", "version": "0.2.0"},
			"notes":          "First pass.",
			"model_groups": []map[string]any{
				{"id": "houses", "name": "Houses", "models": []string{"gbm", "mra"}, "ensemble": "median"},
				{"id": "condos", "name": "Condos", "models": []string{"mra"}},
			},
			"variables": []map[string]any{
				{"name": "land_use", "label": "Land use", "type": "string",
					"field": map[string]any{"source": "dataset", "name": "land_uses.name"}},
				{"name": "bldg_area_sq_m", "label": "Building area", "type": "number",
					"field":       map[string]any{"source": "run", "unit": "sq_m"},
					"description": "Sum of improvements.area_sq_m"},
			},
		},
		Settings: `{"seed": 7}`,
		Tables: map[string]*Table{
			"predictions": NewTable("parcel_id", Text, "model_group", Text, "value", Number),
			"sales": NewTable("sale_id", Text, "model_group", Text, "adjusted_price", Number, "fold", Integer,
				"held_out_value", Number, "in_ratio_study", Boolean, "is_vacant", Boolean),
			"contributions_parcels": NewTable("parcel_id", Text, "base_value", Number, "land_use", Number, "bldg_area_sq_m", Number),
			"contributions_sales": NewTable("sale_id", Text, "base_value", Number, "prediction", Number,
				"land_use", Number, "bldg_area_sq_m", Number),
			"parcel_features":      NewTable("parcel_id", Text, "bldg_area_sq_m", Number),
			"sale_features":        NewTable("sale_id", Text, "bldg_area_sq_m", Number),
			"parcel_model_weights": NewTable("parcel_id", Text, "model", Text, "weight", Number),
			"sale_model_weights":   NewTable("sale_id", Text, "model", Text, "weight", Number),
		},
	}
	for n := 1; n <= Parcels; n++ {
		id, value := tu.ParcelID(n), 100_000+1000*float64(n)
		group := "houses"
		if n%2 == 0 {
			group = "condos"
		} else {
			// The median of two models is halfway between them.
			r.Tables["parcel_model_weights"].Add(id, "gbm", 0.5)
			r.Tables["parcel_model_weights"].Add(id, "mra", 0.5)
		}
		if n == Parcels {
			value = -500
		}
		base := value - 3000
		if n == OffParcel {
			base = value*(1-OffRatio) - 3000
		}
		r.Tables["predictions"].Add(id, group, value)
		r.Tables["contributions_parcels"].Add(id, base, 1000.0, 2000.0)
		r.Tables["parcel_features"].Add(id, float64(80+n))
	}
	for i, n := range []int{1, 2, 5, 7} {
		id, group := tu.TransferID(n), "houses"
		if n == 2 {
			group = "condos"
		} else {
			r.Tables["sale_model_weights"].Add(id, "gbm", 1.0)
		}
		r.Tables["sales"].Add(id, group, nil, i, 99_000.0, true, false)
		r.Tables["contributions_sales"].Add(id, 98_000.0, 101_000.0, 1000.0, 2000.0)
		r.Tables["sale_features"].Add(id, 90.0)
	}
	return r
}

// Required returns Property with only the files every run has.
func Required(datasetID string) *Run {
	r := Property(datasetID)
	r.Keep("predictions", "sales")
	r.Manifest["variables"] = []map[string]any{}
	return r
}

// Land returns a land run that used the method, with only the files it must
// have. Its sales are vacant.
func Land(datasetID, method string) *Run {
	r := Required(datasetID)
	r.Manifest["value_kind"], r.Manifest["land_method"] = "land", method
	for _, row := range r.Tables["sales"].Rows {
		row["is_vacant"] = true
	}
	return r
}

// Allocation returns a land run that spread each area's typical value, with one
// share for every area and no sales.
func Allocation(datasetID string) *Run {
	r := Land(datasetID, "allocation")
	r.Manifest["land_method_description"] = "20% of each area's typical value"
	r.Tables["sales"].Rows = nil
	p := r.Tables["predictions"]
	p.Columns = append(p.Columns, arrow.Field{Name: "allocation_area", Type: Text})
	areas := NewTable("allocation_area", Text, "land_share", Number, "typical_value", Number, "typical_land_area_sq_m", Number)
	for i := range 2 {
		areas.Add(fmt.Sprintf("Area %d", i), 0.2, 100_000.0, 500.0)
	}
	for i, row := range p.Rows {
		row["allocation_area"] = fmt.Sprintf("Area %d", i%2)
	}
	r.Tables["allocations"] = areas
	return r
}

package modelingruns

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"
)

var (
	textType  = arrow.BinaryTypes.String
	floatType = arrow.PrimitiveTypes.Float64
	intType   = arrow.PrimitiveTypes.Int32
	boolType  = arrow.FixedWidthTypes.Boolean
	timeType  = &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}
)

// frame is a Parquet file's rows, easy to change. A missing value is null.
type frame struct {
	columns []arrow.Field
	rows    []map[string]any
}

func newFrame(columns ...arrow.Field) *frame { return &frame{columns: columns} }

func field(name string, typ arrow.DataType) arrow.Field {
	return arrow.Field{Name: name, Type: typ, Nullable: true}
}

func (f *frame) add(values ...any) {
	row := map[string]any{}
	for i, v := range values {
		if v != nil {
			row[f.columns[i].Name] = v
		}
	}
	f.rows = append(f.rows, row)
}

func (f *frame) drop(column string) {
	f.columns = slices.DeleteFunc(f.columns, func(c arrow.Field) bool { return c.Name == column })
}

func (f *frame) retype(column string, typ arrow.DataType) {
	f.columns[slices.IndexFunc(f.columns, func(c arrow.Field) bool { return c.Name == column })].Type = typ
}

// encode writes the frame. Small row groups and pages make the reader cross
// both.
func (f *frame) encode(t testing.TB, props ...parquet.WriterProperty) []byte {
	t.Helper()
	schema := arrow.NewSchema(f.columns, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for _, row := range f.rows {
		for i, c := range f.columns {
			appendTo(b.Field(i), row[c.Name])
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	var out bytes.Buffer
	props = append([]parquet.WriterProperty{parquet.WithMaxRowGroupLength(7), parquet.WithCompression(compress.Codecs.Snappy)}, props...)
	w, err := pqarrow.NewFileWriter(schema, &out, parquet.NewWriterProperties(props...), pqarrow.DefaultWriterProps())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteBuffered(rec); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// appendTo adds a value, or a null. It panics if the builder can't take it.
func appendTo(b array.Builder, v any) {
	if v == nil {
		b.AppendNull()
		return
	}
	switch b := b.(type) {
	case *array.StringBuilder:
		b.Append(v.(string))
	case *array.BinaryBuilder:
		b.Append([]byte(v.(string)))
	case *array.Float64Builder:
		b.Append(v.(float64))
	case *array.Float32Builder:
		b.Append(float32(v.(float64)))
	case *array.Decimal128Builder:
		n, err := decimal128.FromFloat64(v.(float64), b.Type().(*arrow.Decimal128Type).Precision, b.Type().(*arrow.Decimal128Type).Scale)
		if err != nil {
			panic(err)
		}
		b.Append(n)
	case *array.Int32Builder:
		b.Append(int32(v.(int)))
	case *array.Int64Builder:
		b.Append(int64(v.(float64)))
	case *array.BooleanBuilder:
		b.Append(v.(bool))
	case *array.TimestampBuilder:
		b.Append(arrow.Timestamp(v.(time.Time).UnixMicro()))
	case *array.ListBuilder:
		b.Append(true)
		appendTo(b.ValueBuilder(), v)
	default:
		panic(fmt.Sprintf("no value for %T", b))
	}
}

func parcelID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
func saleID(n int) string   { return fmt.Sprintf("11111111-0000-4000-8000-%012d", n) }

const definitionID = "7d1b0c5e-2222-4c55-9a53-0f6f5a3f9f10"

// fixture is a run and its dataset, each valid until a test changes it.
type fixture struct {
	manifest string
	settings string
	// run and dataset hold the Parquet files.
	run, dataset map[string]*frame
	// raw replaces a run's file with these bytes.
	raw map[string][]byte
}

func (x *fixture) files(t testing.TB) Files {
	out := Files{fileManifest: bytes.NewReader([]byte(x.manifest)), fileSettings: bytes.NewReader([]byte(x.settings))}
	for name, f := range x.run {
		out[name] = bytes.NewReader(f.encode(t))
	}
	for name, data := range x.raw {
		out[name] = bytes.NewReader(data)
	}
	return out
}

func (x *fixture) openDataset(t testing.TB) *Dataset {
	t.Helper()
	files := Files{datasetManifest: bytes.NewReader([]byte(datasetManifestJSON))}
	for name, f := range x.dataset {
		files[name] = bytes.NewReader(f.encode(t))
	}
	d, err := OpenDataset(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (x *fixture) check(t testing.TB) (*Result, []Problem) {
	t.Helper()
	m, found := ParseManifest([]byte(x.manifest))
	if found != nil {
		t.Fatalf("manifest: %v", describe(found))
	}
	r, found, err := Check(context.Background(), m, x.files(t), x.openDataset(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if (r == nil) != (len(found) > 0) {
		t.Errorf("result %v with %d problems", r, len(found))
	}
	return r, found
}

const datasetManifestJSON = `{
  "schema_version": "1.0", "dataset_id": "3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10", "legal_as_of": "2026-01-01T00:00:00Z",
  "files": [
    {"name": "parcels", "columns": [{"name": "parcel_id", "type": "string"}, {"name": "land_area_sq_m", "type": "double"},
      {"name": "properties.view.score", "type": "double"}]},
    {"name": "parcel_geometry", "columns": [{"name": "geometry", "type": "geometry"}, {"name": "geodesic_area_sq_m", "type": "double"}]},
    {"name": "improvements", "columns": [{"name": "area_sq_m", "type": "double"}]},
    {"name": "land_uses", "columns": [{"name": "name", "type": "string"}]},
    {"name": "neighborhoods", "columns": [{"name": "name", "type": "string"}]}
  ]
}`

const (
	houses = 20 // parcels 1 to 20
	condos = 4  // parcels 21 to 24
	sold   = 12 // sales 1 to 12: of houses, but the last two of condos
	// unvalued is in effect and not in the run, and retired isn't in effect.
	unvalued = 25
	retired  = 26
)

// newFixture returns a property run with every file but allocations.
func newFixture() *fixture {
	x := &fixture{manifest: propertyManifest, settings: `{"seed": 7}`, raw: map[string][]byte{}}

	legal := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	parcels := newFrame(field("parcel_id", textType), field("valid_from", timeType), field("valid_to", timeType))
	for n := 1; n <= unvalued; n++ {
		switch n % 4 {
		case 0: // an older version, and one from the legal date on
			parcels.add(parcelID(n), nil, legal)
			parcels.add(parcelID(n), legal, nil)
		case 1:
			parcels.add(parcelID(n), legal.AddDate(-3, 0, 0), legal.Add(time.Microsecond))
		default:
			parcels.add(parcelID(n))
		}
	}
	parcels.add(parcelID(retired), legal.AddDate(-3, 0, 0), legal)
	parcels.add(parcelID(retired), legal.Add(time.Microsecond), nil)
	dsSales := newFrame(field("sale_id", textType))
	for n := 1; n <= sold+1; n++ {
		dsSales.add(saleID(n))
	}
	definitions := newFrame(field("neighborhood_definition_id", textType))
	definitions.add(definitionID)
	x.dataset = map[string]*frame{datasetParcels: parcels, datasetSales: dsSales, datasetDefinitions: definitions}

	predictions := newFrame(field("parcel_id", textType), field("model_group", textType), field("value", floatType))
	contributions := newFrame(field("parcel_id", textType), field("base_value", floatType),
		field("land_use", floatType), field("area_name", floatType), field("bldg_area_sq_m", floatType))
	features := newFrame(field("parcel_id", textType), field("bldg_area_sq_m", floatType))
	weights := newFrame(field("parcel_id", textType), field("model", textType), field("weight", floatType))
	for n := 1; n <= houses+condos; n++ {
		value := 100_000 + 1000*float64(n)
		if n <= houses {
			predictions.add(parcelID(n), "houses", value)
			contributions.add(parcelID(n), 90_000.0, 2000.0, 1000*float64(n), 8000.0)
			if n%5 == 0 { // the median is between two models
				weights.add(parcelID(n), "gbm", 0.5)
				weights.add(parcelID(n), "mra", 0.5)
			} else {
				weights.add(parcelID(n), "multi_mra", 1.0)
			}
		} else {
			predictions.add(parcelID(n), "condos", value)
			contributions.add(parcelID(n), value-10, nil, 10.0, 0.0) // condos don't use land_use
		}
		features.add(parcelID(n), float64(80+n))
	}
	sales := newFrame(field("sale_id", textType), field("model_group", textType), field("adjusted_price", floatType),
		field("fold", intType), field("held_out_value", floatType), field("in_ratio_study", boolType), field("is_vacant", boolType))
	saleContributions := newFrame(field("sale_id", textType), field("base_value", floatType), field("prediction", floatType),
		field("land_use", floatType), field("area_name", floatType), field("bldg_area_sq_m", floatType))
	saleFeatures := newFrame(field("sale_id", textType), field("bldg_area_sq_m", floatType))
	saleWeights := newFrame(field("sale_id", textType), field("model", textType), field("weight", floatType))
	for n := 1; n <= sold; n++ {
		group, landUse := "houses", any(5.0)
		if n > sold-2 {
			group, landUse = "condos", nil
		} else {
			saleWeights.add(saleID(n), "gbm", 1.0)
		}
		switch n % 3 {
		case 0: // trained on only
			sales.add(saleID(n), group, nil, nil, nil, false, false)
		case 1:
			sales.add(saleID(n), group, 99_000.0, n%5, 101_000.0, true, n%2 == 0)
		default:
			sales.add(saleID(n), group, nil, n%5, 98_000.0, false, true)
		}
		total := 100_000.0
		if landUse != nil {
			total += 5
		}
		saleContributions.add(saleID(n), 99_000.0, total, landUse, 600.0, 400.0)
		saleFeatures.add(saleID(n), 90.0)
	}
	x.run = map[string]*frame{
		filePredictions: predictions, fileSales: sales,
		fileContributionsParcel: contributions, fileContributionsSale: saleContributions,
		fileParcelFeatures: features, fileSaleFeatures: saleFeatures,
		fileParcelWeights: weights, fileSaleWeights: saleWeights,
	}
	return x
}

// newLandFixture returns a land run that used the method.
func newLandFixture(method string) *fixture {
	x := newFixture()
	x.manifest = landManifest
	if method != LandMethodVacantSales {
		x.manifest = replace(x.manifest, `"vacant_sales"`, `"`+method+`"`)
	}
	if method == LandMethodAllocation || method == LandMethodOther {
		x.manifest = replace(x.manifest, `"land_method_description": null`, `"land_method_description": "Medians of the property run"`)
	}
	for _, row := range x.run[fileSales].rows {
		row["is_vacant"] = row["in_ratio_study"].(bool) || method == LandMethodVacantSales
		if row["adjusted_price"] == nil && (method == LandMethodResidual || method == LandMethodAllocation) {
			row["adjusted_price"] = 20_000.0
		}
	}
	if method == LandMethodAllocation {
		p := x.run[filePredictions]
		p.columns = append(p.columns, field("allocation_area", textType))
		for i, row := range p.rows {
			row["allocation_area"] = []string{"North", "South"}[i%2]
		}
		a := newFrame(field("allocation_area", textType), field("land_share", floatType),
			field("typical_value", floatType), field("typical_land_area_sq_m", floatType))
		a.add("South", 1.0, 200_000.0, 500.0)
		a.add("North", 0.2, 150_000.0, 800.0)
		x.run[fileAllocations] = a
	}
	return x
}

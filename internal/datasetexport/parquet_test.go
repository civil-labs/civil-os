package datasetexport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"
	"github.com/jackc/pgx/v5/pgtype"
)

// fakeRows is a rowSource over rows held in memory.
type fakeRows struct {
	rows [][][]byte
	next int
	err  error
}

func (r *fakeRows) Next() bool          { r.next++; return r.next <= len(r.rows) }
func (r *fakeRows) RawValues() [][]byte { return r.rows[r.next-1] }
func (r *fakeRows) Err() error          { return r.err }

// pg encodes a value as Postgres's binary format does.
func pg(t *testing.T, oid uint32, v any) []byte {
	t.Helper()
	b, err := pgtype.NewMap().Encode(oid, pgtype.BinaryFormatCode, v, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readBack(t *testing.T, data []byte) (*file.Reader, arrow.Table) {
	t.Helper()
	r, err := file.NewParquetReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	fr, err := pqarrow.NewFileReader(r, pqarrow.ArrowReadProperties{}, memory.DefaultAllocator)
	if err != nil {
		t.Fatal(err)
	}
	tbl, err := fr.ReadTable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r, tbl
}

var defaultLimits = batchLimits{maxBatchRows, maxBatchBytes}

// TestRoundTrip: a value and a null of every column type, and of every
// property type, read back as written.
func TestRoundTrip(t *testing.T) {
	f, err := fileDef{name: "everything", format: GeoParquet, properties: "x", columns: []column{
		nullable("string", typeString, "x"), nullable("timestamp", typeTimestamp, "x"),
		nullable("double", typeDouble, "x"), nullable("int32", typeInt32, "x"),
		nullable("boolean", typeBoolean, "x"), nullable("money", typeMoney, "x"),
		nullable("modifier", typeModifier, "x"), nullable("share", typeShare, "x"),
		nullable(geometryColumn, typeGeometry, "x"),
	}}.withProperties([]propertyKey{
		{"number", []string{"number"}}, {"flag", []string{"boolean", "null"}},
		{"text", []string{"string"}}, {"mixed", []string{"number", "string"}}, {"", []string{"object"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(1969, 12, 31, 23, 59, 59, 123456000, time.UTC)
	jsonb := func(s string) []byte { return append([]byte{1}, s...) }
	f8 := func(v float64) []byte { return binary.BigEndian.AppendUint64(nil, math.Float64bits(v)) }
	numeric := func(s string) []byte {
		var n pgtype.Numeric
		if err := n.Scan(s); err != nil {
			t.Fatal(err)
		}
		return pg(t, pgtype.NumericOID, n)
	}
	rows := &fakeRows{rows: [][][]byte{
		{[]byte("é"), pg(t, pgtype.TimestamptzOID, at), f8(-1.5), pg(t, pgtype.Int4OID, int32(-7)), {1},
			numeric("-999999999999999.9999"), numeric("0.8"), numeric("12345"), {0xde, 0xad},
			jsonb(`{"number": 1e3, "flag": true, "text": "a\"b", "mixed": "one", "": {"a": [1, null]}}`),
			f8(-140), f8(-40), f8(-139), f8(-39)},
		{nil, nil, nil, nil, nil, nil, nil, nil, nil, jsonb(`{"flag": null, "mixed": 1}`), nil, nil, nil, nil},
		{nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, f8(-141), f8(-39.5), f8(-140.5), f8(-38)},
		{nil, nil, nil, nil, nil, nil, nil, nil, nil, jsonb(`[1]`), nil, nil, nil, nil},
	}}
	var buf bytes.Buffer
	n, err := writeParquet(&buf, f, rows, defaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Errorf("wrote %d rows; want 4", n)
	}
	r, tbl := readBack(t, buf.Bytes())

	want := map[string][]string{
		"string":    {"é", "", "", ""},
		"timestamp": {"1969-12-31T23:59:59.123456Z", "", "", ""},
		"double":    {"-1.5", "", "", ""}, "int32": {"-7", "", "", ""}, "boolean": {"true", "", "", ""},
		"money": {"-999999999999999.9999", "", "", ""}, "modifier": {"0.8", "", "", ""}, "share": {"12345", "", "", ""},
		geometryColumn:      {"3q0=", "", "", ""},
		"properties.number": {"1000", "", "", ""}, "properties.flag": {"true", "", "", ""},
		"properties.text": {`a"b`, "", "", ""}, "properties.mixed": {`"one"`, "1", "", ""},
		"properties.": {`{"a": [1, null]}`, "", "", ""},
	}
	if int(tbl.NumCols()) != len(want) {
		t.Errorf("%d columns; want %d", tbl.NumCols(), len(want))
	}
	for i := range int(tbl.NumCols()) {
		name := tbl.Schema().Field(i).Name
		if got, want := tbl.Schema().Field(i).Type, f.columns[i].typ.arrow(); !arrow.TypeEqual(got, want) {
			t.Errorf("%s reads back as %s; want %s", name, got, want)
		}
		arr := tbl.Column(i).Data().Chunk(0)
		for row, want := range want[name] {
			got := ""
			if arr.IsValid(row) {
				got = arr.ValueStr(row)
			} else if want != "" {
				got = "null"
			}
			if got != want {
				t.Errorf("%s row %d: got %q; want %q", name, row, got, want)
			}
		}
	}

	var geo struct {
		Version string `json:"version"`
		Primary string `json:"primary_column"`
		Columns map[string]struct {
			Encoding string    `json:"encoding"`
			Types    []string  `json:"geometry_types"`
			BBox     []float64 `json:"bbox"`
			CRS      struct {
				ID struct {
					Authority string
					Code      int
				}
			}
		}
	}
	meta := r.MetaData().KeyValueMetadata().FindValue("geo")
	if meta == nil {
		t.Fatal("no geo metadata")
	}
	if err := json.Unmarshal([]byte(*meta), &geo); err != nil {
		t.Fatal(err)
	}
	g := geo.Columns[geo.Primary]
	if geo.Version != "1.1.0" || geo.Primary != geometryColumn || g.Encoding != "WKB" || g.CRS.ID.Code != 4326 {
		t.Errorf("geo metadata %s", *meta)
	}
	if want := []float64{-141, -40, -139, -38}; len(g.BBox) != 4 || [4]float64(g.BBox) != [4]float64(want) {
		t.Errorf("bbox %v; want %v", g.BBox, want)
	}
}

// TestNoRows: a file with no rows still has its schema, and no bounding box.
func TestNoRows(t *testing.T) {
	f := fileDef{name: "empty", format: GeoParquet, columns: []column{col(geometryColumn, typeGeometry, "x")}}
	var buf bytes.Buffer
	if n, err := writeParquet(&buf, f, &fakeRows{}, defaultLimits); err != nil || n != 0 {
		t.Fatalf("got %d rows, %v", n, err)
	}
	r, tbl := readBack(t, buf.Bytes())
	if tbl.NumRows() != 0 || tbl.NumCols() != 1 {
		t.Errorf("%d rows and %d columns; want 0 and 1", tbl.NumRows(), tbl.NumCols())
	}
	if geo := r.MetaData().KeyValueMetadata().FindValue("geo"); geo == nil || strings.Contains(*geo, `"bbox":[`) {
		t.Errorf("geo metadata %v; want some, without the column's bbox", geo)
	}
}

// TestBatchLimits: a row group ends at the row limit or the byte limit.
func TestBatchLimits(t *testing.T) {
	f := fileDef{name: "f", format: Parquet, columns: []column{col("s", typeString, "x")}}
	for _, c := range []struct {
		name   string
		limits batchLimits
		groups []int64
	}{
		{"rows", batchLimits{2, 1 << 20}, []int64{2, 2, 1}},
		{"bytes", batchLimits{100, 25}, []int64{3, 2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rows := &fakeRows{}
			for range 5 {
				rows.rows = append(rows.rows, [][]byte{[]byte("0123456789")})
			}
			var buf bytes.Buffer
			if _, err := writeParquet(&buf, f, rows, c.limits); err != nil {
				t.Fatal(err)
			}
			r, _ := readBack(t, buf.Bytes())
			if r.NumRowGroups() != len(c.groups) {
				t.Fatalf("%d row groups; want %d", r.NumRowGroups(), len(c.groups))
			}
			for i, want := range c.groups {
				if got := r.MetaData().RowGroup(i).NumRows(); got != want {
					t.Errorf("row group %d has %d rows; want %d", i, got, want)
				}
			}
			if codec := must(r.MetaData().RowGroup(0).ColumnChunk(0)).Compression(); codec.String() != "ZSTD" {
				t.Errorf("compression %s; want ZSTD", codec)
			}
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestBadValues: a value the column can't hold fails the file.
func TestBadValues(t *testing.T) {
	numeric := func(s string) []byte {
		var n pgtype.Numeric
		if err := n.Scan(s); err != nil {
			t.Fatal(err)
		}
		return pg(t, pgtype.NumericOID, n)
	}
	for _, c := range []struct {
		name string
		col  column
		raw  []byte
	}{
		{"null in a required column", col("a", typeString, "x"), nil},
		{"too many digits", col("a", typeModifier, "x"), numeric("10")},
		{"too many decimals", col("a", typeModifier, "x"), numeric("0.00001")},
		{"NaN", col("a", typeMoney, "x"), numeric("NaN")},
		{"infinity", col("a", typeTimestamp, "x"), binary.BigEndian.AppendUint64(nil, math.MaxInt64)},
	} {
		f := fileDef{name: "f", format: Parquet, columns: []column{c.col}}
		if _, err := writeParquet(io.Discard, f, &fakeRows{rows: [][][]byte{{c.raw}}}, defaultLimits); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}

	f := must(fileDef{name: "f", format: Parquet, properties: "x"}.withProperties([]propertyKey{{"big", []string{"number"}}}))
	_, err := writeParquet(io.Discard, f, &fakeRows{rows: [][][]byte{{append([]byte{1}, `{"big": 1e999}`...)}}}, defaultLimits)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), `"big"`) {
		t.Errorf("a number too large for a double: got %v; want FailedPrecondition naming the key", err)
	}
}

func readAll(_ context.Context, _ string, _ Format, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

func TestStoreStream(t *testing.T) {
	ctx := context.Background()
	const content = "some file"
	write := func(w io.Writer) error { _, err := io.WriteString(w, content); return err }

	var got bytes.Buffer
	s, err := storeStream(ctx, func(_ context.Context, name string, format Format, r io.Reader) error {
		if name != "f" || format != JSON {
			t.Errorf("stored as %s, %s", name, format)
		}
		_, err := io.Copy(&got, r)
		return err
	}, "f", JSON, int64(len(content)), write)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256([]byte(content)); got.String() != content || s.size != int64(len(content)) || !bytes.Equal(s.sha256, sum[:]) {
		t.Errorf("stored %q, %d bytes, checksum %x", got.String(), s.size, s.sha256)
	}

	_, err = storeStream(ctx, readAll, "f", JSON, int64(len(content))-1, write)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "file f ") {
		t.Errorf("over the size limit: got %v; want FailedPrecondition naming the file", err)
	}
}

// TestStoreStreamErrors: an error on either side stops the other and is the
// one returned.
func TestStoreStreamErrors(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	endless := func(w io.Writer) error {
		for {
			if _, err := w.Write(make([]byte, 1024)); err != nil {
				return errors.New("write failed") // hides the cause, as a library may
			}
		}
	}

	t.Run("store fails", func(t *testing.T) {
		_, err := storeStream(ctx, func(_ context.Context, _ string, _ Format, r io.Reader) error {
			_, _ = io.CopyN(io.Discard, r, 5000)
			return boom
		}, "f", Parquet, 1<<40, endless)
		if !errors.Is(err, boom) {
			t.Errorf("got %v; want the store's error", err)
		}
	})
	t.Run("store stops early", func(t *testing.T) {
		_, err := storeStream(ctx, func(context.Context, string, Format, io.Reader) error { return nil }, "f", Parquet, 1<<40, endless)
		if !errors.Is(err, errStoppedEarly) {
			t.Errorf("got %v; want errStoppedEarly", err)
		}
	})
	t.Run("write fails", func(t *testing.T) {
		var seen error
		_, err := storeStream(ctx, func(ctx context.Context, name string, f Format, r io.Reader) error {
			seen = readAll(ctx, name, f, r)
			return errors.New("wrapped away")
		}, "f", Parquet, 1<<40, func(w io.Writer) error {
			_, _ = w.Write([]byte("partial"))
			return boom
		})
		if !errors.Is(err, boom) || !errors.Is(seen, boom) {
			t.Errorf("returned %v, store saw %v; want the writer's error for both", err, seen)
		}
	})
	t.Run("write fails while the store waits", func(t *testing.T) {
		_, err := storeStream(ctx, func(ctx context.Context, _ string, _ Format, _ io.Reader) error {
			<-ctx.Done()
			return ctx.Err()
		}, "f", Parquet, 1<<40, func(io.Writer) error { return boom })
		if !errors.Is(err, boom) {
			t.Errorf("got %v; want the writer's error", err)
		}
	})
}

// TestParquetSinkErrors: the Parquet writer returns an error, wherever in the
// file the sink fails, rather than panicking or finishing.
func TestParquetSinkErrors(t *testing.T) {
	f := fileDef{name: "f", format: Parquet, columns: []column{col("s", typeString, "x"), nullable("d", typeDouble, "x")}}
	source := func() *fakeRows {
		r := &fakeRows{}
		for i := range 50 {
			r.rows = append(r.rows, [][]byte{{byte('a' + i%26)}, nil})
		}
		return r
	}
	var whole bytes.Buffer
	if _, err := writeParquet(&whole, f, source(), batchLimits{10, 1 << 20}); err != nil {
		t.Fatal(err)
	}
	for limit := range int64(whole.Len()) {
		_, err := storeStream(context.Background(), readAll, "f", Parquet, limit, func(w io.Writer) error {
			_, err := writeParquet(w, f, source(), batchLimits{10, 1 << 20})
			return err
		})
		if err == nil {
			t.Fatalf("a sink failing after %d of %d bytes: no error", limit, whole.Len())
		}
	}

	boom := errors.New("connection lost")
	rows := source()
	rows.err = boom
	if _, err := writeParquet(io.Discard, f, rows, defaultLimits); !errors.Is(err, boom) {
		t.Errorf("rows that end in an error: got %v", err)
	}
}

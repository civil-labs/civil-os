package datasetexport

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"strconv"

	"connectrpc.com/connect"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"
	"github.com/jackc/pgx/v5/pgtype"
)

// A batch of rows, written as one row group, ends at whichever limit comes
// first, so a file of large values can't make a huge one.
const (
	maxBatchRows  = 65_536
	maxBatchBytes = 64 << 20
)

type batchLimits struct {
	rows  int
	bytes int
}

// rowSource is the part of pgx.Rows the writer reads. Values are in
// Postgres's binary format.
type rowSource interface {
	Next() bool
	RawValues() [][]byte
	Err() error
}

// writeParquet streams rows into a Parquet file on w and returns how many it
// wrote. Each row holds the values of f's columns that have SQL, then the
// properties JSON if f has any, then for a GeoParquet file the geometry's
// xmin, ymin, xmax and ymax, as selectSQL orders them.
func writeParquet(w io.Writer, f fileDef, rows rowSource, limits batchLimits) (int64, error) {
	schema := f.arrowSchema()
	props := []parquet.WriterProperty{
		parquet.WithCompression(compress.Codecs.Zstd),
		parquet.WithCreatedBy("civil-os"),
	}
	if f.format == GeoParquet {
		// Polygons never repeat, and their minimum and maximum mean nothing.
		props = append(props, parquet.WithDictionaryFor(geometryColumn, false), parquet.WithStatsFor(geometryColumn, false))
	}
	fw, err := pqarrow.NewFileWriter(schema, w, parquet.NewWriterProperties(props...), pqarrow.DefaultWriterProps())
	if err != nil {
		return 0, err
	}

	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	var (
		total  int64
		inRows int
		size   int
		box    = emptyBox()
	)
	flush := func() error {
		if inRows == 0 {
			return nil
		}
		rec := builder.NewRecordBatch()
		defer rec.Release()
		total += int64(inRows)
		inRows, size = 0, 0
		return fw.Write(rec)
	}

	for rows.Next() {
		raw := rows.RawValues()
		if err := appendRow(builder, f, raw, &box); err != nil {
			return 0, err
		}
		inRows++
		for _, v := range raw {
			size += len(v)
		}
		if inRows >= limits.rows || size >= limits.bytes {
			if err := flush(); err != nil {
				return 0, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := flush(); err != nil {
		return 0, err
	}
	if f.format == GeoParquet {
		geo, err := geoMetadata(box)
		if err != nil {
			return 0, err
		}
		if err := fw.AppendKeyValueMetadata("geo", geo); err != nil {
			return 0, err
		}
	}
	if err := fw.Close(); err != nil {
		return 0, err
	}
	return total, nil
}

// appendRow adds one row to the builder.
func appendRow(b *array.RecordBuilder, f fileDef, raw [][]byte, box *box) error {
	next := 0
	var properties map[string]json.RawMessage
	parsed := false
	for i, c := range f.columns {
		if !c.isProperty {
			if raw[next] == nil && !c.nullable {
				return fmt.Errorf("%s.%s is null", f.name, c.name)
			}
			if err := appendValue(b.Field(i), c.typ, raw[next]); err != nil {
				return fmt.Errorf("%s.%s: %w", f.name, c.name, err)
			}
			next++
			continue
		}
		// Property columns come last, so next is at the JSON.
		if !parsed {
			var err error
			if properties, err = decodeProperties(raw[next]); err != nil {
				return fmt.Errorf("%s properties: %w", f.name, err)
			}
			parsed = true
		}
		if err := appendProperty(b.Field(i), c, properties[c.property]); err != nil {
			return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("properties key %q in %s: %w", c.property, f.name, err))
		}
	}
	if f.properties != "" {
		next++
	}
	if f.format == GeoParquet {
		return box.add(raw[next:])
	}
	return nil
}

// pgEpoch is 2000-01-01 UTC, from which Postgres counts, in Unix microseconds.
const pgEpoch = 946_684_800_000_000

// width is the size of a kind's values in Postgres's binary format, or 0 when
// it varies.
func (k kind) width() int {
	switch k {
	case kindTimestamp, kindDouble:
		return 8
	case kindInt32:
		return 4
	case kindBoolean:
		return 1
	}
	return 0
}

// appendValue adds one value in Postgres's binary format, or a null.
func appendValue(b array.Builder, t columnType, raw []byte) error {
	if raw == nil {
		b.AppendNull()
		return nil
	}
	if want := t.kind.width(); want != 0 && len(raw) != want {
		return fmt.Errorf("%d bytes for a %s", len(raw), t)
	}
	switch t.kind {
	case kindString:
		b.(*array.StringBuilder).Append(string(raw))
	case kindTimestamp:
		us := int64(binary.BigEndian.Uint64(raw))
		if us == math.MaxInt64 || us == math.MinInt64 {
			return errors.New("infinite timestamp")
		}
		b.(*array.TimestampBuilder).Append(arrow.Timestamp(us + pgEpoch))
	case kindDouble:
		b.(*array.Float64Builder).Append(math.Float64frombits(binary.BigEndian.Uint64(raw)))
	case kindInt32:
		b.(*array.Int32Builder).Append(int32(binary.BigEndian.Uint32(raw)))
	case kindBoolean:
		b.(*array.BooleanBuilder).Append(raw[0] != 0)
	case kindDecimal:
		n, err := decodeDecimal(raw, t)
		if err != nil {
			return err
		}
		b.(*array.Decimal128Builder).Append(n)
	case kindGeometry:
		b.(*array.BinaryBuilder).Append(raw)
	default:
		return fmt.Errorf("unknown column kind %d", t.kind)
	}
	return nil
}

var pgTypes = pgtype.NewMap()

func decodeDecimal(raw []byte, t columnType) (decimal128.Num, error) {
	var n pgtype.Numeric
	if err := pgTypes.Scan(pgtype.NumericOID, pgtype.BinaryFormatCode, raw, &n); err != nil {
		return decimal128.Num{}, err
	}
	if n.NaN || n.InfinityModifier != pgtype.Finite {
		return decimal128.Num{}, fmt.Errorf("not a finite number")
	}
	unscaled := n.Int
	switch exp := n.Exp + t.scale; {
	case exp > 0:
		unscaled = new(big.Int).Mul(unscaled, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil))
	case exp < 0:
		var rest big.Int
		unscaled, _ = new(big.Int).QuoRem(unscaled, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-exp)), nil), &rest)
		if rest.Sign() != 0 {
			return decimal128.Num{}, fmt.Errorf("more than %d decimal places", t.scale)
		}
	}
	// FromBigInt panics on more than 127 bits.
	if unscaled.BitLen() <= 127 {
		if d := decimal128.FromBigInt(unscaled); d.FitsInPrecision(t.precision) {
			return d, nil
		}
	}
	return decimal128.Num{}, fmt.Errorf("doesn't fit %s", t)
}

// decodeProperties parses a jsonb value in Postgres's binary format: a
// version byte, then text. Anything but an object has no keys.
func decodeProperties(raw []byte) (map[string]json.RawMessage, error) {
	if raw == nil {
		return nil, nil
	}
	if len(raw) < 2 || raw[0] != 1 {
		return nil, errors.New("unknown jsonb version")
	}
	if raw[1] != '{' {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw[1:], &m); err != nil {
		return nil, err
	}
	return m, nil
}

// appendProperty adds a key's value to its column. A missing key and a JSON
// null are both null.
func appendProperty(b array.Builder, c column, value json.RawMessage) error {
	if value == nil || string(value) == "null" {
		b.AppendNull()
		return nil
	}
	switch b := b.(type) {
	case *array.Float64Builder:
		n, err := strconv.ParseFloat(string(value), 64)
		if err != nil {
			return errors.New("a number is too large for a double")
		}
		b.Append(n)
	case *array.BooleanBuilder:
		b.Append(string(value) == "true")
	case *array.StringBuilder:
		s := string(value)
		if !c.jsonText {
			if err := json.Unmarshal(value, &s); err != nil {
				return err
			}
		}
		b.Append(s)
	default:
		return fmt.Errorf("no property column of type %s", c.typ)
	}
	return nil
}

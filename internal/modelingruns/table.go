package modelingruns

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"sync/atomic"

	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/metadata"
	"github.com/apache/arrow-go/v18/parquet/schema"
	"github.com/apache/thrift/lib/go/thrift"
)

// Limits on files that may be crafted to fill the memory
// (docs/archive/modeling-runs/spec.md, The job).
const (
	maxFooterSize   = 16 << 20
	maxColumnMemory = 256 << 20
	maxColumns      = 500

	// maxFooterStructs is the most entries in a footer. Each takes 3 bytes or
	// more there, and 100 once parsed. A file of 500 columns has about 9 for
	// each column in each row group, so it can have over 200 row groups.
	maxFooterStructs = 1_000_000

	// maxDeltaBlock is the most values in a block of a delta encoding. Writers
	// use 128 to 2048. The decoder allocates whatever the page asks for.
	maxDeltaBlock = 1 << 16

	batchRows = 4096
)

// File is a file that can be read at any offset.
type File interface {
	io.ReaderAt
	Size() int64
}

// unusable is an error that's the file's fault. Any other error is a failure
// to read it.
type unusable struct{ msg string }

func (e unusable) Error() string { return e.msg }

func unusablef(format string, args ...any) error { return unusable{fmt.Sprintf(format, args...)} }

// source remembers the first failure to read a file, so that it isn't taken
// for a fault in the file.
type source struct {
	f   File
	err error
}

func (s *source) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset") // from a bad footer
	}
	n, err := s.f.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) && s.err == nil {
		s.err = err
	}
	return n, err
}

// table is a Parquet file with one value per row in each column.
type table struct {
	ctx  context.Context
	src  *source
	meta *metadata.FileMetaData
	rows int
	// columns are in the file's order.
	columns []tableColumn
}

type tableColumn struct {
	name string
	// index is the column's place in the file, or -1 if it's nested or
	// repeated, so that it doesn't hold one value per row.
	index int
	descr *schema.Column
}

// openTable reads a file's footer. The error is unusable if the file is at
// fault.
func openTable(ctx context.Context, f File) (*table, error) {
	t := &table{ctx: ctx, src: &source{f: f}}
	size := f.Size()
	var tail [8]byte
	if size < int64(len(tail)) {
		return nil, unusablef("isn't a Parquet file")
	}
	if _, err := t.src.ReadAt(tail[:], size-int64(len(tail))); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	switch string(tail[4:]) {
	case "PAR1":
	case "PARE":
		return nil, unusablef("is encrypted")
	default:
		return nil, unusablef("isn't a Parquet file")
	}
	n := int64(binary.LittleEndian.Uint32(tail[:4]))
	if n > maxFooterSize {
		return nil, unusablef("has a footer of %d bytes; the most allowed is %d", n, maxFooterSize)
	}
	if err := t.checkFooter(size-int64(len(tail))-n, n); err != nil {
		return nil, t.fault(err, "isn't a readable Parquet file")
	}

	var rdr *file.Reader
	err := safely(func() (err error) {
		if rdr, err = file.NewParquetReader(io.NewSectionReader(t.src, 0, size)); err == nil {
			t.meta = rdr.MetaData()
			t.rows, err = countRows(t.meta)
		}
		return err
	})
	if err != nil {
		return nil, t.fault(err, "isn't a readable Parquet file")
	}
	for i := range t.meta.Schema.NumColumns() {
		descr := t.meta.Schema.Column(i)
		c := tableColumn{name: descr.ColumnPath()[0], index: i, descr: descr}
		if len(descr.ColumnPath()) > 1 || descr.MaxRepetitionLevel() > 0 || descr.MaxDefinitionLevel() > 1 {
			c.index = -1
			if n := len(t.columns); n > 0 && t.columns[n-1].index < 0 && t.columns[n-1].name == c.name {
				continue // another part of the same nested column
			}
		}
		t.columns = append(t.columns, c)
	}
	return t, nil
}

// checkFooter walks the footer without keeping any of it, to count its entries.
func (t *table) checkFooter(at, size int64) error {
	footer := make([]byte, size)
	if n, err := t.src.ReadAt(footer, at); n < len(footer) {
		return fmt.Errorf("the footer can't be read: %w", err)
	}
	in := thrift.NewTMemoryBuffer()
	in.Buffer = bytes.NewBuffer(footer)
	return thrift.Skip(t.ctx, &structCounter{TProtocol: thrift.NewTCompactProtocolConf(in, nil)}, thrift.STRUCT, maxFooterDepth)
}

// maxFooterDepth is more than the format's own nesting.
const maxFooterDepth = 32

type structCounter struct {
	thrift.TProtocol
	n int
}

func (c *structCounter) ReadStructBegin(ctx context.Context) (string, error) {
	if c.n++; c.n > maxFooterStructs {
		return "", fmt.Errorf("its footer has over %d entries", maxFooterStructs)
	}
	return c.TProtocol.ReadStructBegin(ctx)
}

// countRows checks that the footer's row counts agree.
func countRows(meta *metadata.FileMetaData) (int, error) {
	total := int64(0)
	for i := range meta.NumRowGroups() {
		n := meta.RowGroup(i).NumRows()
		if n < 0 || n > math.MaxInt32 {
			return 0, fmt.Errorf("row group %d has %d rows", i, n)
		}
		if total += n; total > math.MaxInt32 {
			return 0, fmt.Errorf("it has over %d rows", math.MaxInt32)
		}
	}
	if total != meta.NumRows {
		return 0, fmt.Errorf("the footer says %d rows, and its row groups %d", meta.NumRows, total)
	}
	return int(total), nil
}

// fault turns an error met while using the file into one to return: a failure
// to read it if there was one, and otherwise the file's fault.
func (t *table) fault(err error, what string) error {
	if t.src.err != nil {
		return t.src.err
	}
	if ctxErr := t.ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return unusablef("%s: %s", what, clipLong(err.Error()))
}

func clipLong(s string) string {
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// safely calls into the Parquet library, which panics on some bad files.
func safely(f func() error) (err error) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case error:
			err = r
		default:
			err = fmt.Errorf("%v", r)
		}
	}()
	return f()
}

// cappedAllocator stops a column from using more memory than it may.
type cappedAllocator struct{ used atomic.Int64 }

var errColumnMemory = fmt.Errorf("reading it takes more than %d bytes of memory", maxColumnMemory)

func (a *cappedAllocator) take(n int) {
	if a.used.Add(int64(n)) > maxColumnMemory {
		panic(errColumnMemory)
	}
}

func (a *cappedAllocator) Allocate(size int) []byte {
	a.take(size)
	return memory.DefaultAllocator.Allocate(size)
}

func (a *cappedAllocator) Reallocate(size int, b []byte) []byte {
	a.take(size - len(b))
	return memory.DefaultAllocator.Reallocate(size, b)
}

func (a *cappedAllocator) Free(b []byte) {
	a.used.Add(-int64(len(b)))
	memory.DefaultAllocator.Free(b)
}

const sliceSize = 24

// pageGuard checks each page before it's decoded. Some decoders allocate what
// a page asks for, outside the allocator.
type pageGuard struct {
	file.PageReader
	alloc    *cappedAllocator
	nullable bool
	rowsLeft int64
	err      error
}

func (g *pageGuard) Next() bool {
	if g.err != nil || !g.PageReader.Next() {
		return false
	}
	g.err = g.check(g.PageReader.Page())
	return g.err == nil
}

func (g *pageGuard) Err() error {
	if g.err != nil {
		return g.err
	}
	return g.PageReader.Err()
}

func (g *pageGuard) check(p file.Page) error {
	values := p.Data()
	switch p := p.(type) {
	case *file.DataPageV1:
		if g.nullable {
			// The definition levels come first, after their length.
			if len(values) < 4 {
				return errors.New("a page ends early")
			}
			n := int64(binary.LittleEndian.Uint32(values))
			if p.DefinitionLevelEncoding() != parquet.Encodings.RLE || n > int64(len(values)-4) {
				return errors.New("a page's definition levels can't be read")
			}
			values = values[4+n:]
		}
	case *file.DataPageV2:
		n := int64(p.DefinitionLevelByteLen()) + int64(p.RepetitionLevelByteLen())
		if p.DefinitionLevelByteLen() < 0 || p.RepetitionLevelByteLen() < 0 || n > int64(len(values)) {
			return errors.New("a page's levels can't be read")
		}
		values = values[n:]
	case *file.DictionaryPage:
		// The decoder unpacks it outside the allocator. An empty text takes 4
		// bytes in the page, and a slice's 24 in memory.
		if n := int64(p.NumValues()); n < 0 || g.alloc.used.Add(n*sliceSize) > maxColumnMemory {
			return errColumnMemory
		}
		return nil
	default:
		return nil // the reader passes over it
	}
	if n := int64(p.NumValues()); n < 0 || n > g.rowsLeft {
		return errors.New("a page has more values than its row group has rows")
	}
	g.rowsLeft -= int64(p.NumValues())

	switch e := parquet.Encoding(p.Encoding()); e {
	case parquet.Encodings.Plain, parquet.Encodings.PlainDict, parquet.Encodings.RLEDict, parquet.Encodings.RLE,
		parquet.Encodings.ByteStreamSplit:
	case parquet.Encodings.DeltaBinaryPacked, parquet.Encodings.DeltaLengthByteArray:
		if block, n := binary.Uvarint(values); n <= 0 || block > maxDeltaBlock {
			return fmt.Errorf("a %s page has blocks of more than %d values", e, maxDeltaBlock)
		}
	default:
		// DELTA_BYTE_ARRAY above all: it rebuilds each value from the one
		// before, so a few kilobytes can stand for gigabytes.
		return fmt.Errorf("it uses the %s encoding, which civil-os doesn't read", e)
	}
	return nil
}

// batchReader is the part of the library's typed column readers used here.
// ReadBatchInPage, unlike ReadBatch, doesn't copy text, so a long value that's
// repeated through a dictionary stays one value.
type batchReader[T any] interface {
	ReadBatchInPage(batchSize int64, values []T, defLvls, repLvls []int16) (total int64, valuesRead int, err error)
}

// readColumn calls row for each row of a column, in order, with its value or
// null. A value is only valid during the call.
func readColumn[T any](t *table, c tableColumn, row func(i int, v T, null bool)) error {
	var (
		values   = make([]T, batchRows)
		levels   = make([]int16, batchRows)
		nullable = c.descr.MaxDefinitionLevel() > 0
		next     int
		zero     T
	)
	fault := func(err error) error { return t.fault(err, "can't be read") }
	for g := range t.meta.NumRowGroups() {
		left := t.meta.RowGroup(g).NumRows()
		if left == 0 {
			continue
		}
		var column batchReader[T]
		if err := safely(func() (err error) {
			column, err = openChunk[T](t, g, c, nullable, left)
			return err
		}); err != nil {
			return fault(err)
		}
		for left > 0 {
			if err := t.ctx.Err(); err != nil {
				return err
			}
			var (
				n    int64
				read int
			)
			if err := safely(func() (err error) {
				n, read, err = column.ReadBatchInPage(min(left, batchRows), values, levels, nil)
				return err
			}); err != nil {
				return fault(err)
			}
			if n <= 0 || n > left {
				return fault(errors.New("it ends before the last row"))
			}
			used := 0
			for i := range int(n) {
				null := nullable && levels[i] == 0
				if null {
					row(next, zero, true)
				} else {
					if used == read {
						return fault(errors.New("a page has fewer values than it says"))
					}
					row(next, values[used], false)
					used++
				}
				next++
			}
			left -= n
		}
	}
	return nil
}

// openChunk opens one row group's part of a column. Each has an allocator of
// its own, since the library frees some buffers late.
func openChunk[T any](t *table, group int, c tableColumn, nullable bool, rows int64) (batchReader[T], error) {
	alloc := &cappedAllocator{}
	props := parquet.NewReaderProperties(alloc)
	props.BufferedStreamEnabled = true // without it, a chunk is read whole
	rdr, err := file.NewParquetReader(io.NewSectionReader(t.src, 0, t.src.f.Size()),
		file.WithReadProps(props), file.WithMetadata(t.meta))
	if err != nil {
		return nil, err
	}
	pages, err := rdr.RowGroup(group).GetColumnPageReader(c.index)
	if err != nil {
		return nil, err
	}
	// RowGroup.Column does the same, without the guard.
	column := file.NewColumnReader(c.descr, &pageGuard{PageReader: pages, alloc: alloc, nullable: nullable, rowsLeft: rows}, alloc, rdr.BufferPool())
	typed, ok := column.(batchReader[T])
	if !ok {
		return nil, fmt.Errorf("unexpected reader %T", column)
	}
	return typed, nil
}

// holds reports whether the column's type is one of the kind's.
func (c tableColumn) holds(k columnKind) bool {
	logical, physical := c.descr.LogicalType(), c.descr.PhysicalType()
	switch k {
	case kindID, kindText:
		return physical == parquet.Types.ByteArray && logical.Equals(schema.StringLogicalType{})
	case kindNumber:
		switch physical {
		case parquet.Types.Float, parquet.Types.Double:
			return logical.IsNone()
		case parquet.Types.Int32, parquet.Types.Int64, parquet.Types.ByteArray, parquet.Types.FixedLenByteArray:
			_, ok := decimalScale(logical)
			return ok
		}
		return false
	case kindInt32:
		return physical == parquet.Types.Int32 && (logical.IsNone() || logical.Equals(schema.NewIntLogicalType(32, true)))
	case kindBoolean:
		return physical == parquet.Types.Boolean
	}
	return false
}

// typeName is the column's type, for a message.
func (c tableColumn) typeName() string {
	if c.index < 0 {
		return "a list or other nested type"
	}
	if logical := c.descr.LogicalType(); !logical.IsNone() {
		return logical.String()
	}
	return c.descr.PhysicalType().String()
}

func decimalScale(logical schema.LogicalType) (int32, bool) {
	switch d := logical.(type) {
	case schema.DecimalLogicalType:
		return d.Scale(), true
	case *schema.DecimalLogicalType:
		return d.Scale(), true
	}
	return 0, false
}

// readNumbers reads a kindNumber column.
func (t *table) readNumbers(c tableColumn, row func(i int, v float64, null bool)) error {
	scale, _ := decimalScale(c.descr.LogicalType())
	unit := math.Pow10(int(scale))
	switch c.descr.PhysicalType() {
	case parquet.Types.Double:
		return readColumn(t, c, row)
	case parquet.Types.Float:
		return readColumn(t, c, func(i int, v float32, null bool) { row(i, float64(v), null) })
	case parquet.Types.Int32:
		return readColumn(t, c, func(i int, v int32, null bool) { row(i, float64(v)/unit, null) })
	case parquet.Types.Int64:
		return readColumn(t, c, func(i int, v int64, null bool) { row(i, float64(v)/unit, null) })
	case parquet.Types.FixedLenByteArray:
		if c.descr.TypeLength() > maxDecimalBytes {
			return unusablef("has decimals of %d bytes", c.descr.TypeLength())
		}
		return readColumn(t, c, func(i int, v parquet.FixedLenByteArray, null bool) { row(i, decimal(v)/unit, null) })
	case parquet.Types.ByteArray:
		return readColumn(t, c, func(i int, v parquet.ByteArray, null bool) { row(i, decimal(v)/unit, null) })
	}
	return fmt.Errorf("column %s isn't a number", c.name)
}

// maxDecimalBytes is the size of a decimal of 76 digits, the most that common
// tools write.
const maxDecimalBytes = 32

// decimal reads a big-endian two's complement integer. One that's too long
// isn't a number.
func decimal(b []byte) float64 {
	if len(b) > maxDecimalBytes {
		return math.NaN()
	}
	if len(b) <= 8 {
		n := int64(0)
		if len(b) > 0 && b[0]&0x80 != 0 {
			n = -1
		}
		for _, x := range b {
			n = n<<8 | int64(x)
		}
		return float64(n)
	}
	n := new(big.Int).SetBytes(b)
	if b[0]&0x80 != 0 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), uint(len(b))*8))
	}
	f, _ := new(big.Float).SetInt(n).Float64()
	return f
}

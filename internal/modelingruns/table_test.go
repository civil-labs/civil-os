package modelingruns

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/klauspost/compress/snappy"
)

// readAll reads a file's columns into text, as row 1's values, row 2's, ...
func readAll(t testing.TB, data []byte) ([]string, error) {
	t.Helper()
	tab, err := openTable(context.Background(), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	rows := make([]string, tab.rows)
	for _, c := range tab.columns {
		switch {
		case c.holds(kindText):
			err = readColumn(tab, c, func(i int, v parquet.ByteArray, null bool) { rows[i] += fmt.Sprintf("%s %v|", v, null) })
		case c.holds(kindNumber):
			err = tab.readNumbers(c, func(i int, v float64, null bool) { rows[i] += fmt.Sprintf("%v %v|", v, null) })
		case c.holds(kindInt32):
			err = readColumn(tab, c, func(i int, v int32, null bool) { rows[i] += fmt.Sprintf("%v %v|", v, null) })
		case c.holds(kindBoolean):
			err = readColumn(tab, c, func(i int, v, null bool) { rows[i] += fmt.Sprintf("%v %v|", v, null) })
		default:
			err = fmt.Errorf("column %s is %s", c.name, c.typeName())
		}
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// TestReadColumn reads what a writer may choose: codecs, page versions,
// encodings and row group sizes.
func TestReadColumn(t *testing.T) {
	const n = 5000 // over one batch
	f := newFrame(field("text", textType), field("number", floatType), field("whole", intType), field("flag", boolType),
		arrow.Field{Name: "required", Type: floatType})
	var want []string
	for i := range n {
		text, number, whole, flag := fmt.Sprint("model ", i%7), float64(i)/3, i-10, i%2 == 0
		if i%5 == 0 || i > 4500 {
			f.add(nil, number, nil, flag, number)
			want = append(want, fmt.Sprintf(" true|%v false|0 true|%v false|%v false|", number, flag, number))
			continue
		}
		f.add(text, nil, whole, nil, number)
		want = append(want, fmt.Sprintf("%s false|0 true|%d false|false true|%v false|", text, whole, number))
	}
	page := parquet.WithDataPageSize(2048)
	plain := parquet.WithDictionaryDefault(false)
	for name, props := range map[string][]parquet.WriterProperty{
		"defaults":     nil,
		"zstd":         {parquet.WithCompression(compress.Codecs.Zstd), page},
		"gzip":         {parquet.WithCompression(compress.Codecs.Gzip), page, parquet.WithMaxRowGroupLength(900)},
		"brotli":       {parquet.WithCompression(compress.Codecs.Brotli), page},
		"lz4":          {parquet.WithCompression(compress.Codecs.Lz4Raw), page},
		"uncompressed": {parquet.WithCompression(compress.Codecs.Uncompressed), page},
		"version 2":    {parquet.WithDataPageVersion(parquet.DataPageV2), page},
		"plain":        {plain, page},
		"byte stream split": {plain, page, parquet.WithEncodingFor("number", parquet.Encodings.ByteStreamSplit),
			parquet.WithEncodingFor("required", parquet.Encodings.ByteStreamSplit)},
		"delta": {plain, page, parquet.WithEncodingFor("whole", parquet.Encodings.DeltaBinaryPacked),
			parquet.WithEncodingFor("text", parquet.Encodings.DeltaLengthByteArray)},
		"delta, version 2": {plain, page, parquet.WithDataPageVersion(parquet.DataPageV2),
			parquet.WithEncodingFor("whole", parquet.Encodings.DeltaBinaryPacked),
			parquet.WithEncodingFor("text", parquet.Encodings.DeltaLengthByteArray)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := readAll(t, f.encode(t, append([]parquet.WriterProperty{parquet.WithMaxRowGroupLength(n)}, props...)...))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(want) {
				t.Fatalf("%d rows, want %d", len(got), len(want))
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("row %d: %q, want %q", i, got[i], want[i])
				}
			}
		})
	}
	data := f.encode(t, plain, parquet.WithEncodingFor("text", parquet.Encodings.DeltaByteArray))
	if _, err := readAll(t, data); err == nil || !strings.Contains(err.Error(), "can't be read: it uses the DELTA_BYTE_ARRAY encoding") {
		t.Errorf("DELTA_BYTE_ARRAY: %v", err)
	}
}

func footerOnly(meta []byte) []byte {
	out := append([]byte("PAR1"), meta...)
	return append(binary.LittleEndian.AppendUint32(out, uint32(len(meta))), "PAR1"...)
}

func TestOpenTableRefuses(t *testing.T) {
	good := newFixture().run[filePredictions].encode(t)
	tooLong := bytes.Clone(good)
	binary.LittleEndian.PutUint32(tooLong[len(good)-8:], maxFooterSize+1)
	beyond := bytes.Clone(good)
	binary.LittleEndian.PutUint32(beyond[len(good)-8:], uint32(len(good)))

	// A footer with a version, and a list of schema elements that each have an
	// empty name: 3 bytes each, and far more once parsed.
	list := binary.AppendUvarint([]byte{0x15, 0x02, 0x19, 0xfc}, maxFooterStructs)
	tiny := append(list, bytes.Repeat([]byte{0x48, 0, 0}, maxFooterStructs)...)
	// The same, but only its length says so.
	lying := binary.AppendUvarint([]byte{0x15, 0x02, 0x19, 0xfc}, math.MaxInt32)

	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"empty":                         {nil, "isn't a Parquet file"},
		"text":                          {[]byte("parcel_id,value\n"), "isn't a Parquet file"},
		"encrypted":                     {append(bytes.Clone(good[:len(good)-4]), "PARE"...), "is encrypted"},
		"cut short":                     {good[:len(good)-100], "isn't a Parquet file"},
		"a footer that's too long":      {tooLong, "has a footer of 16777217 bytes; the most allowed is 16777216"},
		"a footer longer than the file": {beyond, "isn't a readable Parquet file"},
		"a footer of tiny entries":      {footerOnly(tiny), "its footer has over 1000000 entries"},
		"a footer that lies":            {footerOnly(lying), "isn't a readable Parquet file"},
		"an empty footer":               {footerOnly([]byte{0}), "isn't a readable Parquet file"},
	} {
		_, err := openTable(context.Background(), bytes.NewReader(c.data))
		var bad unusable
		if !errors.As(err, &bad) || !strings.Contains(bad.msg, c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestPageGuard: pages that would make the decoders use far more memory than
// the page does, or read past it.
func TestPageGuard(t *testing.T) {
	v1 := func(n int32, e parquet.Encoding, data ...byte) file.Page {
		return file.NewDataPageV1(memory.NewBufferBytes(data), n, e, parquet.Encodings.RLE, parquet.Encodings.RLE, int32(len(data)))
	}
	v2 := func(levels int32, e parquet.Encoding, data ...byte) file.Page {
		return file.NewDataPageV2(memory.NewBufferBytes(data), 10, 0, 10, e, levels, 0, int32(len(data)), false)
	}
	block := binary.AppendUvarint(nil, maxDeltaBlock+128)
	delta := parquet.Encodings.DeltaBinaryPacked
	for name, c := range map[string]struct {
		page     file.Page
		nullable bool
		want     string
	}{
		"a plain page":                  {v1(10, parquet.Encodings.Plain), false, ""},
		"more values than rows":         {v1(11, parquet.Encodings.Plain), false, "more values"},
		"fewer than no values":          {v1(-1, parquet.Encodings.Plain), false, "more values"},
		"no levels":                     {v1(10, parquet.Encodings.Plain, 1, 0), true, "ends early"},
		"levels past the end":           {v1(10, parquet.Encodings.Plain, 9, 0, 0, 0, 1), true, "levels"},
		"levels past the end, v2":       {v2(9, parquet.Encodings.Plain, 1), true, "levels"},
		"fewer than no levels, v2":      {v2(-1, parquet.Encodings.Plain, 1), true, "levels"},
		"a delta block":                 {v1(10, delta, 128, 1), false, ""},
		"a huge delta block":            {v1(10, delta, block...), false, "blocks"},
		"a huge block after levels":     {v1(10, delta, append([]byte{2, 0, 0, 0, 20, 1}, block...)...), true, "blocks"},
		"a huge block after levels, v2": {v2(2, delta, append([]byte{20, 1}, block...)...), true, "blocks"},
		"a huge block of lengths":       {v1(10, parquet.Encodings.DeltaLengthByteArray, block...), false, "blocks"},
		"a delta page of nothing":       {v1(10, delta), false, "blocks"},
		"prefixes":                      {v1(10, parquet.Encodings.DeltaByteArray), false, "DELTA_BYTE_ARRAY"},
		"a dictionary":                  {file.NewDictionaryPage(memory.NewBufferBytes(nil), 1000, parquet.Encodings.Plain), false, ""},
		"a dictionary of empty text":    {file.NewDictionaryPage(memory.NewBufferBytes(nil), 12_000_000, parquet.Encodings.Plain), false, errColumnMemory.Error()},
	} {
		g := &pageGuard{alloc: &cappedAllocator{}, nullable: c.nullable, rowsLeft: 10}
		err := g.check(c.page)
		if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestCodecsStop: no codec unpacks more than the page says.
func TestCodecsStop(t *testing.T) {
	const size = 64 << 20
	zeros := make([]byte, size)
	for _, c := range []compress.Compression{
		compress.Codecs.Zstd, compress.Codecs.Snappy, compress.Codecs.Gzip, compress.Codecs.Brotli, compress.Codecs.Lz4Raw,
	} {
		codec, err := compress.GetCodec(c)
		if err != nil {
			t.Fatal(err)
		}
		packed := codec.Encode(nil, zeros)
		for _, dst := range [][]byte{nil, {}, make([]byte, 100), make([]byte, 100, 200)} {
			var got []byte
			before := totalAlloc()
			err := safely(func() (err error) { got, err = compress.Decode(codec, dst, packed); return err })
			if grew := totalAlloc() - before; grew > size/4 {
				t.Errorf("%s into %d bytes: used %d bytes of memory", c, len(dst), grew)
			}
			if err == nil && len(got) > len(dst) {
				t.Errorf("%s into %d bytes: gave %d", c, len(dst), len(got))
			}
		}
		got, err := compress.Decode(codec, make([]byte, size), packed)
		if err != nil || !bytes.Equal(got, zeros) {
			t.Errorf("%s: %d bytes, %v", c, len(got), err)
		}
	}
	codec, _ := compress.GetCodec(compress.Codecs.Snappy)
	if _, err := compress.Decode(codec, make([]byte, 3), snappy.Encode(nil, []byte("four"))); err == nil {
		t.Error("snappy unpacked 4 bytes into 3")
	}
}

// TestColumnMemory: a column that needs too much memory is refused, and the
// memory isn't used.
func TestColumnMemory(t *testing.T) {
	f := newFrame(field("text", textType))
	text := strings.Repeat("a", 90<<20)
	for range 3 {
		f.add(text)
	}
	data := f.encode(t, parquet.WithDictionaryDefault(false), parquet.WithStats(false), parquet.WithDataPageSize(1<<30),
		parquet.WithCompression(compress.Codecs.Zstd))
	f.rows, text = nil, ""
	before := totalAlloc()
	_, err := readAll(t, data)
	var bad unusable
	if !errors.As(err, &bad) {
		t.Errorf("a page of 270 MiB in %d bytes: %v", len(data), err)
	}
	if grew := totalAlloc() - before; grew > maxColumnMemory {
		t.Errorf("used %d bytes", grew)
	}
}

func TestCappedAllocator(t *testing.T) {
	a := &cappedAllocator{}
	b := a.Reallocate(200, a.Allocate(100))
	if a.used.Load() != 200 {
		t.Errorf("%d bytes in use, want 200", a.used.Load())
	}
	a.Free(b)
	if a.used.Load() != 0 {
		t.Errorf("%d bytes in use after they were freed", a.used.Load())
	}
	if err := safely(func() error { a.Allocate(maxColumnMemory + 1); return nil }); !errors.Is(err, errColumnMemory) {
		t.Errorf("over the limit: %v", err)
	}
}

// TestDamagedFile changes each byte of a small file in turn. The file is then
// fine or unusable, and reading it never panics or uses a lot of memory.
func TestDamagedFile(t *testing.T) {
	f := newFrame(field("text", textType), field("number", floatType), field("whole", intType))
	for i := range 20 {
		f.add(fmt.Sprint("m", i%3), float64(i), i)
	}
	f.add()
	for name, props := range map[string][]parquet.WriterProperty{
		"snappy": nil,
		"zstd":   {parquet.WithCompression(compress.Codecs.Zstd), parquet.WithDataPageVersion(parquet.DataPageV2)},
		"delta": {parquet.WithDictionaryDefault(false), parquet.WithCompression(compress.Codecs.Uncompressed),
			parquet.WithEncodingFor("whole", parquet.Encodings.DeltaBinaryPacked),
			parquet.WithEncodingFor("text", parquet.Encodings.DeltaLengthByteArray)},
	} {
		good := f.encode(t, append([]parquet.WriterProperty{parquet.WithMaxRowGroupLength(1000)}, props...)...)
		for i := range good {
			for _, change := range []byte{0xff, 0x80, 0x01} {
				data := bytes.Clone(good)
				data[i] ^= change
				before := totalAlloc()
				_, err := readAll(t, data)
				if grew := totalAlloc() - before; grew > maxColumnMemory+(64<<20) {
					t.Errorf("%s, byte %d ^ %#x: used %d bytes", name, i, change, grew)
				}
				var bad unusable
				if err != nil && !errors.As(err, &bad) && !strings.HasPrefix(err.Error(), "column ") {
					t.Errorf("%s, byte %d ^ %#x: %v", name, i, change, err)
				}
			}
		}
	}
}

func TestDecimal(t *testing.T) {
	for _, c := range []struct {
		b    []byte
		want float64
	}{
		{nil, 0}, {[]byte{5}, 5}, {[]byte{0xff}, -1}, {[]byte{0xff, 0x00}, -256}, {[]byte{1, 0, 0, 0, 0, 0, 0, 0, 0}, 1 << 64},
		{bytes.Repeat([]byte{0xff}, 16), -1}, {bytes.Repeat([]byte{0xff}, 8), -1},
		{append([]byte{0x80}, make([]byte, 15)...), -math.Pow(2, 127)}, {make([]byte, 33), math.NaN()},
	} {
		if got := decimal(c.b); got != c.want && !(math.IsNaN(got) && math.IsNaN(c.want)) {
			t.Errorf("decimal(%x) = %v, want %v", c.b, got, c.want)
		}
	}
}

// totalAlloc is all the memory asked for so far.
func totalAlloc() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.TotalAlloc
}

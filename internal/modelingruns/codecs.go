package modelingruns

import (
	"fmt"

	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/klauspost/compress/snappy"
	"github.com/klauspost/compress/zstd"
)

// The Parquet library gives a codec a buffer of the size a page says it
// unpacks to, and checks the size of what comes back. By then some codecs have
// unpacked everything: zstd always, Snappy if its own header asks for more, and
// gzip and Brotli if the page says it's empty. So a small file can fill the
// memory. These stop at the buffer's size. They replace the library's codecs
// for the whole process, and read every valid page the same way.
func init() {
	for _, c := range []compress.Compression{
		compress.Codecs.Zstd, compress.Codecs.Snappy, compress.Codecs.Gzip, compress.Codecs.Brotli,
	} {
		codec, err := compress.GetCodec(c)
		if err != nil {
			panic(err) // the library registers all four itself
		}
		decode := codec.(compress.ErrorCodec).DecodeWithError
		switch c {
		case compress.Codecs.Zstd:
			decode = decodeZstd
		case compress.Codecs.Snappy:
			inner := decode
			decode = func(dst, src []byte) ([]byte, error) {
				n, err := snappy.DecodedLen(src)
				if err == nil && n > len(dst) {
					err = errPageTooLong(len(dst))
				}
				if err != nil {
					return nil, err
				}
				return inner(dst, src)
			}
		}
		compress.RegisterCodec(c, boundedCodec{codec, decode})
	}
}

type boundedCodec struct {
	compress.Codec
	decode func(dst, src []byte) ([]byte, error)
}

// DecodeWithError unpacks src into dst, and fails if it doesn't fit.
func (c boundedCodec) DecodeWithError(dst, src []byte) ([]byte, error) {
	if dst == nil {
		dst = []byte{} // nil asks gzip and Brotli for a buffer of any size
	}
	return c.decode(dst, src)
}

func errPageTooLong(size int) error {
	return fmt.Errorf("the page unpacks to more than the %d bytes it declares", size)
}

var zstdDecoder = func() *zstd.Decoder {
	d, err := zstd.NewReader(nil, zstd.WithDecodeAllCapLimit(true))
	if err != nil {
		panic(err) // only for invalid options
	}
	return d
}()

func decodeZstd(dst, src []byte) ([]byte, error) {
	return zstdDecoder.DecodeAll(src, dst[:0:len(dst)])
}

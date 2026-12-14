package objectstore

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"slices"

	"connectrpc.com/connect"
)

// Algorithm is a checksum algorithm, named as the catalog's
// checksum_algorithm column stores it. Adding one is a value here, its hash
// and size below, its store handling in the signers, and a purpose that
// accepts it: no message change and no migration.
type Algorithm string

// SHA256 is the only algorithm today. Purposes holding legal records accept
// cryptographic hashes only.
const SHA256 Algorithm = "sha256"

// algorithmSpec is what the package needs per algorithm.
type algorithmSpec struct {
	size    int // digest length in bytes
	newHash func() hash.Hash
}

var algorithms = map[Algorithm]algorithmSpec{
	SHA256: {sha256.Size, sha256.New},
}

func (a Algorithm) known() bool { _, ok := algorithms[a]; return ok }

// size is the digest length in bytes, or 0 for an unknown algorithm.
func (a Algorithm) size() int { return algorithms[a].size }

// newHash returns a streaming hash for a known algorithm.
func (a Algorithm) newHash() hash.Hash { return algorithms[a].newHash() }

// Checksum is a digest and the algorithm that made it.
type Checksum struct {
	Algorithm Algorithm
	Value     []byte
}

// Hex returns the digest as lower-case hex, as the public API carries it.
func (c Checksum) Hex() string { return hex.EncodeToString(c.Value) }

// DeclaredChecksum is a checksum as a client declares it: an algorithm,
// which may be empty or unknown, and a hex value not yet checked.
type DeclaredChecksum struct {
	Algorithm Algorithm
	Hex       string
}

// parseHex checks a declared value is lower-case hex of the algorithm's
// length and decodes it.
func parseHex(a Algorithm, s string) ([]byte, error) {
	if len(s) != 2*a.size() {
		return nil, newError(connect.CodeInvalidArgument, "%s checksum must be %d hex digits, got %d", a, 2*a.size(), len(s))
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return nil, newError(connect.CodeInvalidArgument, "%s checksum must be lower-case hex", a)
		}
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, wrapError(connect.CodeInvalidArgument, err, "%s checksum", a)
	}
	return b, nil
}

// chooseChecksum picks the purpose's most preferred algorithm among the
// declared checksums and returns that checksum, parsed. An empty, unknown
// or repeated algorithm, or a malformed value for a known one, is
// InvalidArgument. A request with none the purpose accepts is an
// *UnsupportedChecksumError listing the accepted algorithms.
func chooseChecksum(p Purpose, declared []DeclaredChecksum) (Checksum, error) {
	if len(declared) == 0 {
		return Checksum{}, newError(connect.CodeInvalidArgument, "at least one checksum is required")
	}
	parsed := make(map[Algorithm][]byte, len(declared))
	for _, d := range declared {
		switch {
		case d.Algorithm == "":
			return Checksum{}, newError(connect.CodeInvalidArgument, "checksum algorithm is unspecified")
		case !d.Algorithm.known():
			return Checksum{}, newError(connect.CodeInvalidArgument, "unknown checksum algorithm %q", d.Algorithm)
		}
		if _, dup := parsed[d.Algorithm]; dup {
			return Checksum{}, newError(connect.CodeInvalidArgument, "checksum algorithm %s given twice", d.Algorithm)
		}
		v, err := parseHex(d.Algorithm, d.Hex)
		if err != nil {
			return Checksum{}, err
		}
		parsed[d.Algorithm] = v
	}
	for _, a := range p.Checksums {
		if v, ok := parsed[a]; ok {
			return Checksum{Algorithm: a, Value: v}, nil
		}
	}
	return Checksum{}, &UnsupportedChecksumError{Accepted: slices.Clone(p.Checksums)}
}

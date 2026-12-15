// Package etag encodes the per-row etag of a bitemporal record
// (docs/archive/address-writes/spec.md, Concurrency). The reader puts it on reads and
// the writer checks it on writes, so both use this one encoding.
//
// Rows without legal time, such as countries (docs/archive/country-writes/spec.md,
// Etag), use EncodeVersion and DecodeVersion: the same format with a flag of
// its own, so neither kind of token is accepted as the other.
//
// Every token names the type of row it came from, its Kind, and a decoder
// rejects a token of another kind (docs/archive/administrative-area-writes/spec.md,
// Etag). Rows of two types written in one transaction share a
// system_updated_at, so without the kind their tokens could match.
//
// A token names one legal row of a record by its legal_valid_from, which the
// exclusion constraint makes unique per record, and versions it by its
// system_updated_at, which the history trigger moves on every update. It is
// opaque to clients and isn't signed: a forged token can only fail the
// caller's own write.
package etag

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

// prefix versions the format, so it can change without misreading old tokens.
const prefix = "v1."

// Kind is the type of row a token came from.
type Kind byte

// The kinds of row with an etag. 0 is never a kind, so a zeroed payload is
// invalid.
const (
	KindAddress            Kind = 1
	KindCountry            Kind = 2
	KindAdministrativeArea Kind = 3
	// A parcel's attribute row and its geometry row are on separate legal
	// timelines, each with its own etag (docs/archive/parcel-writes/spec.md, Etags).
	KindParcelAttributes Kind = 4
	KindParcelGeometry   Kind = 5
	// Land uses and their types have no legal time
	// (docs/archive/land-use-writes/spec.md, Etag).
	KindLandUse     Kind = 6
	KindLandUseType Kind = 7
	// Improvement types have no legal time either
	// (docs/archive/improvement-type-writes/spec.md, Etag).
	KindImprovementType Kind = 8
	// Affordance types have no legal time either
	// (docs/archive/affordance-type-writes/spec.md, Etag).
	KindAffordanceType Kind = 9
	// A party's attribute rows (docs/archive/party-writes/spec.md, Etags).
	KindPartyAttributes Kind = 10
	// Neighborhoods and their definitions have no legal time; a parcel's
	// neighborhood assignments under one definition are a legal timeline
	// (docs/archive/neighborhood-writes/spec.md, Etags).
	KindNeighborhood           Kind = 11
	KindNeighborhoodDefinition Kind = 12
	KindParcelNeighborhood     Kind = 13
)

// Flag byte values: whether the row's legal range is bounded below, or the
// row has no legal time.
const (
	flagBounded     byte = 0
	flagUnbounded   byte = 1
	flagNoLegalTime byte = 2
)

// payloadLen is the kind and flag bytes plus two int64 microsecond times.
const payloadLen = 1 + 1 + 8 + 8

// Offsets in the payload.
const (
	offKind    = 0
	offFlag    = 1
	offFrom    = 2
	offVersion = 10
)

// ErrInvalid is returned by Decode for anything Encode didn't produce.
var ErrInvalid = errors.New("invalid etag")

// Encode returns the etag of a row of kind whose legal range starts at
// legalFrom (nil when unbounded below) and whose system_updated_at is
// version. Times are kept to the microsecond, Postgres's timestamptz
// precision.
func Encode(kind Kind, legalFrom *time.Time, version time.Time) string {
	buf := make([]byte, payloadLen)
	buf[offKind] = byte(kind)
	if legalFrom == nil {
		buf[offFlag] = flagUnbounded
	} else {
		buf[offFlag] = flagBounded
		binary.BigEndian.PutUint64(buf[offFrom:offVersion], uint64(legalFrom.UnixMicro()))
	}
	binary.BigEndian.PutUint64(buf[offVersion:], uint64(version.UnixMicro()))
	return prefix + base64.RawURLEncoding.EncodeToString(buf)
}

// Decode reverses Encode for a token of kind. legalFrom is nil when the row
// is unbounded below. The times are in UTC. A token of another kind is
// ErrInvalid.
func Decode(kind Kind, token string) (legalFrom *time.Time, version time.Time, err error) {
	buf, err := payload(kind, token)
	if err != nil {
		return nil, time.Time{}, err
	}
	from := int64(binary.BigEndian.Uint64(buf[offFrom:offVersion]))
	switch buf[offFlag] {
	case flagBounded:
		t := time.UnixMicro(from).UTC()
		legalFrom = &t
	case flagUnbounded:
		if from != 0 {
			return nil, time.Time{}, ErrInvalid
		}
	default:
		return nil, time.Time{}, ErrInvalid
	}
	version = time.UnixMicro(int64(binary.BigEndian.Uint64(buf[offVersion:]))).UTC()
	return legalFrom, version, nil
}

// EncodeVersion returns the etag of a row of kind without legal time whose
// system_updated_at is version, kept to the microsecond.
func EncodeVersion(kind Kind, version time.Time) string {
	buf := make([]byte, payloadLen)
	buf[offKind] = byte(kind)
	buf[offFlag] = flagNoLegalTime
	binary.BigEndian.PutUint64(buf[offVersion:], uint64(version.UnixMicro()))
	return prefix + base64.RawURLEncoding.EncodeToString(buf)
}

// DecodeVersion reverses EncodeVersion for a token of kind, in UTC. A token
// from Encode, or of another kind, is ErrInvalid.
func DecodeVersion(kind Kind, token string) (time.Time, error) {
	buf, err := payload(kind, token)
	if err != nil {
		return time.Time{}, err
	}
	if buf[offFlag] != flagNoLegalTime || binary.BigEndian.Uint64(buf[offFrom:offVersion]) != 0 {
		return time.Time{}, ErrInvalid
	}
	return time.UnixMicro(int64(binary.BigEndian.Uint64(buf[offVersion:]))).UTC(), nil
}

// payload strips the prefix and decodes a token of the right length and
// kind.
func payload(kind Kind, token string) ([]byte, error) {
	rest, ok := strings.CutPrefix(token, prefix)
	if !ok {
		return nil, ErrInvalid
	}
	buf, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(buf) != payloadLen || Kind(buf[offKind]) != kind {
		return nil, ErrInvalid
	}
	return buf, nil
}

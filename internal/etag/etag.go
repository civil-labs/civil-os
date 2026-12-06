// Package etag encodes the per-row etag of a bitemporal record
// (docs/archive/address-writes/spec.md, Concurrency). The reader puts it on reads and
// the writer checks it on writes, so both use this one encoding.
//
// Rows without legal time, such as countries (docs/archive/country-writes/spec.md,
// Etag), use EncodeVersion and DecodeVersion: the same format with a flag of
// its own, so neither kind of token is accepted as the other.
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

// Flag byte values: whether the row's legal range is bounded below, or the
// row has no legal time.
const (
	flagBounded     byte = 0
	flagUnbounded   byte = 1
	flagNoLegalTime byte = 2
)

// payloadLen is the flag byte plus two int64 microsecond times.
const payloadLen = 1 + 8 + 8

// ErrInvalid is returned by Decode for anything Encode didn't produce.
var ErrInvalid = errors.New("invalid etag")

// Encode returns the etag of a row whose legal range starts at legalFrom
// (nil when unbounded below) and whose system_updated_at is version. Times
// are kept to the microsecond, Postgres's timestamptz precision.
func Encode(legalFrom *time.Time, version time.Time) string {
	buf := make([]byte, payloadLen)
	if legalFrom == nil {
		buf[0] = flagUnbounded
	} else {
		buf[0] = flagBounded
		binary.BigEndian.PutUint64(buf[1:9], uint64(legalFrom.UnixMicro()))
	}
	binary.BigEndian.PutUint64(buf[9:17], uint64(version.UnixMicro()))
	return prefix + base64.RawURLEncoding.EncodeToString(buf)
}

// Decode reverses Encode. legalFrom is nil when the row is unbounded below.
// The times are in UTC.
func Decode(token string) (legalFrom *time.Time, version time.Time, err error) {
	buf, err := payload(token)
	if err != nil {
		return nil, time.Time{}, err
	}
	from := int64(binary.BigEndian.Uint64(buf[1:9]))
	switch buf[0] {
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
	version = time.UnixMicro(int64(binary.BigEndian.Uint64(buf[9:17]))).UTC()
	return legalFrom, version, nil
}

// EncodeVersion returns the etag of a row without legal time whose
// system_updated_at is version, kept to the microsecond.
func EncodeVersion(version time.Time) string {
	buf := make([]byte, payloadLen)
	buf[0] = flagNoLegalTime
	binary.BigEndian.PutUint64(buf[9:17], uint64(version.UnixMicro()))
	return prefix + base64.RawURLEncoding.EncodeToString(buf)
}

// DecodeVersion reverses EncodeVersion, in UTC. A token from Encode is
// ErrInvalid.
func DecodeVersion(token string) (time.Time, error) {
	buf, err := payload(token)
	if err != nil {
		return time.Time{}, err
	}
	if buf[0] != flagNoLegalTime || binary.BigEndian.Uint64(buf[1:9]) != 0 {
		return time.Time{}, ErrInvalid
	}
	return time.UnixMicro(int64(binary.BigEndian.Uint64(buf[9:17]))).UTC(), nil
}

// payload strips the prefix and decodes a token of the right length.
func payload(token string) ([]byte, error) {
	rest, ok := strings.CutPrefix(token, prefix)
	if !ok {
		return nil, ErrInvalid
	}
	buf, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(buf) != payloadLen {
		return nil, ErrInvalid
	}
	return buf, nil
}

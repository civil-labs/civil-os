package etag

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	version := time.Date(2026, 11, 30, 12, 34, 56, 123456000, time.UTC)
	cases := []struct {
		name      string
		legalFrom *time.Time
	}{
		{"bounded", new(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC))},
		{"unbounded", nil},
		{"before 1970", new(time.Date(1901, 6, 15, 8, 0, 0, 1000, time.UTC))},
		{"microseconds", new(time.Date(2020, 1, 1, 0, 0, 0, 999999000, time.UTC))},
		{"other zone", new(time.Date(2020, 1, 1, 0, 0, 0, 0, time.FixedZone("x", -5*3600)))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			token := Encode(c.legalFrom, version)
			if !strings.HasPrefix(token, "v1.") {
				t.Errorf("token %q lacks the v1. prefix", token)
			}
			from, v, err := Decode(token)
			if err != nil {
				t.Fatalf("Decode(%q): %v", token, err)
			}
			if !v.Equal(version) {
				t.Errorf("version = %v, want %v", v, version)
			}
			switch {
			case c.legalFrom == nil && from != nil:
				t.Errorf("legalFrom = %v, want unbounded", *from)
			case c.legalFrom != nil && (from == nil || !from.Equal(*c.legalFrom)):
				t.Errorf("legalFrom = %v, want %v", from, *c.legalFrom)
			}
		})
	}
}

// Sub-microsecond precision is dropped, as Postgres stores microseconds.
func TestTruncatesToMicroseconds(t *testing.T) {
	v := time.Date(2026, 1, 1, 0, 0, 0, 1999, time.UTC)
	_, got, err := Decode(Encode(nil, v))
	if err != nil {
		t.Fatal(err)
	}
	if want := v.Truncate(time.Microsecond); !got.Equal(want) {
		t.Errorf("version = %v, want %v", got, want)
	}
}

// Different rows or versions give different tokens.
func TestDistinct(t *testing.T) {
	a := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	b := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	v1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	v2 := v1.Add(time.Microsecond)
	tokens := map[string]string{}
	for name, token := range map[string]string{
		"a v1":         Encode(&a, v1),
		"b v1":         Encode(&b, v1),
		"a v2":         Encode(&a, v2),
		"unbounded v1": Encode(nil, v1),
		"epoch v1":     Encode(new(time.Unix(0, 0)), v1),
	} {
		if other, dup := tokens[token]; dup {
			t.Errorf("%s and %s share token %q", name, other, token)
		}
		tokens[token] = name
	}
}

func TestDecodeRejects(t *testing.T) {
	valid := Encode(new(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)), time.Now())
	payload, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(valid, "v1."))
	enc := func(b []byte) string { return "v1." + base64.RawURLEncoding.EncodeToString(b) }
	withFlag := func(f byte) []byte {
		b := append([]byte(nil), payload...)
		b[0] = f
		return b
	}
	unboundedWithTime := withFlag(flagUnbounded) // keeps a non-zero legalFrom

	for name, token := range map[string]string{
		"empty":                 "",
		"no prefix":             strings.TrimPrefix(valid, "v1."),
		"other version":         "v2." + strings.TrimPrefix(valid, "v1."),
		"not base64":            "v1.!!!",
		"padded base64":         "v1." + base64.URLEncoding.EncodeToString(payload),
		"short":                 enc(payload[:len(payload)-1]),
		"long":                  enc(append(append([]byte(nil), payload...), 0)),
		"unknown flag":          enc(withFlag(2)),
		"unbounded with a time": enc(unboundedWithTime),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Decode(token); err != ErrInvalid {
				t.Errorf("Decode(%q) = %v, want ErrInvalid", token, err)
			}
		})
	}
}

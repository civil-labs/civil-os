package main

import (
	"regexp"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestTraceIDFromTraceparent(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	random := regexp.MustCompile(`^[0-9a-f]{32}$`)

	valid := map[string]string{
		"00-" + id + "-00f067aa0ba902b7-01":                  id,
		"  00-" + id + "-00f067aa0ba902b7-00  ":              id,
		"00-" + strings.ToUpper(id) + "-00f067aa0ba902b7-01": id,
		"01-" + id + "-00f067aa0ba902b7-01":                  id, // future version, same layout
	}
	for header, want := range valid {
		if got := traceIDFromTraceparent(header); got != want {
			t.Errorf("traceIDFromTraceparent(%q) = %q, want %q", header, got, want)
		}
	}

	invalid := []string{
		"",
		"garbage",
		"ff-" + id + "-00f067aa0ba902b7-01", // forbidden version
		"00-" + strings.Repeat("0", 32) + "-00f067aa0ba902b7-01", // all-zero trace ID
		"00-" + id[:31] + "-00f067aa0ba902b7-01",                 // short
		"00-" + id[:31] + "g-00f067aa0ba902b7-01",                // not hex
		"00-" + id + "-00f067aa0ba902b7",                         // missing flags
	}
	seen := map[string]bool{}
	for _, header := range invalid {
		got := traceIDFromTraceparent(header)
		if !random.MatchString(got) || got == id {
			t.Errorf("traceIDFromTraceparent(%q) = %q, want a fresh random ID", header, got)
		}
		if seen[got] {
			t.Errorf("random trace ID repeated: %s", got)
		}
		seen[got] = true
	}
}

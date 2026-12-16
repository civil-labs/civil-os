// Package tracectx reads trace IDs from W3C traceparent headers, for the
// trace_id columns and log lines that join a request to the work it caused.
package tracectx

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// FromTraceparent returns the trace ID from a W3C traceparent header
// ("00-<32 hex trace id>-<16 hex span id>-<2 hex flags>"), or a new random
// 32-hex-character ID when the header is absent or invalid.
func FromTraceparent(header string) string {
	parts := strings.Split(strings.TrimSpace(header), "-")
	if len(parts) == 4 && len(parts[0]) == 2 && parts[0] != "ff" && len(parts[1]) == 32 && len(parts[2]) == 16 && len(parts[3]) == 2 {
		traceID := strings.ToLower(parts[1])
		if _, err := hex.DecodeString(traceID); err == nil && traceID != strings.Repeat("0", 32) {
			return traceID
		}
	}
	return New()
}

// New returns a new random trace ID, for work no request started.
func New() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error on supported platforms
	return hex.EncodeToString(b)
}

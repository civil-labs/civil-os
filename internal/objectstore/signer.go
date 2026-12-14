package objectstore

import (
	"context"
	"mime"
	"time"
)

// SignedRequest is one HTTP request a client makes directly to the store:
// send Method to URL with exactly Headers.
type SignedRequest struct {
	URL     string
	Method  string
	Headers map[string]string
}

// putParams is what a signed PUT binds where the host can.
type putParams struct {
	contentType string
	size        int64
	checksum    Checksum
	lifetime    time.Duration
}

// getParams is what a signed GET sets.
type getParams struct {
	// fileName, if set, is the name the browser saves the file as.
	fileName string
	lifetime time.Duration
}

// signer signs requests for one bucket. The host sits behind it, so
// features never branch on the host.
type signer interface {
	signPut(ctx context.Context, key string, p putParams) (SignedRequest, error)
	signGet(ctx context.Context, key string, p getParams) (SignedRequest, error)
}

// contentDisposition is the attachment header for a download's file name,
// with RFC 2231 encoding for names outside ASCII.
func contentDisposition(fileName string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": fileName})
}

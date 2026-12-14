//go:build integration

package objectstore

// Step 2.1 of docs/archive/object-storage/plan.md: what an S3 presigned PUT made
// through gocloud's BeforeSign binds, and what SeaweedFS enforces. Kept as a
// test so an SDK upgrade that changes either fails here first.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gocloud.dev/blob"
	_ "gocloud.dev/blob/s3blob"
	"gocloud.dev/gcerrors"

	"github.com/civil-labs/civil-os/internal/testutil"
)

func TestS3PresignedPutBinds(t *testing.T) {
	sw := testutil.StartSeaweedFS(t)
	testutil.SetSeaweedFSCredentials(t)
	ctx := context.Background()
	bucket, err := blob.OpenBucket(ctx, sw.BucketURL(sw.NewBucket(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bucket.Close() })

	body := []byte("synthetic upload body for the presign spike")
	sum := sha256.Sum256(body)
	checksum := base64.StdEncoding.EncodeToString(sum[:])

	sign := func(t *testing.T, key string) string {
		t.Helper()
		u, err := bucket.SignedURL(ctx, key, &blob.SignedURLOptions{
			Method: http.MethodPut,
			Expiry: time.Minute,
			BeforeSign: func(as func(any) bool) error {
				var in *s3.PutObjectInput
				if !as(&in) {
					t.Fatal("BeforeSign: not an *s3.PutObjectInput")
				}
				in.ContentType = aws.String("text/plain")
				in.ContentLength = aws.Int64(int64(len(body)))
				in.ChecksumSHA256 = aws.String(checksum)
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	t.Run("signed URL", func(t *testing.T) {
		u, err := url.Parse(sign(t, "url"))
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		// Content-Length and Content-Type are signed headers. The SDK hoists
		// the checksum into the query string, where the signature covers it,
		// so the client doesn't send it as a header.
		if got, want := q.Get("X-Amz-SignedHeaders"), "content-length;content-type;host"; got != want {
			t.Errorf("X-Amz-SignedHeaders = %q, want %q", got, want)
		}
		if got := q.Get("X-Amz-Checksum-Sha256"); got != checksum {
			t.Errorf("X-Amz-Checksum-Sha256 = %q, want %q", got, checksum)
		}
		// request_checksum_calculation=when_required keeps the SDK's own
		// CRC32 out of the URL.
		for k := range q {
			if lk := strings.ToLower(k); lk == "x-amz-sdk-checksum-algorithm" || lk == "x-amz-checksum-crc32" {
				t.Errorf("unexpected query parameter %s", k)
			}
		}
	})

	other := bytes.Clone(body)
	other[0] ^= 0xff
	cases := []struct {
		name    string
		body    []byte
		headers map[string]string
		status  int
	}{
		{"matching body", body, map[string]string{"Content-Type": "text/plain"}, http.StatusOK},
		{"longer body", append(bytes.Clone(body), '!'), map[string]string{"Content-Type": "text/plain"}, http.StatusForbidden},
		{"shorter body", body[:len(body)-1], map[string]string{"Content-Type": "text/plain"}, http.StatusForbidden},
		{"same length, other bytes", other, map[string]string{"Content-Type": "text/plain"}, http.StatusBadRequest},
		{"other content type", body, map[string]string{"Content-Type": "text/csv"}, http.StatusForbidden},
		{"no content type", body, nil, http.StatusForbidden},
		// The checksum is bound in the query; SeaweedFS refuses the request if
		// the client also sends it as an unsigned header.
		{"checksum also as a header", body, map[string]string{"Content-Type": "text/plain", "x-amz-checksum-sha256": checksum}, http.StatusForbidden},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key := "case-" + string(rune('a'+i))
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, sign(t, key), bytes.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			msg, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, tc.status, msg)
			}
			got, err := bucket.ReadAll(ctx, key)
			if tc.status == http.StatusOK {
				if err != nil || !bytes.Equal(got, tc.body) {
					t.Errorf("stored object = %q, %v", got, err)
				}
			} else if gcerrors.Code(err) != gcerrors.NotFound {
				t.Errorf("refused upload left an object: %q, %v", got, err)
			}
		})
	}
}

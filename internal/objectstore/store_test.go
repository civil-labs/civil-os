package objectstore

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
)

// offlineStore has testPurpose registered on an S3 bucket nothing serves:
// every case here fails before the database or the store is reached.
func offlineStore(t *testing.T) *Store {
	t.Helper()
	r := &Registry{}
	if err := r.Register(testPurpose()); err != nil {
		t.Fatal(err)
	}
	s3s := offlineS3Signer(t)
	return &Store{
		registry: r,
		buckets:  map[string]*bucket{testPurpose().String(): {blob: s3s.bucket, signer: s3s}},
		now:      time.Now,
	}
}

func TestIssueUploadValidates(t *testing.T) {
	s := offlineStore(t)
	good := []DeclaredChecksum{{SHA256, strings.Repeat("ab", 32)}}
	ct := "application/vnd.apache.parquet"
	cases := []struct {
		name string
		p    Purpose
		req  UploadRequest
		code connect.Code
		want string
	}{
		{"zero size", testPurpose(), UploadRequest{Size: 0, ContentType: ct, Checksums: good}, connect.CodeInvalidArgument, "size 0"},
		{"over the purpose's limit", testPurpose(), UploadRequest{Size: 1<<20 + 1, ContentType: ct, Checksums: good}, connect.CodeInvalidArgument, "must be from 1 to 1048576"},
		{"content type not accepted", testPurpose(), UploadRequest{Size: 1, ContentType: "text/csv", Checksums: good}, connect.CodeInvalidArgument, `content type "text/csv"`},
		{"content type with parameters", testPurpose(), UploadRequest{Size: 1, ContentType: ct + "; x=y", Checksums: good}, connect.CodeInvalidArgument, "is not accepted"},
		{"bad checksum", testPurpose(), UploadRequest{Size: 1, ContentType: ct, Checksums: []DeclaredChecksum{{SHA256, "00"}}}, connect.CodeInvalidArgument, "64 hex digits"},
		{"no checksum", testPurpose(), UploadRequest{Size: 1, ContentType: ct}, connect.CodeInvalidArgument, "at least one"},
		{"unregistered purpose", Purpose{Module: "assessment", Name: "other"}, UploadRequest{Size: 1, ContentType: ct, Checksums: good}, connect.CodeInternal, "not registered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.IssueUpload(context.Background(), nil, tc.p, tc.req)
			if err == nil || CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("IssueUpload = %v (code %v), want %v containing %q", err, CodeOf(err), tc.code, tc.want)
			}
		})
	}
}

func TestIssueUploadUnsupportedChecksum(t *testing.T) {
	restore := registerTestAlgorithm("test-fake", 4)
	defer restore()
	_, err := offlineStore(t).IssueUpload(context.Background(), nil, testPurpose(), UploadRequest{
		Size: 1, ContentType: "application/vnd.apache.parquet",
		Checksums: []DeclaredChecksum{{"test-fake", "0a0b0c0d"}},
	})
	var unsupported *UnsupportedChecksumError
	if !errors.As(err, &unsupported) || len(unsupported.Accepted) != 1 || unsupported.Accepted[0] != SHA256 {
		t.Fatalf("IssueUpload = %v, want UnsupportedChecksum listing sha256", err)
	}
}

func TestReadWriteStayInTheRecordedPrefix(t *testing.T) {
	s := offlineStore(t)
	ctx := context.Background()
	id := uuid.New().String()
	for _, key := range []string{
		"assessment/roll-uploads/",
		"pending/assessment/roll-uploads/" + id,
		"assessment/exports/" + id,
		"assessment/roll-uploads/../exports/" + id,
		"assessment/roll-uploads//" + id,
		"instance-metadata.json",
		"",
	} {
		if _, err := s.Read(ctx, testPurpose(), key); err == nil || CodeOf(err) != connect.CodeInternal {
			t.Errorf("Read(%q) = %v, want Internal", key, err)
		}
		if err := s.Write(ctx, testPurpose(), key, "text/plain", strings.NewReader("x")); err == nil || CodeOf(err) != connect.CodeInternal {
			t.Errorf("Write(%q) = %v, want Internal", key, err)
		}
	}
}

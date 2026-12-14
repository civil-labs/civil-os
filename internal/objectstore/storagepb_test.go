package objectstore

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"

	storagev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
)

func TestUploadTargetProto(t *testing.T) {
	exp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	pb := UploadTargetProto(UploadTarget{
		UploadID:  testUploadID,
		CatalogID: 42,
		ExpiresAt: exp,
		Single: SignedRequest{URL: "https://store.invalid/k?sig=x", Method: "PUT",
			Headers: map[string]string{"Content-Type": "text/csv"}},
	})
	if pb.GetUploadId() != testUploadID.String() || !pb.GetExpiresAt().AsTime().Equal(exp) {
		t.Errorf("target = %v", pb)
	}
	single := pb.GetSingle()
	if single == nil || single.GetUrl() != "https://store.invalid/k?sig=x" || single.GetMethod() != "PUT" ||
		single.GetRequiredHeaders()["Content-Type"] != "text/csv" || len(single.GetRequiredHeaders()) != 1 {
		t.Errorf("single = %v", single)
	}
}

func TestDownloadTargetProto(t *testing.T) {
	sum := sha256.Sum256([]byte("synthetic"))
	pb := DownloadTargetProto(DownloadTarget{
		Request:   SignedRequest{URL: "https://store.invalid/k", Method: "GET", Headers: map[string]string{}},
		ExpiresAt: time.Unix(1, 0),
		Checksum:  Checksum{SHA256, sum[:]},
	})
	if pb.GetRequest().GetMethod() != "GET" || pb.GetChecksum().GetAlgorithm() != storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256 ||
		pb.GetChecksum().GetValue() != (Checksum{SHA256, sum[:]}).Hex() {
		t.Errorf("download = %v", pb)
	}
	// What the server sends passes the public API's own validation.
	if err := protovalidate.Validate(pb.GetChecksum()); err != nil {
		t.Errorf("checksum fails validation: %v", err)
	}
}

func TestUploadRequestFromProto(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	req := UploadRequestFromProto(&storagev1.UploadRequestFields{
		SizeBytes:   12,
		ContentType: "text/csv",
		Checksums: []*storagev1.Checksum{
			{Algorithm: storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256, Value: sha},
			{Algorithm: storagev1.ChecksumAlgorithm(99), Value: "00"},
			{Algorithm: storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_UNSPECIFIED, Value: "00"},
		},
	}, "0af7651916cd43dd8448eb211c80319c")
	if req.Size != 12 || req.ContentType != "text/csv" || req.TraceID != "0af7651916cd43dd8448eb211c80319c" || len(req.Checksums) != 3 {
		t.Fatalf("request = %+v", req)
	}
	if req.Checksums[0] != (DeclaredChecksum{SHA256, sha}) {
		t.Errorf("sha256 checksum = %+v", req.Checksums[0])
	}
	if req.Checksums[1].Algorithm.known() || req.Checksums[1].Algorithm == "" {
		t.Errorf("an unknown enum value became %q", req.Checksums[1].Algorithm)
	}
	if req.Checksums[2].Algorithm != "" {
		t.Errorf("UNSPECIFIED became %q", req.Checksums[2].Algorithm)
	}
}

func TestUploadRequestFieldsValidation(t *testing.T) {
	sha := &storagev1.Checksum{Algorithm: storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256, Value: strings.Repeat("ab", 32)}
	valid := func() *storagev1.UploadRequestFields {
		return &storagev1.UploadRequestFields{SizeBytes: 1, ContentType: "text/csv", Checksums: []*storagev1.Checksum{sha}}
	}
	if err := protovalidate.Validate(valid()); err != nil {
		t.Fatalf("valid request: %v", err)
	}
	for name, change := range map[string]func(*storagev1.UploadRequestFields){
		"zero size":          func(f *storagev1.UploadRequestFields) { f.SizeBytes = 0 },
		"over 5000 MiB":      func(f *storagev1.UploadRequestFields) { f.SizeBytes = 5000<<20 + 1 },
		"no content type":    func(f *storagev1.UploadRequestFields) { f.ContentType = "" },
		"no checksums":       func(f *storagev1.UploadRequestFields) { f.Checksums = nil },
		"five checksums":     func(f *storagev1.UploadRequestFields) { f.Checksums = []*storagev1.Checksum{sha, sha, sha, sha, sha} },
		"repeated algorithm": func(f *storagev1.UploadRequestFields) { f.Checksums = []*storagev1.Checksum{sha, sha} },
		"unspecified":        func(f *storagev1.UploadRequestFields) { f.Checksums = []*storagev1.Checksum{{Value: "00"}} },
		"undefined enum": func(f *storagev1.UploadRequestFields) {
			f.Checksums = []*storagev1.Checksum{{Algorithm: 99, Value: "00"}}
		},
		"upper-case hex": func(f *storagev1.UploadRequestFields) {
			f.Checksums = []*storagev1.Checksum{{Algorithm: 1, Value: "AB"}}
		},
		"odd-length hex": func(f *storagev1.UploadRequestFields) {
			f.Checksums = []*storagev1.Checksum{{Algorithm: 1, Value: "abc"}}
		},
	} {
		f := valid()
		change(f)
		if err := protovalidate.Validate(f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	f := valid()
	f.SizeBytes = 5000 << 20
	if err := protovalidate.Validate(f); err != nil {
		t.Errorf("5000 MiB refused: %v", err)
	}
}

func TestConnectErrorUnsupportedChecksum(t *testing.T) {
	err := ConnectError(&UnsupportedChecksumError{Accepted: []Algorithm{SHA256}})
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument {
		t.Fatalf("ConnectError = %v", err)
	}
	// Round trip through the wire form, as a client sees it.
	wire := connect.NewWireError(ce.Code(), errors.New(ce.Message()))
	for _, d := range ce.Details() {
		wire.AddDetail(d)
	}
	detail, ok := UnsupportedChecksumDetail(wire)
	if !ok || len(detail.GetAccepted()) != 1 || detail.GetAccepted()[0] != storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256 {
		t.Errorf("detail = %v, %v", detail, ok)
	}
}

func TestConnectErrorCodes(t *testing.T) {
	if ConnectError(nil) != nil {
		t.Error("nil error converted")
	}
	cases := map[error]connect.Code{
		newError(connect.CodeFailedPrecondition, "x"):    connect.CodeFailedPrecondition,
		newError(connect.CodeNotFound, "x"):              connect.CodeNotFound,
		errors.New("plain"):                              connect.CodeInternal,
		connect.NewError(connect.CodeUnavailable, nil):   connect.CodeUnavailable,
		wrapError(connect.CodeInvalidArgument, nil, "x"): connect.CodeInvalidArgument,
	}
	for in, want := range cases {
		var ce *connect.Error
		if !errors.As(ConnectError(in), &ce) || ce.Code() != want {
			t.Errorf("ConnectError(%v) code = %v, want %v", in, ce.Code(), want)
		}
		if _, ok := UnsupportedChecksumDetail(ConnectError(in)); ok {
			t.Errorf("ConnectError(%v) has an UnsupportedChecksum detail", in)
		}
	}
}

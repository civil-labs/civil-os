package objectstore

import (
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	storagev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
)

// Converters between the package's types and civil.public.storage.v1, so
// every feature's RPCs carry them the same way.

var (
	algorithmToProto = map[Algorithm]storagev1.ChecksumAlgorithm{
		SHA256: storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256,
	}
	algorithmFromProto = map[storagev1.ChecksumAlgorithm]Algorithm{
		storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_UNSPECIFIED: "",
		storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256:      SHA256,
	}
)

// AlgorithmFromProto returns the package's algorithm for an enum value: ""
// for UNSPECIFIED, and a name the package refuses as unknown for a value it
// has no algorithm for.
func AlgorithmFromProto(a storagev1.ChecksumAlgorithm) Algorithm {
	if alg, ok := algorithmFromProto[a]; ok {
		return alg
	}
	return Algorithm(fmt.Sprintf("checksum algorithm %d", a))
}

// AlgorithmProto returns the enum value for an algorithm, or UNSPECIFIED for
// one the public API doesn't name.
func AlgorithmProto(a Algorithm) storagev1.ChecksumAlgorithm {
	return algorithmToProto[a]
}

// ChecksumProto returns a checksum as the public API carries it.
func ChecksumProto(c Checksum) *storagev1.Checksum {
	return &storagev1.Checksum{Algorithm: AlgorithmProto(c.Algorithm), Value: c.Hex()}
}

// SignedRequestProto returns a signed request as the public API carries it.
func SignedRequestProto(r SignedRequest) *storagev1.SignedRequest {
	headers := make(map[string]string, len(r.Headers))
	for k, v := range r.Headers {
		headers[k] = v
	}
	return &storagev1.SignedRequest{Url: r.URL, Method: r.Method, RequiredHeaders: headers}
}

// UploadTargetProto returns an upload target with its single method.
func UploadTargetProto(t UploadTarget) *storagev1.UploadTarget {
	return &storagev1.UploadTarget{
		UploadId:  t.UploadID.String(),
		ExpiresAt: timestamppb.New(t.ExpiresAt),
		Method:    &storagev1.UploadTarget_Single{Single: SignedRequestProto(t.Single)},
	}
}

// DownloadTargetProto returns a download target.
func DownloadTargetProto(d DownloadTarget) *storagev1.DownloadTarget {
	return &storagev1.DownloadTarget{
		Request:   SignedRequestProto(d.Request),
		ExpiresAt: timestamppb.New(d.ExpiresAt),
		Checksum:  ChecksumProto(d.Checksum),
	}
}

// UploadRequestFromProto returns the upload request a client declared.
// IssueUpload checks it, so a request the public API's validation would
// refuse is refused here too.
func UploadRequestFromProto(f *storagev1.UploadRequestFields, traceID string) UploadRequest {
	req := UploadRequest{
		Size:        f.GetSizeBytes(),
		ContentType: f.GetContentType(),
		TraceID:     traceID,
	}
	for _, c := range f.GetChecksums() {
		req.Checksums = append(req.Checksums, DeclaredChecksum{
			Algorithm: AlgorithmFromProto(c.GetAlgorithm()),
			Hex:       c.GetValue(),
		})
	}
	return req
}

// ConnectError returns err as a *connect.Error with the package's code. An
// *UnsupportedChecksumError carries an UnsupportedChecksum detail listing
// the accepted algorithms. A nil err is nil, and an error that is already a
// *connect.Error is returned as it is.
func ConnectError(err error) error {
	if err == nil {
		return nil
	}
	if ce, ok := errors.AsType[*connect.Error](err); ok {
		return ce
	}
	cerr := connect.NewError(CodeOf(err), err)
	if cerr.Code() == connect.CodeUnknown {
		cerr = connect.NewError(connect.CodeInternal, err)
	}
	if u, ok := errors.AsType[*UnsupportedChecksumError](err); ok {
		detail := &storagev1.UnsupportedChecksum{}
		for _, a := range u.Accepted {
			detail.Accepted = append(detail.Accepted, AlgorithmProto(a))
		}
		if d, derr := connect.NewErrorDetail(detail); derr == nil {
			cerr.AddDetail(d)
		}
	}
	return cerr
}

// UnsupportedChecksumDetail returns the UnsupportedChecksum detail on a
// Connect error, for clients and tests.
func UnsupportedChecksumDetail(err error) (*storagev1.UnsupportedChecksum, bool) {
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return nil, false
	}
	for _, d := range ce.Details() {
		v, verr := d.Value()
		if verr != nil {
			continue
		}
		if u, ok := v.(*storagev1.UnsupportedChecksum); ok {
			return u, true
		}
	}
	return nil, false
}

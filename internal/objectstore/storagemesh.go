package objectstore

import (
	"maps"

	"google.golang.org/protobuf/types/known/timestamppb"

	publicstoragev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
	storagev1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/storage/v1"
)

// Converters for civil.mesh.storage.v1, the mesh copies of the public storage
// messages, for services that answer the gateway.

// ChecksumMesh returns a checksum as the mesh carries it.
func ChecksumMesh(c Checksum) *storagev1.Checksum {
	// The enums have the same values; the gateway maps them by number.
	return &storagev1.Checksum{Algorithm: storagev1.ChecksumAlgorithm(AlgorithmProto(c.Algorithm)), Value: c.Hex()}
}

// UploadRequestFromMesh returns the upload request a client declared.
// IssueUpload checks it.
func UploadRequestFromMesh(f *storagev1.UploadRequestFields, traceID string) UploadRequest {
	req := UploadRequest{Size: f.GetSizeBytes(), ContentType: f.GetContentType(), TraceID: traceID}
	for _, c := range f.GetChecksums() {
		req.Checksums = append(req.Checksums, DeclaredChecksum{
			Algorithm: AlgorithmFromProto(publicstoragev1.ChecksumAlgorithm(c.GetAlgorithm())), Hex: c.GetValue(),
		})
	}
	return req
}

// UploadTargetMesh returns an upload target as the mesh carries it.
func UploadTargetMesh(t UploadTarget) *storagev1.UploadTarget {
	return &storagev1.UploadTarget{
		UploadId: t.UploadID.String(), ExpiresAt: timestamppb.New(t.ExpiresAt),
		Method: &storagev1.UploadTarget_Single{Single: signedRequestMesh(t.Single)},
	}
}

func signedRequestMesh(r SignedRequest) *storagev1.SignedRequest {
	return &storagev1.SignedRequest{Url: r.URL, Method: r.Method, RequiredHeaders: maps.Clone(r.Headers)}
}

// DownloadTargetMesh returns a download target as the mesh carries it.
func DownloadTargetMesh(d DownloadTarget) *storagev1.DownloadTarget {
	return &storagev1.DownloadTarget{
		Request:   signedRequestMesh(d.Request),
		ExpiresAt: timestamppb.New(d.ExpiresAt),
		Checksum:  ChecksumMesh(d.Checksum),
	}
}

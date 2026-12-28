package objectstore

import (
	"maps"

	"google.golang.org/protobuf/types/known/timestamppb"

	storagev1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/storage/v1"
)

// Converters to civil.mesh.storage.v1, the mesh copies of the public storage
// messages, for services that answer the gateway.

// ChecksumMesh returns a checksum as the mesh carries it.
func ChecksumMesh(c Checksum) *storagev1.Checksum {
	// The enums have the same values; the gateway maps them by number.
	return &storagev1.Checksum{Algorithm: storagev1.ChecksumAlgorithm(AlgorithmProto(c.Algorithm)), Value: c.Hex()}
}

// DownloadTargetMesh returns a download target as the mesh carries it.
func DownloadTargetMesh(d DownloadTarget) *storagev1.DownloadTarget {
	return &storagev1.DownloadTarget{
		Request: &storagev1.SignedRequest{
			Url: d.Request.URL, Method: d.Request.Method, RequiredHeaders: maps.Clone(d.Request.Headers),
		},
		ExpiresAt: timestamppb.New(d.ExpiresAt),
		Checksum:  ChecksumMesh(d.Checksum),
	}
}

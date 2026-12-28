package objectstore

import (
	"maps"
	"testing"

	publicstoragev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
	storagev1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/storage/v1"
)

// The mesh enum is a copy of the public one: ChecksumMesh and the gateway
// convert between them by number.
func TestChecksumAlgorithmsMatch(t *testing.T) {
	if !maps.Equal(storagev1.ChecksumAlgorithm_name, publicstoragev1.ChecksumAlgorithm_name) {
		t.Errorf("mesh %v, public %v", storagev1.ChecksumAlgorithm_name, publicstoragev1.ChecksumAlgorithm_name)
	}
}

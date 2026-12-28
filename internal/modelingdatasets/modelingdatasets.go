// Package modelingdatasets is what job-runner, which makes modeling datasets,
// and the database reader, which serves them, share
// (docs/archive/modeling-datasets/spec.md).
package modelingdatasets

import (
	"strings"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

// Module is the module datasets belong to: its schema, worker pool, and the
// first part of its object keys and settings.
const Module = "real_property_assessment"

// Purpose is the object storage purpose of dataset files.
var Purpose = objectstore.Purpose{
	Module:       Module,
	Name:         "datasets",
	MaxSize:      objectstore.MaxUploadSize,
	ContentTypes: []string{"application/vnd.apache.parquet", "application/json"},
	Checksums:    []objectstore.Algorithm{objectstore.SHA256},
	CatalogTable: "real_property_assessment.modeling_dataset_files",
	CatalogID:    "modeling_dataset_file_id",
}

const fileNamePrefix = "MODELING_DATASET_FILE_NAME_"

// FileName returns a file's name as the manifest, the catalog and field names
// spell it, such as parcels. It's "" for UNSPECIFIED and unknown values.
func FileName(n modelingv1.ModelingDatasetFileName) string {
	s, ok := modelingv1.ModelingDatasetFileName_name[int32(n)]
	if !ok || n == modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(s, fileNamePrefix))
}

// FileNameValue returns the enum value for a file's name, or false when it has
// none.
func FileNameValue(name string) (modelingv1.ModelingDatasetFileName, bool) {
	n := modelingv1.ModelingDatasetFileName(modelingv1.ModelingDatasetFileName_value[fileNamePrefix+strings.ToUpper(name)])
	// The round trip refuses "unspecified" and names in another case.
	return n, name != "" && FileName(n) == name
}

// DownloadName is the name a file is saved under.
func DownloadName(n modelingv1.ModelingDatasetFileName) string {
	if n == modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_MANIFEST {
		return FileName(n) + ".json"
	}
	return FileName(n) + ".parquet"
}

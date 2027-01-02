package modelingruns

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

// Module is the module runs belong to: its schema, worker pool, and the first
// part of its object keys and settings.
const Module = "real_property_assessment"

// The files' media types.
const (
	contentTypeJSON    = "application/json"
	contentTypeParquet = "application/vnd.apache.parquet"
)

// Purpose is the object storage purpose of run files. MaxUpload has each
// file's own limit.
var Purpose = objectstore.Purpose{
	Module:       Module,
	Name:         "modeling-runs",
	MaxSize:      objectstore.MaxUploadSize,
	ContentTypes: []string{contentTypeParquet, contentTypeJSON},
	Checksums:    []objectstore.Algorithm{objectstore.SHA256},
	CatalogTable: "real_property_assessment.modeling_run_files",
	CatalogID:    "modeling_run_file_id",
}

const (
	fileNamePrefix   = "MODELING_RUN_FILE_NAME_"
	valueKindPrefix  = "MODELING_RUN_VALUE_KIND_"
	landMethodPrefix = "MODELING_LAND_METHOD_"
	ensemblePrefix   = "MODELING_ENSEMBLE_"
)

// enumText returns an enum value as the format and the database spell it: its
// name in lower case, without the prefix. It's "" for UNSPECIFIED and unknown
// values.
func enumText(e protoreflect.Enum, prefix string) string {
	v := e.Descriptor().Values().ByNumber(e.Number())
	if v == nil || e.Number() == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(string(v.Name()), prefix))
}

// enumValue returns the number of the value spelled s, or false when there's
// none.
func enumValue(e protoreflect.Enum, prefix, s string) (protoreflect.EnumNumber, bool) {
	v := e.Descriptor().Values().ByName(protoreflect.Name(prefix + strings.ToUpper(s)))
	// Zero is UNSPECIFIED. The lower-case check refuses names in another case.
	if v == nil || v.Number() == 0 || s != strings.ToLower(s) {
		return 0, false
	}
	return v.Number(), true
}

// FileName returns a file's name as the catalog and field names spell it, such
// as predictions. It's "" for UNSPECIFIED and unknown values.
func FileName(n modelingv1.ModelingRunFileName) string { return enumText(n, fileNamePrefix) }

// FileNameValue returns the enum value for a file's name, or false when it has
// none.
func FileNameValue(name string) (modelingv1.ModelingRunFileName, bool) {
	n, ok := enumValue(modelingv1.ModelingRunFileName(0), fileNamePrefix, name)
	return modelingv1.ModelingRunFileName(n), ok
}

// ValueKindText returns a value kind as the manifest and the database spell it,
// or "" for UNSPECIFIED and unknown values.
func ValueKindText(k modelingv1.ModelingRunValueKind) string { return enumText(k, valueKindPrefix) }

func isJSON(name string) bool { return name == fileManifest || name == fileSettings }

// Extension is the extension of a file, without its dot.
func Extension(name string) string {
	if isJSON(name) {
		return "json"
	}
	return "parquet"
}

// DownloadName is the name a file is saved under.
func DownloadName(name string) string { return name + "." + Extension(name) }

// ContentType is the media type a file is uploaded as.
func ContentType(name string) string {
	if isJSON(name) {
		return contentTypeJSON
	}
	return contentTypeParquet
}

// MaxUpload is the largest a file may be, in bytes.
func MaxUpload(name string) int64 {
	switch name {
	case fileManifest:
		return MaxManifestSize
	case fileSettings:
		return MaxSettingsSize
	}
	return Purpose.MaxSize
}

// ManifestFile is the name of the file that says what the run is.
const ManifestFile = fileManifest

// MissingFiles returns the files every run must have that aren't in names.
// Others may turn out to be missing once the manifest is read.
func MissingFiles(names []string) []string {
	var missing []string
	for _, name := range []string{fileManifest, fileSettings, filePredictions, fileSales} {
		if !slices.Contains(names, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

package modelingdatasets

import (
	"slices"
	"testing"

	"github.com/civil-labs/civil-os/internal/datasetexport"
	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

func TestPurposeRegisters(t *testing.T) {
	var r objectstore.Registry
	if err := r.Register(Purpose); err != nil {
		t.Fatal(err)
	}
	for _, f := range []datasetexport.Format{datasetexport.Parquet, datasetexport.GeoParquet, datasetexport.JSON} {
		if !slices.Contains(Purpose.ContentTypes, f.ContentType()) {
			t.Errorf("the purpose doesn't accept %s files' %s", f, f.ContentType())
		}
	}
}

// Every enum value but UNSPECIFIED names a file the exporter writes, and
// every file has a value.
func TestFileNames(t *testing.T) {
	written := datasetexport.FileNames()
	for _, name := range written {
		n, ok := FileNameValue(name)
		if !ok || FileName(n) != name {
			t.Errorf("file %s maps to %v (%v), and back to %q", name, n, ok, FileName(n))
		}
	}
	for v := range modelingv1.ModelingDatasetFileName_name {
		n := modelingv1.ModelingDatasetFileName(v)
		if n == modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_UNSPECIFIED {
			if FileName(n) != "" {
				t.Errorf("UNSPECIFIED is named %q", FileName(n))
			}
			continue
		}
		if !slices.Contains(written, FileName(n)) {
			t.Errorf("%v is named %q, which the exporter doesn't write", n, FileName(n))
		}
	}
	if FileName(9999) != "" {
		t.Errorf("an unknown value is named %q", FileName(9999))
	}
	for _, bad := range []string{"", "unspecified", "Parcels", "parcel"} {
		if n, ok := FileNameValue(bad); ok {
			t.Errorf("%q maps to %v; want none", bad, n)
		}
	}
}

func TestDownloadName(t *testing.T) {
	for n, want := range map[modelingv1.ModelingDatasetFileName]string{
		modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_MANIFEST:        "manifest.json",
		modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_PARCEL_GEOMETRY: "parcel_geometry.parquet",
	} {
		if got := DownloadName(n); got != want {
			t.Errorf("DownloadName(%v) = %q, want %q", n, got, want)
		}
	}
}

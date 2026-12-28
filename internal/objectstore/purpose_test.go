package objectstore

import (
	"strings"
	"testing"
	"time"

	"github.com/civil-labs/civil-os/internal/envconfig"
)

// testPurpose is a valid purpose; tests change one field at a time.
func testPurpose() Purpose {
	return Purpose{
		Module:       "assessment",
		Name:         "roll-uploads",
		MaxSize:      1 << 20,
		ContentTypes: []string{"application/vnd.apache.parquet"},
		Checksums:    []Algorithm{SHA256},
		CatalogTable: "assessment.roll_uploads",
		CatalogID:    "roll_upload_id",
	}
}

func TestPurposeValidation(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Purpose)
		want   string // "" means valid
	}{
		{"valid", func(*Purpose) {}, ""},
		{"lifetime shorter than default", func(p *Purpose) { p.URLLifetime = time.Second }, ""},
		{"maximum size", func(p *Purpose) { p.MaxSize = MaxUploadSize }, ""},
		{"module with an underscore", func(p *Purpose) { p.Module = "real_property_assessment" }, ""},
		{"upper-case module", func(p *Purpose) { p.Module = "Assessment" }, "module name"},
		{"module starting with a digit", func(p *Purpose) { p.Module = "1assessment" }, "module name"},
		{"module starting with an underscore", func(p *Purpose) { p.Module = "_assessment" }, "module name"},
		{"purpose with an underscore", func(p *Purpose) { p.Name = "roll_uploads" }, "purpose name"},
		{"empty purpose", func(p *Purpose) { p.Name = "" }, "purpose name"},
		{"reserved module pending", func(p *Purpose) { p.Module = "pending" }, `module name "pending" is reserved`},
		{"reserved module tmp", func(p *Purpose) { p.Module = "tmp" }, "reserved"},
		{"reserved module system", func(p *Purpose) { p.Module = "system" }, "reserved"},
		{"reserved purpose", func(p *Purpose) { p.Name = "pending" }, `purpose name "pending" is reserved`},
		{"size over 5000 MiB", func(p *Purpose) { p.MaxSize = MaxUploadSize + 1 }, "maximum size"},
		{"zero size", func(p *Purpose) { p.MaxSize = 0 }, "maximum size"},
		{"no content types", func(p *Purpose) { p.ContentTypes = nil }, "no content types"},
		{"content type with parameters", func(p *Purpose) { p.ContentTypes = []string{"text/csv; charset=utf-8"} }, "content type"},
		{"upper-case content type", func(p *Purpose) { p.ContentTypes = []string{"Text/CSV"} }, "lower-case"},
		{"no checksum algorithm", func(p *Purpose) { p.Checksums = nil }, "no checksum algorithm"},
		{"unknown checksum algorithm", func(p *Purpose) { p.Checksums = []Algorithm{"md5"} }, "unknown checksum algorithm"},
		{"repeated checksum algorithm", func(p *Purpose) { p.Checksums = []Algorithm{SHA256, SHA256} }, "listed twice"},
		{"catalog table without schema", func(p *Purpose) { p.CatalogTable = "roll_uploads" }, "schema.table"},
		{"catalog table with quotes", func(p *Purpose) { p.CatalogTable = `assessment."roll uploads"` }, "schema.table"},
		{"catalog table with three parts", func(p *Purpose) { p.CatalogTable = "a.b.c" }, "schema.table"},
		{"bad catalog ID column", func(p *Purpose) { p.CatalogID = "Roll-ID" }, "catalog ID column"},
		{"lifetime over 15 minutes", func(p *Purpose) { p.URLLifetime = time.Hour }, "URL lifetime"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := testPurpose()
			tc.change(&p)
			var r Registry
			err := r.Register(p)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("Register: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("Register error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestRegistry(t *testing.T) {
	var r Registry
	p := testPurpose()
	if err := r.Register(p); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(p); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Errorf("duplicate pair: %v", err)
	}

	collide := testPurpose()
	collide.Module, collide.Name = "assessment-roll", "uploads"
	if err := r.Register(collide); err == nil || !strings.Contains(err.Error(), "same bucket URL setting") {
		t.Errorf("colliding setting: %v", err)
	}

	dashed, underscored := testPurpose(), testPurpose()
	dashed.Module, underscored.Module = "land-use", "land_use"
	var both Registry
	if err := both.Register(dashed); err != nil {
		t.Fatal(err)
	}
	if err := both.Register(underscored); err == nil || !strings.Contains(err.Error(), "same bucket URL setting") {
		t.Errorf("land-use and land_use: %v", err)
	}

	other := testPurpose()
	other.Name = "exports"
	if err := r.Register(other); err != nil {
		t.Fatal(err)
	}

	// The registry keeps its own copies.
	p.ContentTypes[0] = "text/plain"
	got := r.Purposes()
	if len(got) != 2 || got[0].Name != "roll-uploads" || got[1].Name != "exports" {
		t.Fatalf("Purposes() = %v", got)
	}
	if got[0].ContentTypes[0] != "application/vnd.apache.parquet" {
		t.Errorf("registered purpose changed with the caller's slice: %v", got[0].ContentTypes)
	}
	if _, ok := r.lookup("assessment", "exports"); !ok {
		t.Error("lookup assessment/exports failed")
	}
	if _, ok := r.lookup("assessment", "missing"); ok {
		t.Error("lookup of an unregistered purpose succeeded")
	}
}

func TestSettingName(t *testing.T) {
	p := testPurpose()
	if got, want := SettingName("JOB_RUNNER", p), "CIVIL_OS_JOB_RUNNER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL"; got != want {
		t.Errorf("SettingName = %q, want %q", got, want)
	}
	p.Module, p.Name = "real_property_assessment", "datasets"
	if got, want := SettingName(envconfig.Reader, p), "CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL"; got != want {
		t.Errorf("SettingName = %q, want %q", got, want)
	}
	p = testPurpose()
	if got, want := SettingName(envconfig.Writer, p), "CIVIL_OS_WRITER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL"; got != want {
		t.Errorf("SettingName = %q, want %q", got, want)
	}
}

func TestBucketURLsNamesEveryMissingSetting(t *testing.T) {
	a, b, c := testPurpose(), testPurpose(), testPurpose()
	b.Name, c.Name = "exports", "certificates"
	env := envconfig.FromMap(map[string]string{
		"CIVIL_OS_WRITER_ASSESSMENT_EXPORTS_BUCKET_URL": "s3://civil-os-test",
	})
	_, err := bucketURLs(env, envconfig.Writer, []Purpose{a, b, c})
	if err == nil {
		t.Fatal("no error for missing settings")
	}
	for _, want := range []string{"CIVIL_OS_WRITER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL", "CIVIL_OS_WRITER_ASSESSMENT_CERTIFICATES_BUCKET_URL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q doesn't name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "EXPORTS") {
		t.Errorf("error %q names a setting that is set", err)
	}

	urls, err := bucketURLs(env, envconfig.Writer, []Purpose{b})
	if err != nil || urls["assessment/exports"] != "s3://civil-os-test" {
		t.Errorf("bucketURLs = %v, %v", urls, err)
	}
}

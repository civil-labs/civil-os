package main

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	storagev1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/storage/v1"
	"github.com/civil-labs/civil-os/internal/modelingruns"
)

func TestCheckRunUploadFiles(t *testing.T) {
	const parquet, json = "application/vnd.apache.parquet", "application/json"
	file := func(name string, size int64, contentType string) *modelingv1.ModelingRunUploadFile {
		n, ok := modelingruns.FileNameValue(name)
		if !ok {
			t.Fatalf("no file %s", name)
		}
		return &modelingv1.ModelingRunUploadFile{Name: n, File: &storagev1.UploadRequestFields{SizeBytes: size, ContentType: contentType}}
	}
	type files = []*modelingv1.ModelingRunUploadFile
	for name, tc := range map[string]struct {
		files files
		want  string // "" is accepted
	}{
		"at the limits": {files{file("manifest", 1<<20, json), file("settings", 10<<20, json), file("sales", 5000<<20, parquet)}, ""},
		"none":          {nil, "at least one"},
		"unspecified":   {files{{}}, "UNSPECIFIED"},
		"unknown":       {files{{Name: 99}}, "99"},
		"twice":         {files{file("sales", 1, parquet), file("sales", 1, parquet)}, "sales is given twice"},
		"big manifest":  {files{file("manifest", 1<<20+1, json)}, "manifest: size 1048577"},
		"big settings":  {files{file("sales", 1, parquet), file("settings", 10<<20+1, json)}, "settings: size"},
		"big sales":     {files{file("sales", 5000<<20+1, parquet)}, "sales: size"},
		"JSON sales":    {files{file("sales", 1, json)}, "sales: content type"},
		"Parquet JSON":  {files{file("settings", 1, parquet)}, "settings: content type"},
	} {
		err := checkRunUploadFiles(tc.files)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v; want InvalidArgument with %q", name, err, tc.want)
		}
	}
}

// Text from the files can be anything, and protobuf takes only UTF-8.
func TestRunProblemsText(t *testing.T) {
	err := runProblems([]modelingruns.Problem{
		{Field: "sales.a\xff", Message: "isn't a column this file should have"},
		{Field: "sales.sale_id", Message: "isn't in the dataset", Rows: 2, Examples: []string{"\xfe", "b"}},
	})
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument || len(ce.Details()) != 1 ||
		!strings.Contains(ce.Message(), "sales.a\uFFFD isn't a column") {
		t.Fatalf("err = %v with %d details", err, len(ce.Details()))
	}
}

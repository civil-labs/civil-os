package datasetexport

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
)

// TestFileDefinitions: names are unique, and every column has its SQL.
func TestFileDefinitions(t *testing.T) {
	names := FileNames()
	if names[len(names)-1] != ManifestName {
		t.Errorf("the last file is %q; want the manifest", names[len(names)-1])
	}
	for i, n := range names {
		if slices.Contains(names[:i], n) {
			t.Errorf("file %s is defined twice", n)
		}
	}
	for _, f := range files {
		if f.from == "" || f.orderBy == "" || len(f.columns) == 0 {
			t.Errorf("file %s is incomplete", f.name)
		}
		seen := map[string]bool{}
		for _, c := range f.columns {
			if c.expr == "" || seen[c.name] {
				t.Errorf("column %s.%s has no SQL or is defined twice", f.name, c.name)
			}
			seen[c.name] = true
		}
		if (f.format == GeoParquet) != seen[geometryColumn] {
			t.Errorf("file %s: format %s, geometry column %v", f.name, f.format, seen[geometryColumn])
		}
	}
}

func TestPropertyType(t *testing.T) {
	for _, c := range []struct {
		types    []string
		want     columnType
		jsonText bool
	}{
		{[]string{"number"}, typeDouble, false},
		{[]string{"boolean"}, typeBoolean, false},
		{[]string{"string"}, typeString, false},
		{[]string{"number", "null"}, typeDouble, false},
		{[]string{"null"}, typeString, false},
		{[]string{"number", "string"}, typeString, true},
		{[]string{"object"}, typeString, true},
		{[]string{"array", "null"}, typeString, true},
	} {
		got, jsonText := propertyType(c.types)
		if got != c.want || jsonText != c.jsonText {
			t.Errorf("%v: got %v, JSON text %v; want %v, %v", c.types, got, jsonText, c.want, c.jsonText)
		}
	}
}

func TestPropertyCollision(t *testing.T) {
	f := fileDef{name: "parcels", columns: []column{{name: "parcel_id"}, {name: "properties.view"}}}
	if _, err := f.withProperties([]propertyKey{{"parcel_id", []string{"string"}}}); err != nil {
		t.Errorf("a key named like an ordinary column: %v", err)
	}
	_, err := f.withProperties([]propertyKey{{"view", []string{"string"}}})
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a key whose column is taken: got %v; want FailedPrecondition", err)
	}
	if len(f.columns) != 2 {
		t.Errorf("withProperties changed the definition it was called on")
	}
}

func TestManifest(t *testing.T) {
	f, err := fileDef{name: "parcels", format: Parquet, columns: []column{
		col("parcel_id", typeString, "x"), nullable("amount", typeMoney, "x"),
	}}.withProperties([]propertyKey{{"view", []string{"boolean"}}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.FixedZone("", 3600))
	rows := int64(7)
	req := Request{DatasetID: uuid.New(), LegalAsOf: at, SalesSince: at}
	data, err := encodeManifest(req, at, time.Time{},
		[]File{{Name: f.name, Format: f.format, RowCount: &rows, SizeBytes: 9, SHA256: []byte{0xab}, columns: f.columns}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	const utc = "2026-01-02T02:04:05.000006Z"
	want := map[string]any{
		"schema_version": "1.0", "dataset_id": req.DatasetID.String(),
		"legal_as_of": utc, "read_at": utc, "sales_since": utc,
		"transfer_code_ids": []any{}, "valuation": nil,
		"files": []any{map[string]any{
			"name": "parcels", "format": "parquet", "row_count": 7.0, "size_bytes": 9.0, "sha256": "ab",
			"columns": []any{
				map[string]any{"name": "parcel_id", "type": "string", "nullable": false},
				map[string]any{"name": "amount", "type": "decimal(19,4)", "nullable": true},
				map[string]any{"name": "properties.view", "type": "boolean", "nullable": true},
			},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}

	id := uuid.New()
	req.ValuationID = &id
	data, err = encodeManifest(req, at, at, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"id": id.String(), "valuation_date": utc}; !reflect.DeepEqual(got["valuation"], want) {
		t.Errorf("valuation: got %v; want %v", got["valuation"], want)
	}
}

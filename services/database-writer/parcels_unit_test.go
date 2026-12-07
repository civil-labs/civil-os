package main

import (
	"math"
	"regexp"
	"strings"
	"testing"

	"connectrpc.com/connect"

	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	"github.com/civil-labs/civil-os/internal/parcelrow"
)

func ptr[T any](v T) *T { return &v }

func TestTraceIDFromTraceparent(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	random := regexp.MustCompile(`^[0-9a-f]{32}$`)

	valid := map[string]string{
		"00-" + id + "-00f067aa0ba902b7-01":                  id,
		"  00-" + id + "-00f067aa0ba902b7-00  ":              id,
		"00-" + strings.ToUpper(id) + "-00f067aa0ba902b7-01": id,
		"01-" + id + "-00f067aa0ba902b7-01":                  id, // future version, same layout
	}
	for header, want := range valid {
		if got := traceIDFromTraceparent(header); got != want {
			t.Errorf("traceIDFromTraceparent(%q) = %q, want %q", header, got, want)
		}
	}

	invalid := []string{
		"",
		"garbage",
		"ff-" + id + "-00f067aa0ba902b7-01", // forbidden version
		"00-" + strings.Repeat("0", 32) + "-00f067aa0ba902b7-01", // all-zero trace ID
		"00-" + id[:31] + "-00f067aa0ba902b7-01",                 // short
		"00-" + id[:31] + "g-00f067aa0ba902b7-01",                // not hex
		"00-" + id + "-00f067aa0ba902b7",                         // missing flags
	}
	seen := map[string]bool{}
	for _, header := range invalid {
		got := traceIDFromTraceparent(header)
		if !random.MatchString(got) || got == id {
			t.Errorf("traceIDFromTraceparent(%q) = %q, want a fresh random ID", header, got)
		}
		if seen[got] {
			t.Errorf("random trace ID repeated: %s", got)
		}
		seen[got] = true
	}
}

func TestCheckMaskPaths(t *testing.T) {
	for _, c := range []struct {
		paths []string
		ok    bool
	}{
		{nil, false},
		{[]string{}, false},
		{[]string{"frontage_ft"}, true},
		{parcelPaths, true},
		{[]string{"frontage_ft", "frontage"}, false},
		{[]string{"web_geometry"}, false},
	} {
		err := checkMaskPaths(c.paths, parcelPaths, "ParcelFields")
		if (err == nil) != c.ok || (err != nil && connect.CodeOf(err) != connect.CodeInvalidArgument) {
			t.Errorf("checkMaskPaths(%v) = %v, want ok %v", c.paths, err, c.ok)
		}
	}
}

func TestCheckGeometryMask(t *testing.T) {
	web, legal, srid := ptr("{}"), ptr("POLYGON((0 0,1 0,1 1,0 0))"), ptr(int32(3857))
	for _, c := range []struct {
		name  string
		paths []string
		g     *parcelsv1.ParcelGeometryFields
		want  string // "" when valid
	}{
		{"web set", []string{"web_geometry"}, &parcelsv1.ParcelGeometryFields{WebGeometry: web}, ""},
		{"web cleared", []string{"web_geometry"}, &parcelsv1.ParcelGeometryFields{}, "can't be cleared"},
		{"legal set", []string{"legal_geometry", "local_srid"}, &parcelsv1.ParcelGeometryFields{LegalGeometry: legal, LocalSrid: srid}, ""},
		{"legal cleared", []string{"local_srid", "legal_geometry"}, &parcelsv1.ParcelGeometryFields{}, ""},
		{"legal named alone", []string{"legal_geometry"}, &parcelsv1.ParcelGeometryFields{LegalGeometry: legal, LocalSrid: srid}, "must name"},
		{"srid named alone", []string{"local_srid"}, &parcelsv1.ParcelGeometryFields{LocalSrid: srid}, "together"},
		{"legal without srid", []string{"legal_geometry", "local_srid"}, &parcelsv1.ParcelGeometryFields{LegalGeometry: legal}, "set together"},
		{"srid without legal", []string{"legal_geometry", "local_srid"}, &parcelsv1.ParcelGeometryFields{LocalSrid: srid}, "set together"},
		{"unmasked values are ignored", []string{"web_geometry"}, &parcelsv1.ParcelGeometryFields{WebGeometry: web, LegalGeometry: legal}, ""},
		{"a create's paths need web", geometryPaths, &parcelsv1.ParcelGeometryFields{LegalGeometry: legal, LocalSrid: srid}, "web_geometry"},
	} {
		err := checkGeometryMask(c.paths, c.g)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want InvalidArgument mentioning %q", c.name, err, c.want)
		}
	}
}

func TestCheckShape(t *testing.T) {
	valid := shapeFacts{geomType: "ST_Polygon", dims: 2, srid: 4326, valid: true, sridKnown: true,
		xmin: ptr(-140.0), ymin: ptr(-40.0), xmax: ptr(-139.9), ymax: ptr(-39.9)}
	with := func(f func(*shapeFacts)) shapeFacts { s := valid; f(&s); return s }
	for _, c := range []struct {
		name     string
		s        shapeFacts
		web      bool
		wantSRID int
		want     string
	}{
		{"valid web", valid, true, 4326, ""},
		{"multipolygon", with(func(s *shapeFacts) { s.geomType = "ST_MultiPolygon" }), true, 4326, ""},
		{"line", with(func(s *shapeFacts) { s.geomType = "ST_LineString" }), true, 4326, "not LineString"},
		{"empty", with(func(s *shapeFacts) { s.empty = true }), true, 4326, "is empty"},
		{"3D", with(func(s *shapeFacts) { s.dims = 3 }), true, 4326, "not 3"},
		{"web in another SRID", with(func(s *shapeFacts) { s.srid = 3857 }), true, 4326, "not SRID 3857"},
		{"invalid", with(func(s *shapeFacts) { s.valid = false; s.reason = "Self-intersection[0.5 0.5]" }), true, 4326, "Self-intersection[0.5 0.5]"},
		{"past 180", with(func(s *shapeFacts) { s.xmax = ptr(180.5) }), true, 4326, "bounds"},
		{"past -90", with(func(s *shapeFacts) { s.ymin = ptr(-91.0) }), true, 4326, "bounds"},
		{"legal in local_srid", with(func(s *shapeFacts) { s.srid = 3857; s.xmax = ptr(1e6) }), false, 3857, ""},
		{"legal in another SRID", valid, false, 3857, "not local_srid 3857"},
		{"unknown SRID", shapeFacts{}, false, 999999, "999999"},
	} {
		err := checkShape("shape", c.s, c.web, c.wantSRID)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want InvalidArgument mentioning %q", c.name, err, c.want)
		}
	}
}

func TestConvertNonNegative(t *testing.T) {
	if got, err := convertNonNegative("a", ptr(1076.39), parcelrow.SquareFeetPerSquareMeter); err != nil || math.Abs(*got-100) > 1e-9 {
		t.Errorf("1076.39 sq ft = %v m² (%v), want 100", got, err)
	}
	if got, err := convertNonNegative("a", nil, parcelrow.FeetPerMeter); got != nil || err != nil {
		t.Errorf("nil = %v, %v", got, err)
	}
	// The reader multiplies by the same constant, so a value reads back as sent.
	if got, _ := convertNonNegative("a", ptr(32.8084), parcelrow.FeetPerMeter); math.Abs(*got*parcelrow.FeetPerMeter-32.8084) > 1e-12 {
		t.Errorf("round trip = %v", *got*parcelrow.FeetPerMeter)
	}
	for _, v := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := convertNonNegative("a", &v, 1); err == nil {
			t.Errorf("%v accepted", v)
		}
	}
}

func TestIsJSONObject(t *testing.T) {
	for s, want := range map[string]bool{`{}`: true, `{"a": [1]}`: true, `[]`: false, `null`: false, `1`: false, `"x"`: false, `{`: false, ``: false} {
		if got := isJSONObject(s); got != want {
			t.Errorf("isJSONObject(%q) = %v, want %v", s, got, want)
		}
	}
}

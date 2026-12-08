//go:build integration

package main

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for creating and correcting parcels (docs/archive/parcel-writes/spec.md,
// acceptance criteria 1, 2, 8, and the Correct parts of 7 and 9).

const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

// Shapes, in WGS 84, near the fixture parcels.
const (
	// A 0.0004-degree square, about 34 m by 44 m.
	squareGeoJSON = `{"type":"Polygon","coordinates":[[[-139.99,-39.99],[-139.9896,-39.99],[-139.9896,-39.9896],[-139.99,-39.9896],[-139.99,-39.99]]]}`
	// The east half of parcel 9's square.
	eastHalfGeoJSON = `{"type":"Polygon","coordinates":[[[-139.9998,-39.9992],[-139.9996,-39.9992],[-139.9996,-39.9988],[-139.9998,-39.9988],[-139.9998,-39.9992]]]}`
	// A square in EPSG:3857 metres.
	mercatorWKT = `POLYGON((0 0,30 0,30 40,0 40,0 0))`
)

type parcelWriter struct {
	t         *testing.T
	c         parcelsv1connect.ParcelsWriteServiceClient
	addresses addressesv1connect.AddressesWriteServiceClient
	pool      *pgxpool.Pool
}

func startParcelWriter(t *testing.T) parcelWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return parcelWriter{
		t:         t,
		c:         parcelsv1connect.NewParcelsWriteServiceClient(http.DefaultClient, srv.URL),
		addresses: addressesv1connect.NewAddressesWriteServiceClient(http.DefaultClient, srv.URL),
		pool:      pool,
	}
}

func landUseID(n int) string { return tu.FixtureID(tu.LandUsePrefix, n) }

// fixtureFields are the attributes every create needs: fixture address n, land
// use 1.
func fixtureFields(address int) *parcelsv1.ParcelFields {
	return &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(address)), LandUseId: ptr(landUseID(1))}
}

func (w parcelWriter) create(req *parcelsv1.CreateParcelRequest) (*parcelsv1.CreateParcelResponse, error) {
	res, err := w.c.CreateParcel(context.Background(), withTrace(req))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (w parcelWriter) correct(id string, at time.Time, f *parcelsv1.ParcelFields, etag *string, paths ...string) (*parcelsv1.ParcelDetails, error) {
	res, err := w.c.CorrectParcel(context.Background(), withTrace(&parcelsv1.CorrectParcelRequest{
		ParcelId: id, Fields: f, UpdateMask: mask(paths...), LegalAsOf: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcel(), nil
}

func (w parcelWriter) correctGeometry(id string, at time.Time, g *parcelsv1.ParcelGeometryFields, etag *string, paths ...string) (*parcelsv1.ParcelGeometry, error) {
	res, err := w.c.CorrectParcelGeometry(context.Background(), withTrace(&parcelsv1.CorrectParcelGeometryRequest{
		ParcelId: id, Fields: g, UpdateMask: mask(paths...), LegalAsOf: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetGeometry(), nil
}

// newAddress creates an address from from, retired at to unless nil.
func (w parcelWriter) newAddress(from time.Time, to *time.Time) string {
	w.t.Helper()
	ctx := context.Background()
	res, err := w.addresses.CreateAddress(ctx, withTrace(&addressesv1.CreateAddressRequest{
		Fields:        &addressesv1.AddressFields{AddressLine_1: ptr("9 Test Lane"), Locality: ptr("Testville"), PostalCode: ptr("ZZ000")},
		EffectiveFrom: timestamppb.New(from),
	}))
	if err != nil {
		w.t.Fatal(err)
	}
	id := res.Msg.GetAddress().GetAddressId()
	if to != nil {
		if _, err := w.addresses.RetireAddress(ctx, withTrace(&addressesv1.RetireAddressRequest{
			AddressId: id, EffectiveTo: timestamppb.New(*to),
		})); err != nil {
			w.t.Fatal(err)
		}
	}
	return id
}

// timelineRows describes every row of one of a parcel's timelines, in
// legal-time order, and its history count, so a test can check what a write
// changed. columns are the row's columns to show.
func (w parcelWriter) timelineRows(table, columns, publicID string) string {
	w.t.Helper()
	var rows string
	var history int
	err := w.pool.QueryRow(context.Background(), fmt.Sprintf(`
		SELECT coalesce((SELECT string_agg(format('[%%s, %%s) %%s', lower(r.legal_valid_range), upper(r.legal_valid_range), concat_ws(' ', %[2]s)),
		                                   E'\n' ORDER BY lower(r.legal_valid_range) NULLS FIRST)
		                 FROM %[1]s r WHERE r.parcel_id = p.parcel_id), ''),
		       (SELECT count(*) FROM %[1]s_history h WHERE h.parcel_id = p.parcel_id)
		FROM core.parcels p WHERE p.public_id = $1`, table, columns), publicID).Scan(&rows, &history)
	if err != nil {
		w.t.Fatal(err)
	}
	return fmt.Sprintf("%s\nhistory %d", rows, history)
}

const (
	parcelAttrCols = `r.address_id, r.land_use_id, round(r.land_area_sq_m::numeric, 3), round(r.frontage_m::numeric, 3), round(r.depth_m::numeric, 3), r.properties, r.trace_id`
	parcelGeomCols = `r.feature_id, extensions.ST_AsText(r.geom_web), r.local_srid, extensions.ST_AsText(r.geom_legal), r.trace_id`
)

func (w parcelWriter) attrRows(id string) string {
	return w.timelineRows("core.parcel_attributes", parcelAttrCols, id)
}

func (w parcelWriter) geomRows(id string) string {
	return w.timelineRows("geo.parcel_geometry", parcelGeomCols, id)
}

// state is everything a rejected write must leave alone: the parcel's two
// timelines and the number of parcels.
func (w parcelWriter) state(id string) string {
	w.t.Helper()
	var parcels int
	if err := w.pool.QueryRow(context.Background(), `SELECT count(*) FROM core.parcels`).Scan(&parcels); err != nil {
		w.t.Fatal(err)
	}
	return fmt.Sprintf("%s\n%s\nparcels %d", w.attrRows(id), w.geomRows(id), parcels)
}

// attrAt is one stored attribute row's values, in metres.
type attrAt struct {
	area, frontage, depth *float64
	properties            *string
	addressID             string
	traceID               string
}

func (w parcelWriter) attrAt(id string, at time.Time) attrAt {
	w.t.Helper()
	var a attrAt
	err := w.pool.QueryRow(context.Background(), `
		SELECT pa.land_area_sq_m, pa.frontage_m, pa.depth_m, pa.properties::text, ad.public_id::text, pa.trace_id
		FROM core.parcel_attributes pa
		JOIN core.parcels p ON p.parcel_id = pa.parcel_id
		JOIN core.addresses ad ON ad.address_id = pa.address_id
		WHERE p.public_id = $1 AND pa.legal_valid_range @> $2::timestamptz`, id, at).Scan(
		&a.area, &a.frontage, &a.depth, &a.properties, &a.addressID, &a.traceID)
	if err != nil {
		w.t.Fatal(err)
	}
	return a
}

// geometryArea is the spheroidal area, in square metres, of parcel id's
// geometry at at.
func (w parcelWriter) geometryArea(id string, at time.Time) float64 {
	w.t.Helper()
	var area float64
	err := w.pool.QueryRow(context.Background(), `
		SELECT extensions.ST_Area(pg.geom_web::extensions.geography)
		FROM geo.parcel_geometry pg JOIN core.parcels p ON p.parcel_id = pg.parcel_id
		WHERE p.public_id = $1 AND pg.legal_valid_range @> $2::timestamptz`, id, at).Scan(&area)
	if err != nil {
		w.t.Fatal(err)
	}
	return area
}

// parcelEtag is the etag a read at at gives the row of a parcel's timeline
// tl containing at.
func (w parcelWriter) parcelEtag(tl timeline, id string, at time.Time) string {
	w.t.Helper()
	var from *time.Time
	var version time.Time
	err := w.pool.QueryRow(context.Background(), `
		SELECT lower(r.legal_valid_range), r.system_updated_at
		FROM `+tl.table+` r JOIN core.parcels p ON p.parcel_id = r.parcel_id
		WHERE p.public_id = $1 AND r.legal_valid_range @> $2::timestamptz`, id, at).Scan(&from, &version)
	if err != nil {
		w.t.Fatal(err)
	}
	return etag.Encode(tl.kind, from, version)
}

func near(got *float64, want float64) bool { return got != nil && math.Abs(*got-want) < 1e-6 }

// checkEtagNames checks that token is an etag of kind naming the row
// starting at from.
func checkEtagNames(t *testing.T, label string, kind etag.Kind, token string, from time.Time) {
	t.Helper()
	got, _, err := etag.Decode(kind, token)
	if err != nil {
		t.Fatalf("%s: etag %q: %v", label, token, err)
	}
	if got == nil || !got.Equal(from) {
		t.Errorf("%s: etag names the row starting %v, want %v", label, got, from)
	}
}

func TestCreateParcel(t *testing.T) {
	w := startParcelWriter(t)

	res, err := w.create(&parcelsv1.CreateParcelRequest{
		Fields:        &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(1)), LandUseId: ptr(landUseID(2)), FrontageFt: ptr(32.8084), Properties: ptr(`{"note": "new"}`)},
		EffectiveFrom: timestamppb.New(y2020),
		LegacyId:      ptr("TEST-NEW-1"),
		Geometry:      &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON), LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, g := res.GetParcel(), res.GetGeometry()
	id := p.GetParcelId()
	if !timeEq(p.GetLegalValidFrom(), &y2020) || p.GetLegalValidTo() != nil {
		t.Errorf("parcel bounds [%v, %v), want [2020, ∞)", p.GetLegalValidFrom(), p.GetLegalValidTo())
	}
	checkEtagNames(t, "parcel", etag.KindParcelAttributes, p.GetEtag(), y2020)
	if g == nil || g.GetParcelId() != id || g.GetFeatureId() == 0 || p.GetFeatureId() != g.GetFeatureId() {
		t.Fatalf("geometry %v for parcel %v", g, p)
	}
	if !timeEq(g.GetLegalValidFrom(), &y2020) || g.GetLegalValidTo() != nil || g.GetLocalSrid() != 3857 || g.GetLegalGeometry() == "" {
		t.Errorf("geometry = %v", g)
	}
	checkEtagNames(t, "geometry", etag.KindParcelGeometry, g.GetEtag(), y2020)
	if p.GetAddressId() != tu.AddressID(1) || p.GetLandUseId() != landUseID(2) || math.Abs(p.GetFrontageFt()-32.8084) > 1e-6 {
		t.Errorf("parcel = %v", p)
	}

	// Without land_area_sq_ft, the area is the geometry's spheroidal area.
	a := w.attrAt(id, y2021)
	if want := w.geometryArea(id, y2021); !near(a.area, want) || want < 1000 {
		t.Errorf("land area %v m², want the geometry's %v", a.area, want)
	}
	if !near(a.frontage, 10) || a.traceID != wantTraceID {
		t.Errorf("stored row = %+v", a)
	}
	var legacy, trace string
	var multi string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT p.legacy_id, p.trace_id, extensions.ST_GeometryType(pg.geom_web)
		FROM core.parcels p JOIN geo.parcel_geometry pg ON pg.parcel_id = p.parcel_id
		WHERE p.public_id = $1`, id).Scan(&legacy, &trace, &multi); err != nil {
		t.Fatal(err)
	}
	if legacy != "TEST-NEW-1" || trace != wantTraceID || multi != "ST_MultiPolygon" {
		t.Errorf("identity row legacy_id %q, trace_id %q; shape stored as %s", legacy, trace, multi)
	}
	if got := w.state(id); strings.Count(got, "\n[") != 1 || !strings.Contains(got, "history 0\n") {
		t.Errorf("rows after create:\n%s", got)
	}

	// Without geometry there's no geometry row, and the area is null.
	bare, err := w.create(&parcelsv1.CreateParcelRequest{Fields: fixtureFields(2), EffectiveFrom: timestamppb.New(y2021)})
	if err != nil {
		t.Fatal(err)
	}
	if bare.Geometry != nil || bare.GetParcel().FeatureId != nil {
		t.Errorf("parcel without geometry returned %v", bare)
	}
	bareID := bare.GetParcel().GetParcelId()
	if a := w.attrAt(bareID, y2021); a.area != nil {
		t.Errorf("land area %v, want null", *a.area)
	}
	if got := w.geomRows(bareID); got != "\nhistory 0" {
		t.Errorf("geometry rows:\n%s", got)
	}

	// A supplied area is stored as sent, converted to square metres.
	sent, err := w.create(&parcelsv1.CreateParcelRequest{
		Fields:        &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(3)), LandUseId: ptr(landUseID(1)), LandAreaSqFt: ptr(1076.39)},
		EffectiveFrom: timestamppb.New(y2020),
		Geometry:      &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if a := w.attrAt(sent.GetParcel().GetParcelId(), y2020); !near(a.area, 100) {
		t.Errorf("supplied land area stored as %v m², want 100", a.area)
	}
	if sent.GetGeometry().GetFeatureId() == g.GetFeatureId() {
		t.Error("two parcels share a feature_id")
	}
}

func TestCreateParcelErrors(t *testing.T) {
	w := startParcelWriter(t)
	late := w.newAddress(y2022, nil)
	retired := w.newAddress(y2020, &y2025)
	voided := w.newAddress(y2020, nil)
	if _, err := w.addresses.VoidAddress(context.Background(), withTrace(&addressesv1.VoidAddressRequest{AddressId: voided})); err != nil {
		t.Fatal(err)
	}
	before := w.state(tu.ParcelID(1))

	from := timestamppb.New(y2020)
	cases := []struct {
		name     string
		req      *parcelsv1.CreateParcelRequest
		want     connect.Code
		mentions []string
	}{
		{"legacy_id in use", &parcelsv1.CreateParcelRequest{Fields: fixtureFields(1), EffectiveFrom: from, LegacyId: ptr("FX-PARCEL-3")}, connect.CodeAlreadyExists, []string{"FX-PARCEL-3"}},
		{"legacy_id of a voided parcel", &parcelsv1.CreateParcelRequest{Fields: fixtureFields(1), EffectiveFrom: from, LegacyId: ptr("FX-PARCEL-20")}, connect.CodeAlreadyExists, nil},
		{"address created later", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: &late, LandUseId: ptr(landUseID(1))}, EffectiveFrom: from},
			connect.CodeFailedPrecondition, []string{late, "[2020-01-01T00:00:00Z, 2022-01-01T00:00:00Z)"}},
		{"address retired", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: &retired, LandUseId: ptr(landUseID(1))}, EffectiveFrom: from},
			connect.CodeFailedPrecondition, []string{"[2025-01-01T00:00:00Z, open)"}},
		{"address voided", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: &voided, LandUseId: ptr(landUseID(1))}, EffectiveFrom: from}, connect.CodeInvalidArgument, []string{voided}},
		{"address unknown", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: ptr(tu.MissingID), LandUseId: ptr(landUseID(1))}, EffectiveFrom: from}, connect.CodeInvalidArgument, nil},
		{"no address", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{LandUseId: ptr(landUseID(1))}, EffectiveFrom: from}, connect.CodeInvalidArgument, []string{"address_id"}},
		{"no land use", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(1))}, EffectiveFrom: from}, connect.CodeInvalidArgument, []string{"land_use_id"}},
		{"land use unknown", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(1)), LandUseId: ptr(tu.MissingID)}, EffectiveFrom: from}, connect.CodeInvalidArgument, nil},
		{"no effective_from", &parcelsv1.CreateParcelRequest{Fields: fixtureFields(1)}, connect.CodeInvalidArgument, nil},
		{"geometry without web_geometry", &parcelsv1.CreateParcelRequest{Fields: fixtureFields(1), EffectiveFrom: from,
			Geometry: &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))}}, connect.CodeInvalidArgument, []string{"web_geometry"}},
		{"invalid geometry", &parcelsv1.CreateParcelRequest{Fields: fixtureFields(1), EffectiveFrom: from,
			Geometry: &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(`{"type":"LineString","coordinates":[[0,0],[1,1]]}`)}}, connect.CodeInvalidArgument, []string{"LineString"}},
		{"properties an array", &parcelsv1.CreateParcelRequest{Fields: &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(1)), LandUseId: ptr(landUseID(1)), Properties: ptr(`[1]`)}, EffectiveFrom: from}, connect.CodeInvalidArgument, []string{"JSON object"}},
	}
	for _, c := range cases {
		_, err := w.create(c.req)
		expectCode(t, c.name, err, c.want, c.mentions...)
	}
	if after := w.state(tu.ParcelID(1)); after != before {
		t.Errorf("rejected creates changed the database:\n%s\nwant\n%s", after, before)
	}
}

func TestCorrectParcel(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.HistoricalParcel)
	later := w.attrAt(id, y2024)
	before := w.attrRows(id)

	tag := w.parcelEtag(parcelAttributes, id, y2021)
	p, err := w.correct(id, y2021, &parcelsv1.ParcelFields{FrontageFt: ptr(32.8084), DepthFt: ptr(1.0)}, &tag, "frontage_ft")
	if err != nil {
		t.Fatal(err)
	}
	if !timeEq(p.GetLegalValidFrom(), &y2020) || !timeEq(p.GetLegalValidTo(), &y2024) {
		t.Errorf("bounds [%v, %v), want [2020, 2024)", p.GetLegalValidFrom(), p.GetLegalValidTo())
	}
	checkEtagNames(t, "corrected", etag.KindParcelAttributes, p.GetEtag(), y2020)
	if p.GetEtag() == tag {
		t.Error("the etag didn't change")
	}
	// Only the masked field changed: depth was sent but not masked.
	a := w.attrAt(id, y2021)
	if !near(a.frontage, 10) || !near(a.depth, 26) || !near(a.area, 350) || a.traceID != wantTraceID {
		t.Errorf("corrected row = %+v", a)
	}
	if got := w.attrAt(id, y2024); !near(got.frontage, *later.frontage) || got.traceID != "fixture" {
		t.Errorf("the later row changed: %+v", got)
	}
	after := w.attrRows(id)
	if !strings.HasSuffix(after, "history 1") || strings.Count(after, "\n[") != strings.Count(before, "\n[") {
		t.Errorf("rows after correct:\n%s", after)
	}

	// Square feet are converted to square metres.
	if _, err := w.correct(id, y2021, &parcelsv1.ParcelFields{LandAreaSqFt: ptr(1076.39)}, nil, "land_area_sq_ft"); err != nil {
		t.Fatal(err)
	}
	if a := w.attrAt(id, y2021); !near(a.area, 100) {
		t.Errorf("land area %v m², want 100", a.area)
	}
	// Masked with no value, the area is computed from the geometry.
	if _, err := w.correct(id, y2021, nil, nil, "land_area_sq_ft"); err != nil {
		t.Fatal(err)
	}
	if a, want := w.attrAt(id, y2021), w.geometryArea(id, y2020); !near(a.area, want) {
		t.Errorf("land area %v m², want the geometry's %v", a.area, want)
	}
	// Other fields clear.
	if _, err := w.correct(id, y2021, nil, nil, "frontage_ft", "properties"); err != nil {
		t.Fatal(err)
	}
	if a := w.attrAt(id, y2021); a.frontage != nil || a.properties != nil {
		t.Errorf("cleared row = %+v", a)
	}
	// A new address and land use.
	p, err = w.correct(id, y2021, &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(7)), LandUseId: ptr(landUseID(3)), Properties: ptr(`{"a": 1}`)}, nil,
		"address_id", "land_use_id", "properties")
	if err != nil {
		t.Fatal(err)
	}
	if p.GetAddressId() != tu.AddressID(7) || p.GetLandUseId() != landUseID(3) || !strings.Contains(p.GetProperties(), `"a"`) {
		t.Errorf("corrected parcel = %v", p)
	}
}

func TestCorrectParcelErrors(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.HistoricalParcel)
	voided := w.newAddress(y2020, nil)
	if _, err := w.addresses.VoidAddress(context.Background(), withTrace(&addressesv1.VoidAddressRequest{AddressId: voided})); err != nil {
		t.Fatal(err)
	}
	before := w.state(id)

	cases := []struct {
		name     string
		id       string
		at       time.Time
		f        *parcelsv1.ParcelFields
		paths    []string
		want     connect.Code
		mentions []string
	}{
		{"unknown parcel", tu.MissingID, y2021, nil, []string{"frontage_ft"}, connect.CodeNotFound, nil},
		{"voided parcel", tu.ParcelID(tu.VoidedParcel), y2021, nil, []string{"frontage_ft"}, connect.CodeNotFound, nil},
		{"no row at legal_as_of", id, y2019, nil, []string{"frontage_ft"}, connect.CodeFailedPrecondition, []string{"2019"}},
		{"empty mask", id, y2021, nil, nil, connect.CodeInvalidArgument, []string{"update_mask"}},
		{"unknown path", id, y2021, nil, []string{"feature_id"}, connect.CodeInvalidArgument, []string{"feature_id"}},
		{"clearing address_id", id, y2021, nil, []string{"address_id"}, connect.CodeInvalidArgument, []string{"address_id"}},
		{"clearing land_use_id", id, y2021, nil, []string{"land_use_id"}, connect.CodeInvalidArgument, []string{"land_use_id"}},
		{"voided address", id, y2021, &parcelsv1.ParcelFields{AddressId: &voided}, []string{"address_id"}, connect.CodeInvalidArgument, []string{voided}},
		{"unknown address", id, y2021, &parcelsv1.ParcelFields{AddressId: ptr(tu.MissingID)}, []string{"address_id"}, connect.CodeInvalidArgument, nil},
		{"negative frontage", id, y2021, &parcelsv1.ParcelFields{FrontageFt: ptr(-1.0)}, []string{"frontage_ft"}, connect.CodeInvalidArgument, nil},
		{"properties an array", id, y2021, &parcelsv1.ParcelFields{Properties: ptr(`[1, 2]`)}, []string{"properties"}, connect.CodeInvalidArgument, []string{"JSON object"}},
		{"properties not JSON", id, y2021, &parcelsv1.ParcelFields{Properties: ptr(`{`)}, []string{"properties"}, connect.CodeInvalidArgument, nil},
		// Address 5's rows start in 2020 under another line: it exists.
		{"address that existed", id, y2021, &parcelsv1.ParcelFields{AddressId: ptr(tu.AddressID(tu.HistoricalAddress))}, []string{"address_id"}, codeOK, nil},
	}
	for _, c := range cases {
		_, err := w.correct(c.id, c.at, c.f, nil, c.paths...)
		expectCode(t, c.name, err, c.want, c.mentions...)
		if c.want == codeOK {
			before = w.state(id)
		}
	}
	if after := w.state(id); after != before {
		t.Errorf("rejected corrections changed the database:\n%s\nwant\n%s", after, before)
	}
}

// TestCorrectParcelAddressCover checks when a correction checks that the
// parcel's address exists over its row (docs/archive/parcel-writes/plan.md,
// finding 9): only when the correction sets address_id.
func TestCorrectParcelAddressCover(t *testing.T) {
	w := startParcelWriter(t)
	ctx := context.Background()
	short := w.newAddress(y2020, nil)
	res, err := w.create(&parcelsv1.CreateParcelRequest{
		Fields:        &parcelsv1.ParcelFields{AddressId: &short, LandUseId: ptr(landUseID(1))},
		EffectiveFrom: timestamppb.New(y2020),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := res.GetParcel().GetParcelId()
	// End the address early behind the writer's back, as legacy data may.
	if _, err := w.pool.Exec(ctx, `
		UPDATE core.address_attributes aa SET legal_valid_range = tstzrange('2020-01-01', '2022-01-01', '[)')
		FROM core.addresses a WHERE a.address_id = aa.address_id AND a.public_id = $1`, short); err != nil {
		t.Fatal(err)
	}

	_, err = w.correct(id, y2021, &parcelsv1.ParcelFields{FrontageFt: ptr(10.0)}, nil, "frontage_ft")
	expectCode(t, "correcting frontage", err, codeOK)
	_, err = w.correct(id, y2021, &parcelsv1.ParcelFields{AddressId: &short}, nil, "address_id")
	expectCode(t, "setting the same address", err, connect.CodeFailedPrecondition, short, "[2022-01-01T00:00:00Z, open)")
	_, err = w.correct(tu.ParcelID(3), y2021, &parcelsv1.ParcelFields{AddressId: &short}, nil, "address_id")
	expectCode(t, "moving parcel 3 to it", err, connect.CodeFailedPrecondition, short)
	// A bounded row needs the address only over that row.
	_, err = w.correct(tu.ParcelID(tu.HistoricalParcel), y2021, &parcelsv1.ParcelFields{AddressId: &short}, nil, "address_id")
	expectCode(t, "parcel 1's [2020, 2024)", err, connect.CodeFailedPrecondition, "[2022-01-01T00:00:00Z, 2024-01-01T00:00:00Z)")
}

func TestCorrectParcelGeometry(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.RedrawnParcel)
	geomBefore := w.geomRows(id)
	attrsBefore := w.attrRows(id)
	attrTag := w.parcelEtag(parcelAttributes, id, y2021)

	tag := w.parcelEtag(parcelGeometry, id, y2021)
	g, err := w.correctGeometry(id, y2021, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(eastHalfGeoJSON)}, &tag, "web_geometry")
	if err != nil {
		t.Fatal(err)
	}
	if g.GetFeatureId() != tu.RedrawnParcelEarlierFeature || !timeEq(g.GetLegalValidFrom(), &y2020) || !timeEq(g.GetLegalValidTo(), &y2024) {
		t.Errorf("corrected geometry = %v", g)
	}
	checkEtagNames(t, "corrected", etag.KindParcelGeometry, g.GetEtag(), y2020)
	if !strings.Contains(g.GetWebGeometry(), "MultiPolygon") || !strings.Contains(g.GetWebGeometry(), "-139.9996") {
		t.Errorf("web geometry = %s", g.GetWebGeometry())
	}

	after := strings.Split(w.geomRows(id), "\n")
	was := strings.Split(geomBefore, "\n")
	if len(after) != 3 || after[0] == was[0] || after[1] != was[1] || after[2] != "history 1" {
		t.Errorf("geometry rows went from\n%s\nto\n%s", geomBefore, strings.Join(after, "\n"))
	}
	if !strings.Contains(after[0], wantTraceID) || !strings.Contains(after[0], fmt.Sprint(tu.RedrawnParcelEarlierFeature)) {
		t.Errorf("corrected row = %s", after[0])
	}
	// The attributes, area included, aren't touched, so their etag holds.
	if got := w.attrRows(id); got != attrsBefore {
		t.Errorf("attributes changed:\n%s\nwant\n%s", got, attrsBefore)
	}
	if _, err := w.correct(id, y2021, &parcelsv1.ParcelFields{DepthFt: ptr(50.0)}, &attrTag, "depth_ft"); err != nil {
		t.Errorf("attribute etag after a geometry correction: %v", err)
	}

	// The legal shape and its SRID are set, and cleared, together.
	g, err = w.correctGeometry(id, y2025, &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))}, nil, "legal_geometry", "local_srid")
	if err != nil {
		t.Fatal(err)
	}
	if g.GetLocalSrid() != 3857 || !strings.Contains(g.GetLegalGeometry(), "MULTIPOLYGON") || g.GetFeatureId() != tu.ParcelFeatureID(tu.RedrawnParcel) {
		t.Errorf("geometry with a legal shape = %v", g)
	}
	g, err = w.correctGeometry(id, y2025, nil, nil, "legal_geometry", "local_srid")
	if err != nil {
		t.Fatal(err)
	}
	if g.LocalSrid != nil || g.LegalGeometry != nil || g.GetWebGeometry() == "" {
		t.Errorf("geometry with the legal shape cleared = %v", g)
	}
}

// TestParcelGeometryInvalid checks criterion 8's shapes, and the mask rules,
// on CorrectParcelGeometry. None may change anything.
func TestParcelGeometryInvalid(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.RedrawnParcel)
	before := w.state(id)

	web := func(s string) *parcelsv1.ParcelGeometryFields {
		return &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(s)}
	}
	legal := func(s string, srid int32) *parcelsv1.ParcelGeometryFields {
		return &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(s), LocalSrid: ptr(srid)}
	}
	webPath := []string{"web_geometry"}
	legalPaths := []string{"legal_geometry", "local_srid"}
	cases := []struct {
		name     string
		g        *parcelsv1.ParcelGeometryFields
		paths    []string
		mentions []string
	}{
		{"self-intersecting", web(`{"type":"Polygon","coordinates":[[[0,0],[1,1],[1,0],[0,1],[0,0]]]}`), webPath, []string{"invalid", "Self-intersection"}},
		{"a LineString", web(`{"type":"LineString","coordinates":[[0,0],[1,1]]}`), webPath, []string{"LineString"}},
		{"a point", web(`{"type":"Point","coordinates":[0,0]}`), webPath, []string{"Point"}},
		{"empty", web(`{"type":"Polygon","coordinates":[]}`), webPath, []string{"empty"}},
		{"3D", web(`{"type":"Polygon","coordinates":[[[0,0,1],[1,0,1],[1,1,1],[0,0,1]]]}`), webPath, []string{"two dimensions"}},
		{"crs naming another SRID", web(`{"type":"Polygon","crs":{"type":"name","properties":{"name":"EPSG:3857"}},"coordinates":[[[0,0],[1,0],[1,1],[0,0]]]}`), webPath, []string{"3857"}},
		{"outside WGS 84", web(`{"type":"Polygon","coordinates":[[[170,0],[190,0],[190,1],[170,0]]]}`), webPath, []string{"bounds"}},
		{"not GeoJSON", web(`{nope`), webPath, []string{"GeoJSON"}},
		{"clearing web_geometry", nil, webPath, []string{"can't be cleared"}},
		{"legal_geometry without local_srid in the mask", legal(mercatorWKT, 3857), []string{"legal_geometry"}, []string{"together"}},
		{"legal_geometry without local_srid", &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(mercatorWKT)}, legalPaths, []string{"together"}},
		{"an unknown SRID", legal(mercatorWKT, 999999), legalPaths, []string{"999999"}},
		{"legal shape not WKT", legal("POLYGON((0 0,1 0", 3857), legalPaths, []string{"WKT"}},
		{"legal shape as EWKT", legal("SRID=4326;"+mercatorWKT, 3857), legalPaths, []string{"EWKT"}},
		{"legal LineString", legal("LINESTRING(0 0,1 1)", 3857), legalPaths, []string{"LineString"}},
		{"unknown path", web(squareGeoJSON), []string{"feature_id"}, []string{"feature_id"}},
		{"empty mask", web(squareGeoJSON), nil, []string{"update_mask"}},
	}
	for _, c := range cases {
		_, err := w.correctGeometry(id, y2021, c.g, nil, c.paths...)
		expectCode(t, c.name, err, connect.CodeInvalidArgument, c.mentions...)
	}
	if after := w.state(id); after != before {
		t.Errorf("rejected corrections changed the database:\n%s\nwant\n%s", after, before)
	}

	_, err := w.correctGeometry(tu.ParcelID(tu.NoGeometryParcel), y2021, web(squareGeoJSON), nil, webPath...)
	expectCode(t, "a parcel without geometry", err, connect.CodeFailedPrecondition, "no geometry row")
	_, err = w.correctGeometry(tu.MissingID, y2021, web(squareGeoJSON), nil, webPath...)
	expectCode(t, "an unknown parcel", err, connect.CodeNotFound)
}

// TestParcelEtags checks the template's etag cases on each of a parcel's
// timelines, and that the timelines' etags aren't interchangeable.
func TestParcelEtags(t *testing.T) {
	w := startParcelWriter(t)
	attrs := tu.ParcelID(tu.HistoricalParcel) // rows [2020, 2024), [2024, ∞)
	geom := tu.ParcelID(tu.RedrawnParcel)     // geometry [2020, 2024), [2024, ∞)
	frontage := &parcelsv1.ParcelFields{FrontageFt: ptr(10.0)}
	shape := &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(eastHalfGeoJSON)}

	attrTag := w.parcelEtag(parcelAttributes, attrs, y2021)
	geomTag := w.parcelEtag(parcelGeometry, geom, y2021)
	_, err := w.correctGeometry(geom, y2021, shape, &attrTag, "web_geometry")
	expectCode(t, "attribute etag on CorrectParcelGeometry", err, connect.CodeInvalidArgument, "another kind")
	_, err = w.correct(attrs, y2021, frontage, &geomTag, "frontage_ft")
	expectCode(t, "geometry etag on CorrectParcel", err, connect.CodeInvalidArgument, "another kind")
	_, err = w.correct(attrs, y2021, frontage, ptr("garbage"), "frontage_ft")
	expectCode(t, "malformed etag", err, connect.CodeInvalidArgument)

	// The etag of the later row, sent to correct the earlier one.
	laterAttr := w.parcelEtag(parcelAttributes, attrs, y2025)
	_, err = w.correct(attrs, y2021, frontage, &laterAttr, "frontage_ft")
	expectCode(t, "attributes: wrong row", err, connect.CodeFailedPrecondition, "2024-01-01T00:00:00Z", "2020-01-01T00:00:00Z")
	laterGeom := w.parcelEtag(parcelGeometry, geom, y2025)
	_, err = w.correctGeometry(geom, y2021, shape, &laterGeom, "web_geometry")
	expectCode(t, "geometry: wrong row", err, connect.CodeFailedPrecondition, "2024-01-01T00:00:00Z")

	// A token read before a write is stale after it.
	if _, err := w.correct(attrs, y2021, frontage, &attrTag, "frontage_ft"); err != nil {
		t.Fatal(err)
	}
	_, err = w.correct(attrs, y2021, frontage, &attrTag, "frontage_ft")
	expectCode(t, "attributes: stale", err, connect.CodeAborted)
	if _, err := w.correctGeometry(geom, y2021, shape, &geomTag, "web_geometry"); err != nil {
		t.Fatal(err)
	}
	_, err = w.correctGeometry(geom, y2021, shape, &geomTag, "web_geometry")
	expectCode(t, "geometry: stale", err, connect.CodeAborted)
}

func TestParcelWriteWithoutTraceparent(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(2)
	_, err := w.c.CorrectParcel(context.Background(), connect.NewRequest(&parcelsv1.CorrectParcelRequest{
		ParcelId: id, Fields: &parcelsv1.ParcelFields{FrontageFt: ptr(12.0)}, UpdateMask: mask("frontage_ft"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := w.attrAt(id, time.Now()).traceID; len(got) != 32 || got == wantTraceID {
		t.Errorf("trace_id = %q, want a new random ID", got)
	}
}

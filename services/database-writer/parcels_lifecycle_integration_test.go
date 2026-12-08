//go:build integration

package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for changing, retiring and voiding parcels (docs/archive/parcel-writes/spec.md,
// acceptance criteria 3, 4, 6, and the Change parts of 7 and 9).

func (w parcelWriter) change(id string, at time.Time, f *parcelsv1.ParcelFields, etag *string, paths ...string) (*parcelsv1.ParcelDetails, error) {
	res, err := w.c.ChangeParcel(context.Background(), withTrace(&parcelsv1.ChangeParcelRequest{
		ParcelId: id, Fields: f, UpdateMask: mask(paths...), EffectiveFrom: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcel(), nil
}

func (w parcelWriter) changeGeometry(id string, at time.Time, g *parcelsv1.ParcelGeometryFields, etag *string, paths ...string) (*parcelsv1.ParcelGeometry, error) {
	res, err := w.c.ChangeParcelGeometry(context.Background(), withTrace(&parcelsv1.ChangeParcelGeometryRequest{
		ParcelId: id, Fields: g, UpdateMask: mask(paths...), EffectiveFrom: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetGeometry(), nil
}

func (w parcelWriter) retire(id string, at time.Time, etag *string) (*parcelsv1.ParcelDetails, error) {
	res, err := w.c.RetireParcel(context.Background(), withTrace(&parcelsv1.RetireParcelRequest{
		ParcelId: id, EffectiveTo: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcel(), nil
}

func (w parcelWriter) void(id string, etag *string) error {
	_, err := w.c.VoidParcel(context.Background(), withTrace(&parcelsv1.VoidParcelRequest{ParcelId: id, Etag: etag}))
	return err
}

// bounds lists the legal ranges of a parcel's rows in table, years only,
// with label after each when it isn't empty. filter narrows the rows.
func (w parcelWriter) bounds(table, label, filter, id string) []string {
	w.t.Helper()
	if label == "" {
		label = "''"
	}
	if filter == "" {
		filter = "true"
	}
	rows, err := w.pool.Query(context.Background(), `
		SELECT lower(r.legal_valid_range), upper(r.legal_valid_range), `+label+`
		FROM `+table+` r JOIN core.parcels p ON p.parcel_id = r.parcel_id
		WHERE p.public_id = $1 AND `+filter+`
		ORDER BY lower(r.legal_valid_range) NULLS FIRST`, id)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var from, to *time.Time
		var l string
		if err := rows.Scan(&from, &to, &l); err != nil {
			w.t.Fatal(err)
		}
		s := "[" + year(from) + ", " + year(to) + ")"
		if l != "" {
			s += " " + l
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w parcelWriter) expectBounds(label, table, id string, want ...string) {
	w.t.Helper()
	if got := w.bounds(table, "", "", id); strings.Join(got, " ") != strings.Join(want, " ") {
		w.t.Errorf("%s: %s rows %v, want %v", label, table, got, want)
	}
}

// children describes every child row of a parcel, with each table's history
// count, so a test can check what a cascade did.
func (w parcelWriter) children(id string) string {
	w.t.Helper()
	var b strings.Builder
	for _, ct := range parcelChildren {
		filter := ""
		if ct.table == "core.parcel_neighborhood_definitions" {
			filter = "r.legal_valid_range IS NOT NULL" // keep the order stable; non-legal rows are below
		}
		var history int
		if err := w.pool.QueryRow(context.Background(), `
			SELECT count(*) FROM `+ct.table+`_history h JOIN core.parcels p ON p.parcel_id = h.parcel_id
			WHERE p.public_id = $1`, id).Scan(&history); err != nil {
			w.t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %v history %d\n", ct.table, w.bounds(ct.table, "", filter, id), history)
	}
	var nonLegal string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(r::text, ' ' ORDER BY r.parcel_neighborhood_definition_id), '')
		FROM core.parcel_neighborhood_definitions r JOIN core.parcels p ON p.parcel_id = r.parcel_id
		WHERE p.public_id = $1 AND NOT r.is_legal`, id).Scan(&nonLegal); err != nil {
		w.t.Fatal(err)
	}
	return b.String() + "non-legal " + nonLegal
}

func TestChangeParcel(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.HistoricalParcel) // [2020, 2024) and [2024, ∞)
	earlier := w.attrAt(id, y2021)

	tag := w.parcelEtag(parcelAttributes, id, y2022)
	p, err := w.change(id, y2022, &parcelsv1.ParcelFields{FrontageFt: ptr(32.8084), DepthFt: ptr(1.0)}, &tag, "frontage_ft")
	if err != nil {
		t.Fatal(err)
	}
	if !timeEq(p.GetLegalValidFrom(), &y2022) || !timeEq(p.GetLegalValidTo(), &y2024) {
		t.Errorf("bounds [%v, %v), want [2022, 2024)", p.GetLegalValidFrom(), p.GetLegalValidTo())
	}
	checkEtagNames(t, "changed", etag.KindParcelAttributes, p.GetEtag(), y2022)
	w.expectBounds("after the change", "core.parcel_attributes", id, "[2020, 2022)", "[2022, 2024)", "[2024, ∞)")
	// The new row copies the unmasked fields; the split row keeps its values.
	a := w.attrAt(id, y2023)
	if !near(a.frontage, 10) || !near(a.depth, *earlier.depth) || !near(a.area, *earlier.area) ||
		a.addressID != earlier.addressID || *a.properties != *earlier.properties || a.traceID != wantTraceID {
		t.Errorf("new row = %+v, want the earlier row's values but frontage 10", a)
	}
	if b := w.attrAt(id, y2021); !near(b.frontage, *earlier.frontage) || b.traceID != wantTraceID {
		t.Errorf("split row = %+v", b)
	}

	// Masked without a value, the area is computed from the geometry at T.
	if _, err := w.change(id, y2023, nil, nil, "land_area_sq_ft"); err != nil {
		t.Fatal(err)
	}
	if a, want := w.attrAt(id, y2023), w.geometryArea(id, y2023); !near(a.area, want) {
		t.Errorf("land area %v, want the geometry's %v", a.area, want)
	}

	// Retries and etags.
	_, err = w.change(id, y2022, &parcelsv1.ParcelFields{FrontageFt: ptr(1.0)}, nil, "frontage_ft")
	expectCode(t, "a change at a row's start", err, connect.CodeFailedPrecondition, "CorrectParcel")
	_, err = w.change(id, y2022.AddDate(0, 6, 0), &parcelsv1.ParcelFields{FrontageFt: ptr(1.0)}, &tag, "frontage_ft")
	expectCode(t, "a stale etag", err, connect.CodeAborted)
	later := w.parcelEtag(parcelAttributes, id, y2025)
	_, err = w.change(id, y2022.AddDate(0, 6, 0), &parcelsv1.ParcelFields{FrontageFt: ptr(1.0)}, &later, "frontage_ft")
	expectCode(t, "another row's etag", err, connect.CodeFailedPrecondition, "2024-01-01T00:00:00Z")
	geomTag := w.parcelEtag(parcelGeometry, id, y2025)
	_, err = w.change(id, y2025, &parcelsv1.ParcelFields{FrontageFt: ptr(1.0)}, &geomTag, "frontage_ft")
	expectCode(t, "a geometry etag", err, connect.CodeInvalidArgument, "another kind")
	_, err = w.change(id, y2025, nil, nil, "address_id")
	expectCode(t, "clearing address_id", err, connect.CodeInvalidArgument, "address_id")
	_, err = w.change(id, y2025, nil, nil)
	expectCode(t, "an empty mask", err, connect.CodeInvalidArgument, "update_mask")
	_, err = w.change(tu.ParcelID(tu.VoidedParcel), y2025, &parcelsv1.ParcelFields{FrontageFt: ptr(1.0)}, nil, "frontage_ft")
	expectCode(t, "a voided parcel", err, connect.CodeNotFound)
}

// TestParcelRetireAndReopen retires a parcel created in the test, then
// reopens its attributes and its geometry.
func TestParcelRetireAndReopen(t *testing.T) {
	w := startParcelWriter(t)
	res, err := w.create(&parcelsv1.CreateParcelRequest{
		Fields:        fixtureFields(1),
		EffectiveFrom: timestamppb.New(y2020),
		Geometry:      &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)},
	})
	if err != nil {
		t.Fatal(err)
	}
	id, feature := res.GetParcel().GetParcelId(), res.GetGeometry().GetFeatureId()

	p, err := w.retire(id, y2025, ptr(res.GetParcel().GetEtag()))
	if err != nil {
		t.Fatal(err)
	}
	if !timeEq(p.GetLegalValidFrom(), &y2020) || !timeEq(p.GetLegalValidTo(), &y2025) {
		t.Errorf("retired bounds [%v, %v), want [2020, 2025)", p.GetLegalValidFrom(), p.GetLegalValidTo())
	}
	w.expectBounds("retired", "core.parcel_attributes", id, "[2020, 2025)")
	w.expectBounds("retired", "geo.parcel_geometry", id, "[2020, 2025)")
	_, err = w.retire(id, y2025, nil)
	expectCode(t, "retiring again", err, connect.CodeFailedPrecondition, "already retired")

	// A shape can't reopen where the parcel doesn't exist.
	_, err = w.changeGeometry(id, y2026, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, nil, "web_geometry")
	expectCode(t, "geometry after retirement", err, connect.CodeFailedPrecondition, "[2026-01-01T00:00:00Z, open)")

	// Reopening copies nothing, so it must name both required fields.
	_, err = w.change(id, y2026, &parcelsv1.ParcelFields{FrontageFt: ptr(1.0)}, nil, "frontage_ft")
	expectCode(t, "reopening without address and land use", err, connect.CodeInvalidArgument, "address_id and land_use_id")
	_, err = w.change(id, y2026, fixtureFields(2), ptr(p.GetEtag()), "address_id", "land_use_id")
	expectCode(t, "reopening with an etag", err, connect.CodeFailedPrecondition, "send no etag")
	late := w.newAddress(y2030, nil)
	_, err = w.change(id, y2026, &parcelsv1.ParcelFields{AddressId: &late, LandUseId: ptr(landUseID(1))}, nil, "address_id", "land_use_id")
	expectCode(t, "reopening with a later address", err, connect.CodeFailedPrecondition, late)
	p, err = w.change(id, y2026, fixtureFields(2), nil, "address_id", "land_use_id")
	if err != nil {
		t.Fatal(err)
	}
	if p.GetAddressId() != tu.AddressID(2) || p.FrontageFt != nil || p.FeatureId != nil {
		t.Errorf("reopened parcel = %v", p)
	}
	w.expectBounds("reopened", "core.parcel_attributes", id, "[2020, 2025)", "[2026, ∞)")
	// Cascaded rows stay ended.
	w.expectBounds("reopened", "geo.parcel_geometry", id, "[2020, 2025)")

	// The shape reopens inside the new row, keeping the feature ID.
	_, err = w.changeGeometry(id, y2026, &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))}, nil, "legal_geometry", "local_srid")
	expectCode(t, "reopening geometry without web_geometry", err, connect.CodeInvalidArgument, "web_geometry")
	g, err := w.changeGeometry(id, y2030, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(eastHalfGeoJSON), LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))}, nil, "web_geometry")
	if err != nil {
		t.Fatal(err)
	}
	if g.GetFeatureId() != feature || g.LegalGeometry != nil || !timeEq(g.GetLegalValidFrom(), &y2030) || g.GetLegalValidTo() != nil {
		t.Errorf("reopened geometry = %v, want feature %d and no legal shape (unmasked)", g, feature)
	}
	w.expectBounds("geometry reopened", "geo.parcel_geometry", id, "[2020, 2025)", "[2030, ∞)")
	// In the gap left by the retirement, between rows.
	_, err = w.changeGeometry(id, y2025.AddDate(0, 6, 0), &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, nil, "web_geometry")
	expectCode(t, "geometry in the attribute gap", err, connect.CodeFailedPrecondition, "[2025-07-01T00:00:00Z, 2026-01-01T00:00:00Z)")
	// Inside the reopened row, before the later shape: it runs up to it.
	g, err = w.changeGeometry(id, y2026, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, nil, "web_geometry")
	if err != nil {
		t.Fatal(err)
	}
	if g.GetFeatureId() != feature || !timeEq(g.GetLegalValidTo(), &y2030) {
		t.Errorf("geometry filling the gap = %v", g)
	}
}

func TestRetireParcel(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.MultiOwnerParcel)
	before := w.children(id)

	p, err := w.retire(id, y2026, ptr(w.parcelEtag(parcelAttributes, id, y2026)))
	if err != nil {
		t.Fatal(err)
	}
	if !timeEq(p.GetLegalValidFrom(), &y2020) || !timeEq(p.GetLegalValidTo(), &y2026) || len(p.GetPartyIds()) != 2 {
		t.Errorf("retired parcel = %v", p)
	}
	checkEtagNames(t, "retired", etag.KindParcelAttributes, p.GetEtag(), y2020)
	w.expectBounds("retired", "core.parcel_attributes", id, "[2020, 2026)")
	after := w.children(id)
	want := strings.NewReplacer("2020, ∞)", "2020, 2026)", "history 0", "history 1", "history 1\n", "history 2\n").Replace(before)
	// Parcel 2 has two owners, so its ownership history has two rows.
	want = strings.Replace(want, "core.parcel_parties [[2020, 2026) [2020, 2026)] history 1", "core.parcel_parties [[2020, 2026) [2020, 2026)] history 2", 1)
	if after != want {
		t.Errorf("children went from\n%s\nto\n%s\nwant\n%s", before, after, want)
	}
	if !strings.Contains(after, "non-legal (") {
		t.Errorf("parcel 2 has no non-legal neighborhood row to leave alone:\n%s", after)
	}
	var visible int
	if err := w.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM core.parcels p JOIN core.parcel_attributes pa ON pa.parcel_id = p.parcel_id
		WHERE p.public_id = $1 AND pa.legal_valid_range @> $2::timestamptz`, id, y2026).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if visible != 0 {
		t.Error("the parcel is still readable at 2026")
	}

	_, err = w.retire(id, y2030, nil)
	expectCode(t, "retiring again later", err, connect.CodeFailedPrecondition, "already retired")
	_, err = w.retire(id, y2020, nil)
	expectCode(t, "retiring at the row's start", err, connect.CodeFailedPrecondition, "would be empty")
	_, err = w.retire(tu.ParcelID(tu.HistoricalParcel), y2021, nil)
	expectCode(t, "retiring before a later row", err, connect.CodeFailedPrecondition, "a later row starts at 2024-01-01T00:00:00Z")
}

func TestRetireParcelRefused(t *testing.T) {
	w := startParcelWriter(t)
	ctx := context.Background()

	// Parcel 5 was sold in transfer 6, on 2025-01-10.
	sold := tu.ParcelID(5)
	before := w.state(sold) + w.children(sold)
	_, err := w.retire(sold, y2024, nil)
	expectCode(t, "retiring before a sale", err, connect.CodeFailedPrecondition, tu.TransferID(6), "2025-01-10")
	if got := w.state(sold) + w.children(sold); got != before {
		t.Errorf("a refused retirement changed parcel 5:\n%s\nwant\n%s", got, before)
	}

	// A child row starting after T would be emptied.
	id := tu.ParcelID(3)
	if _, err := w.pool.Exec(ctx, `
		UPDATE core.parcel_valuations pv SET legal_valid_range = tstzrange('2027-01-01', NULL, '[)')
		FROM core.parcels p WHERE p.parcel_id = pv.parcel_id AND p.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	before = w.state(id) + w.children(id)
	_, err = w.retire(id, y2026, nil)
	expectCode(t, "a child row after T", err, connect.CodeFailedPrecondition, "valuation", "[2027-01-01T00:00:00Z, open) would be emptied")
	if got := w.state(id) + w.children(id); got != before {
		t.Errorf("a refused retirement changed parcel 3:\n%s\nwant\n%s", got, before)
	}
}

func TestVoidParcel(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.NoGeometryParcel)
	before := w.attrRows(id)

	geomTag := w.parcelEtag(parcelGeometry, tu.ParcelID(1), y2021)
	expectCode(t, "a geometry etag", w.void(id, &geomTag), connect.CodeInvalidArgument, "another kind")
	// The etag's row isn't checked: a stale one is accepted.
	stale := w.parcelEtag(parcelAttributes, id, y2021)
	if _, err := w.correct(id, y2021, &parcelsv1.ParcelFields{DepthFt: ptr(3.0)}, nil, "depth_ft"); err != nil {
		t.Fatal(err)
	}
	before = w.attrRows(id)
	if err := w.void(id, &stale); err != nil {
		t.Fatal(err)
	}
	var voided bool
	var voidedAt *time.Time
	var trace string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT is_voided, voided_at, trace_id FROM core.parcels WHERE public_id = $1`, id).Scan(&voided, &voidedAt, &trace); err != nil {
		t.Fatal(err)
	}
	if !voided || voidedAt == nil || trace != wantTraceID {
		t.Errorf("voided %v at %v, trace_id %q", voided, voidedAt, trace)
	}
	if got := w.attrRows(id); got != before {
		t.Errorf("voiding changed the attribute rows:\n%s\nwant\n%s", got, before)
	}
	expectCode(t, "voiding twice", w.void(id, nil), connect.CodeNotFound)
	_, err := w.correct(id, y2021, &parcelsv1.ParcelFields{DepthFt: ptr(1.0)}, nil, "depth_ft")
	expectCode(t, "correcting a voided parcel", err, connect.CodeNotFound)

	// Parcel 5 was sold in transfers 1 and 6.
	expectCode(t, "voiding a sold parcel", w.void(tu.ParcelID(5), nil), connect.CodeFailedPrecondition,
		tu.TransferID(1), tu.TransferID(6))
}

func TestChangeParcelGeometry(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.RedrawnParcel) // [2020, 2024) feature 1109, [2024, ∞) feature 1009
	attrTag := w.parcelEtag(parcelAttributes, id, y2025)
	if _, err := w.correctGeometry(id, y2025, &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))}, nil, "legal_geometry", "local_srid"); err != nil {
		t.Fatal(err)
	}

	tag := w.parcelEtag(parcelGeometry, id, y2025)
	g, err := w.changeGeometry(id, y2025, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(eastHalfGeoJSON)}, &tag, "web_geometry")
	if err != nil {
		t.Fatal(err)
	}
	feature := tu.ParcelFeatureID(tu.RedrawnParcel)
	if g.GetFeatureId() != feature || !timeEq(g.GetLegalValidFrom(), &y2025) || g.GetLegalValidTo() != nil ||
		!strings.Contains(g.GetWebGeometry(), "-139.9996") || g.GetLocalSrid() != 3857 {
		t.Errorf("new geometry = %v, want feature %d with the copied legal shape", g, feature)
	}
	checkEtagNames(t, "changed", etag.KindParcelGeometry, g.GetEtag(), y2025)
	got := w.bounds("geo.parcel_geometry", "r.feature_id::text", "", id)
	if want := []string{"[2020, 2024) 1109", "[2024, 2025) 1009", "[2025, ∞) 1009"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("geometry rows %v, want %v", got, want)
	}

	// The attributes aren't touched, so their etag holds.
	if _, err := w.change(id, y2026, &parcelsv1.ParcelFields{DepthFt: ptr(5.0)}, &attrTag, "depth_ft"); err != nil {
		t.Errorf("attribute etag after a geometry change: %v", err)
	}
	_, err = w.changeGeometry(id, y2025, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, nil, "web_geometry")
	expectCode(t, "a change at a row's start", err, connect.CodeFailedPrecondition, "CorrectParcelGeometry")
	_, err = w.changeGeometry(id, y2026, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, &tag, "web_geometry")
	expectCode(t, "a stale etag", err, connect.CodeAborted)
	_, err = w.changeGeometry(id, y2026, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, &attrTag, "web_geometry")
	expectCode(t, "an attribute etag", err, connect.CodeInvalidArgument, "another kind")
	_, err = w.changeGeometry(id, y2026, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(`{"type":"LineString","coordinates":[[0,0],[1,1]]}`)}, nil, "web_geometry")
	expectCode(t, "an invalid shape", err, connect.CodeInvalidArgument, "LineString")
	// A split may leave web_geometry out of the mask: it's copied.
	g, err = w.changeGeometry(id, y2026, nil, nil, "legal_geometry", "local_srid")
	if err != nil {
		t.Fatal(err)
	}
	if g.LegalGeometry != nil || !strings.Contains(g.GetWebGeometry(), "-139.9996") {
		t.Errorf("geometry with the legal shape cleared = %v", g)
	}

	// Parcel 21 has never had a shape: a new feature ID.
	bare := tu.ParcelID(tu.NoGeometryParcel)
	_, err = w.changeGeometry(bare, y2021, &parcelsv1.ParcelGeometryFields{LegalGeometry: ptr(mercatorWKT), LocalSrid: ptr(int32(3857))}, nil, "legal_geometry", "local_srid")
	expectCode(t, "reopening without web_geometry", err, connect.CodeInvalidArgument, "web_geometry")
	g, err = w.changeGeometry(bare, y2021, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, nil, "web_geometry")
	if err != nil {
		t.Fatal(err)
	}
	if g.GetFeatureId() == 0 || !timeEq(g.GetLegalValidFrom(), &y2021) || g.GetLegalValidTo() != nil {
		t.Errorf("parcel 21's first geometry = %v", g)
	}
	var shared int
	if err := w.pool.QueryRow(context.Background(), `SELECT count(DISTINCT parcel_id) FROM geo.parcel_geometry WHERE feature_id = $1`, g.GetFeatureId()).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	if shared != 1 {
		t.Errorf("feature %d is used by %d parcels", g.GetFeatureId(), shared)
	}
	// Before parcel 21's attribute rows start, there's no parcel.
	_, err = w.changeGeometry(bare, y2019, &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)}, nil, "web_geometry")
	expectCode(t, "before the parcel's life", err, connect.CodeFailedPrecondition, "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)")
}

//go:build integration

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the parcel boundary corrections (docs/archive/parcel-writes/spec.md,
// acceptance criterion 5 and the boundary parts of 7).

var y2028 = time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)

func (w parcelWriter) move(id string, boundary, to time.Time, etag *string) ([]*parcelsv1.ParcelDetails, error) {
	res, err := w.c.MoveParcelBoundary(context.Background(), withTrace(&parcelsv1.MoveParcelBoundaryRequest{
		ParcelId: id, Boundary: timestamppb.New(boundary), MoveTo: timestamppb.New(to), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcels(), nil
}

func (w parcelWriter) remove(id string, boundary time.Time, keep parcelsv1.Keep, etag *string) (*parcelsv1.ParcelDetails, error) {
	res, err := w.c.RemoveParcelBoundary(context.Background(), withTrace(&parcelsv1.RemoveParcelBoundaryRequest{
		ParcelId: id, Boundary: timestamppb.New(boundary), Keep: keep, Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcel(), nil
}

func (w parcelWriter) moveGeometry(id string, boundary, to time.Time, etag *string) ([]*parcelsv1.ParcelGeometry, error) {
	res, err := w.c.MoveParcelGeometryBoundary(context.Background(), withTrace(&parcelsv1.MoveParcelGeometryBoundaryRequest{
		ParcelId: id, Boundary: timestamppb.New(boundary), MoveTo: timestamppb.New(to), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetGeometries(), nil
}

func (w parcelWriter) removeGeometry(id string, boundary time.Time, keep parcelsv1.Keep, etag *string) (*parcelsv1.ParcelGeometry, error) {
	res, err := w.c.RemoveParcelGeometryBoundary(context.Background(), withTrace(&parcelsv1.RemoveParcelGeometryBoundaryRequest{
		ParcelId: id, Boundary: timestamppb.New(boundary), Keep: keep, Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetGeometry(), nil
}

// shapedParcel creates a parcel from 2020 with a shape, owned by fixture
// party 1 over ownership, a range the test sets by SQL ("[2020-01-01,)").
func (w parcelWriter) shapedParcel(address string, ownership string) string {
	return w.shapedParcelFrom(y2020, address, ownership)
}

// shapedParcelFrom is shapedParcel for a parcel starting at from.
func (w parcelWriter) shapedParcelFrom(from time.Time, address string, ownership string) string {
	w.t.Helper()
	res, err := w.create(&parcelsv1.CreateParcelRequest{
		Fields:        &parcelsv1.ParcelFields{AddressId: &address, LandUseId: ptr(landUseID(1))},
		EffectiveFrom: timestamppb.New(from),
		Geometry:      &parcelsv1.ParcelGeometryFields{WebGeometry: ptr(squareGeoJSON)},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	id := res.GetParcel().GetParcelId()
	if _, err := w.pool.Exec(context.Background(), `
		INSERT INTO core.parcel_parties (parcel_id, party_id, ownership_share, legal_valid_range, trace_id)
		SELECT p.parcel_id, pt.party_id, 1, $3::tstzrange, 'test'
		FROM core.parcels p, core.parties pt WHERE p.public_id = $1 AND pt.public_id = $2`,
		id, tu.PartyID(1), ownership); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w parcelWriter) expectChildren(label, id string, want ...string) {
	w.t.Helper()
	w.expectBounds(label, "geo.parcel_geometry", id, want...)
	w.expectBounds(label, "core.parcel_parties", id, want...)
}

func TestMoveParcelBoundary(t *testing.T) {
	w := startParcelWriter(t)
	// The owner's row ends in 2021, so moving the start to 2022 would empty it.
	id := w.shapedParcel(tu.AddressID(1), "[2020-01-01,2021-01-01)")
	before := w.state(id) + w.children(id)
	_, err := w.move(id, y2020, y2022, nil)
	expectCode(t, "a move that empties a child", err, connect.CodeFailedPrecondition,
		"ownership by party "+tu.PartyID(1), "would be emptied")
	if got := w.state(id) + w.children(id); got != before {
		t.Errorf("a refused move changed the parcel:\n%s\nwant\n%s", got, before)
	}
	if _, err := w.pool.Exec(context.Background(), `
		UPDATE core.parcel_parties pp SET legal_valid_range = tstzrange('2020-01-01', NULL, '[)')
		FROM core.parcels p WHERE p.parcel_id = pp.parcel_id AND p.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}

	// Moving the first start later trims the children's starts.
	moved, err := w.move(id, y2020, y2022, ptr(w.parcelEtag(parcelAttributes, id, y2021)))
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 || !timeEq(moved[0].GetLegalValidFrom(), &y2022) || moved[0].GetLegalValidTo() != nil {
		t.Fatalf("moved rows = %v", moved)
	}
	checkEtagNames(t, "moved", etag.KindParcelAttributes, moved[0].GetEtag(), y2022)
	w.expectBounds("start moved later", "core.parcel_attributes", id, "[2022, ∞)")
	w.expectChildren("start moved later", id, "[2022, ∞)")
	_, err = w.move(id, y2020, y2022, nil)
	expectCode(t, "the same move again", err, connect.CodeFailedPrecondition, "no row starts or ends at 2020")

	// Moving it earlier covers more time; the children aren't extended.
	if _, err := w.move(id, y2022, y2021, nil); err != nil {
		t.Fatal(err)
	}
	w.expectBounds("start moved earlier", "core.parcel_attributes", id, "[2021, ∞)")
	w.expectChildren("start moved earlier", id, "[2022, ∞)")

	// Moving an end earlier trims the children's ends.
	if _, err := w.retire(id, y2030, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.move(id, y2030, y2028, nil); err != nil {
		t.Fatal(err)
	}
	w.expectBounds("end moved earlier", "core.parcel_attributes", id, "[2021, 2028)")
	w.expectChildren("end moved earlier", id, "[2022, 2028)")

	// Widening a gap trims what's in it.
	if _, err := w.change(id, y2030, fixtureFields(1), nil, "address_id", "land_use_id"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.move(id, y2028, y2026, nil); err != nil {
		t.Fatal(err)
	}
	w.expectBounds("gap widened", "core.parcel_attributes", id, "[2021, 2026)", "[2030, ∞)")
	w.expectChildren("gap widened", id, "[2022, 2026)")
	// A move can't pass the boundary across the gap.
	_, err = w.move(id, y2026, y2030, nil)
	expectCode(t, "closing the gap by a move", err, connect.CodeFailedPrecondition, "2030")

	// Between two rows, a move only shifts time between them.
	if _, err := w.change(id, y2024, &parcelsv1.ParcelFields{FrontageFt: ptr(10.0)}, nil, "frontage_ft"); err != nil {
		t.Fatal(err)
	}
	moved, err = w.move(id, y2024, y2025, ptr(w.parcelEtag(parcelAttributes, id, y2024)))
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 2 || !timeEq(moved[0].GetLegalValidTo(), &y2025) || !timeEq(moved[1].GetLegalValidFrom(), &y2025) {
		t.Errorf("moved rows = %v", moved)
	}
	w.expectBounds("inner move", "core.parcel_attributes", id, "[2021, 2025)", "[2025, 2026)", "[2030, ∞)")
	w.expectChildren("inner move", id, "[2022, 2026)")

	_, err = w.move(id, y2025, y2025, nil)
	expectCode(t, "move_to equal to boundary", err, connect.CodeInvalidArgument)
	_, err = w.move(id, y2025, y2021, nil)
	expectCode(t, "a move that empties a row", err, connect.CodeFailedPrecondition, "2021")
}

func TestMoveParcelBoundaryRefused(t *testing.T) {
	w := startParcelWriter(t)

	// Parcel 5 was sold in transfer 1, on 2021-03-01.
	sold := tu.ParcelID(5)
	before := w.state(sold) + w.children(sold)
	_, err := w.move(sold, y2020, y2022, nil)
	expectCode(t, "uncovering a sale", err, connect.CodeFailedPrecondition, tu.TransferID(1), "[2020-01-01T00:00:00Z, 2022-01-01T00:00:00Z)")
	if got := w.state(sold) + w.children(sold); got != before {
		t.Errorf("a refused move changed parcel 5:\n%s\nwant\n%s", got, before)
	}

	// A row that gains time needs its address over that time (finding 9).
	mid2021 := y2021.AddDate(0, 6, 0)
	late := w.newAddress(mid2021, nil)
	id := w.shapedParcelFrom(y2022, late, "[2022-01-01,)")
	_, err = w.move(id, y2022, y2021, nil)
	expectCode(t, "gaining time before the address", err, connect.CodeFailedPrecondition, late, "[2021-01-01T00:00:00Z, 2021-07-01T00:00:00Z)")
	if _, err := w.move(id, y2022, mid2021, nil); err != nil {
		t.Errorf("gaining time inside the address's life: %v", err)
	}

	// The etag must be one of the rows meeting at the boundary.
	attrs := tu.ParcelID(tu.HistoricalParcel) // [2020, 2024), [2024, ∞)
	stale := w.parcelEtag(parcelAttributes, attrs, y2021)
	moved, err := w.move(attrs, y2024, y2023, &stale)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.move(attrs, y2023, y2022, &stale)
	expectCode(t, "a stale etag on a move", err, connect.CodeAborted)
	_, err = w.move(attrs, y2023, y2022, ptr(moved[1].GetEtag()))
	expectCode(t, "the later row's etag", err, codeOK)
	geomTag := w.parcelEtag(parcelGeometry, attrs, y2021)
	_, err = w.move(attrs, y2022, y2023, &geomTag)
	expectCode(t, "a geometry etag", err, connect.CodeInvalidArgument, "another kind")
}

func TestRemoveParcelBoundary(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.HistoricalParcel) // [2020, 2024) area 350, [2024, ∞) area 410
	later := w.attrAt(id, y2025)

	_, err := w.remove(id, y2024, parcelsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "merge without keep", err, connect.CodeInvalidArgument, "keep")
	_, err = w.remove(id, y2020, parcelsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "remove the first start", err, connect.CodeFailedPrecondition, "first start")
	earlierTag := w.parcelEtag(parcelAttributes, id, y2021)
	_, err = w.remove(id, y2024, parcelsv1.Keep_KEEP_LATER, &earlierTag)
	expectCode(t, "the dropped row's etag", err, connect.CodeFailedPrecondition)

	p, err := w.remove(id, y2024, parcelsv1.Keep_KEEP_LATER, ptr(w.parcelEtag(parcelAttributes, id, y2025)))
	if err != nil {
		t.Fatal(err)
	}
	if !timeEq(p.GetLegalValidFrom(), &y2020) || p.GetLegalValidTo() != nil {
		t.Errorf("merged bounds [%v, %v), want [2020, ∞)", p.GetLegalValidFrom(), p.GetLegalValidTo())
	}
	w.expectBounds("merged", "core.parcel_attributes", id, "[2020, ∞)")
	if a := w.attrAt(id, y2021); !near(a.area, *later.area) || !near(a.frontage, *later.frontage) {
		t.Errorf("merged row = %+v, want the later row's values", a)
	}
	// One row updated and one deleted, each kept in history.
	if got := w.attrRows(id); !strings.HasSuffix(got, "history 2") {
		t.Errorf("rows after the merge:\n%s", got)
	}
	_, err = w.remove(id, y2024, parcelsv1.Keep_KEEP_LATER, nil)
	expectCode(t, "the same remove again", err, connect.CodeFailedPrecondition)

	// Removing a retirement makes the parcel open again; the children it
	// ended stay ended.
	shaped := w.shapedParcel(tu.AddressID(2), "[2020-01-01,)")
	if _, err := w.retire(shaped, y2025, nil); err != nil {
		t.Fatal(err)
	}
	_, err = w.remove(shaped, y2025, parcelsv1.Keep_KEEP_EARLIER, nil)
	expectCode(t, "keep where one row meets", err, connect.CodeInvalidArgument, "unspecified")
	if _, err := w.remove(shaped, y2025, parcelsv1.Keep_KEEP_UNSPECIFIED, nil); err != nil {
		t.Fatal(err)
	}
	w.expectBounds("retirement removed", "core.parcel_attributes", shaped, "[2020, ∞)")
	w.expectChildren("retirement removed", shaped, "[2020, 2025)")

	// The kept row gains time, so its address must cover it.
	retiring := w.newAddress(y2020, nil)
	short := w.shapedParcel(retiring, "[2020-01-01,2025-01-01)")
	if _, err := w.retire(short, y2025, nil); err != nil {
		t.Fatal(err)
	}
	// With the parcel retired, the address can retire too.
	if _, err := w.addresses.RetireAddress(context.Background(), withTrace(&addressesv1.RetireAddressRequest{
		AddressId: retiring, EffectiveTo: timestamppb.New(y2026),
	})); err != nil {
		t.Fatal(err)
	}
	_, err = w.remove(short, y2025, parcelsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "un-retiring past the address", err, connect.CodeFailedPrecondition, retiring, "[2026-01-01T00:00:00Z, open)")
}

func TestParcelGeometryBoundaries(t *testing.T) {
	w := startParcelWriter(t)
	id := tu.ParcelID(tu.RedrawnParcel) // [2020, 2024) feature 1109, [2024, ∞) feature 1009
	features := func() string {
		return strings.Join(w.bounds("geo.parcel_geometry", "r.feature_id::text", "", id), " ")
	}
	attrsBefore := w.attrRows(id)

	moved, err := w.moveGeometry(id, y2024, y2023, ptr(w.parcelEtag(parcelGeometry, id, y2025)))
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 2 || moved[0].GetFeatureId() != tu.RedrawnParcelEarlierFeature || !timeEq(moved[0].GetLegalValidTo(), &y2023) ||
		moved[1].GetFeatureId() != tu.ParcelFeatureID(tu.RedrawnParcel) || !timeEq(moved[1].GetLegalValidFrom(), &y2023) {
		t.Errorf("moved geometry = %v", moved)
	}
	checkEtagNames(t, "moved", etag.KindParcelGeometry, moved[1].GetEtag(), y2023)
	if got, want := features(), "[2020, 2023) 1109 [2023, ∞) 1009"; got != want {
		t.Errorf("geometry rows %s, want %s", got, want)
	}

	// A shape can't start before the parcel does.
	_, err = w.moveGeometry(id, y2020, y2019, nil)
	expectCode(t, "a shape before the parcel", err, connect.CodeFailedPrecondition, "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)")
	_, err = w.removeGeometry(id, y2020, parcelsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "removing the first shape's start", err, connect.CodeFailedPrecondition, "first shape")
	attrTag := w.parcelEtag(parcelAttributes, id, y2025)
	_, err = w.moveGeometry(id, y2023, y2022, &attrTag)
	expectCode(t, "an attribute etag", err, connect.CodeInvalidArgument, "another kind")

	g, err := w.removeGeometry(id, y2023, parcelsv1.Keep_KEEP_LATER, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g.GetFeatureId() != tu.ParcelFeatureID(tu.RedrawnParcel) || !timeEq(g.GetLegalValidFrom(), &y2020) || g.GetLegalValidTo() != nil {
		t.Errorf("merged geometry = %v", g)
	}
	if got, want := features(), "[2020, ∞) 1009"; got != want {
		t.Errorf("geometry rows %s, want %s", got, want)
	}
	if got := w.attrRows(id); got != attrsBefore {
		t.Errorf("geometry boundary corrections changed the attributes:\n%s\nwant\n%s", got, attrsBefore)
	}

	// After a retirement, the shape can't grow past the parcel's end.
	shaped := w.shapedParcel(tu.AddressID(3), "[2020-01-01,)")
	if _, err := w.retire(shaped, y2025, nil); err != nil {
		t.Fatal(err)
	}
	_, err = w.moveGeometry(shaped, y2025, y2026, nil)
	expectCode(t, "a shape past the parcel's end", err, connect.CodeFailedPrecondition, "[2025-01-01T00:00:00Z, 2026-01-01T00:00:00Z)")
	_, err = w.removeGeometry(shaped, y2025, parcelsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "un-ending the shape past the parcel's end", err, connect.CodeFailedPrecondition, "[2025-01-01T00:00:00Z, open)")
	// Shrinking it is fine.
	if _, err := w.moveGeometry(shaped, y2025, y2024, nil); err != nil {
		t.Fatal(err)
	}
	w.expectBounds("shape shrunk", "geo.parcel_geometry", shaped, "[2020, 2024)")
	// Once the parcel is open again, the shape can follow.
	if _, err := w.remove(shaped, y2025, parcelsv1.Keep_KEEP_UNSPECIFIED, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.removeGeometry(shaped, y2024, parcelsv1.Keep_KEEP_UNSPECIFIED, nil); err != nil {
		t.Fatal(err)
	}
	w.expectBounds("shape reopened", "geo.parcel_geometry", shaped, "[2020, ∞)")
}

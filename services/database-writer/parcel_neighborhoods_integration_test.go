//go:build integration

package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	neighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the assignment writes (docs/archive/neighborhood-writes/spec.md,
// acceptance criteria 5, 6, 7, 10, the etag cases of 12 and the first half
// of 11). Under definition 1, parcel 3 is in North Fixture from 2020, and
// parcel 10 in South Fixture over [2020, 2023), then North Fixture. Under
// definition 2, parcel 3 is in Fixture Ward A from 2020. Parcel 21 has no
// assignment, and its life starts in 2020. Parcel 20 is voided.

type assignmentWriter struct {
	t       *testing.T
	c       neighborhoodsv1connect.NeighborhoodsWriteServiceClient
	parcels parcelsv1connect.ParcelsWriteServiceClient
	pool    *pgxpool.Pool
}

func startAssignmentWriter(t *testing.T) assignmentWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return assignmentWriter{
		t:       t,
		c:       neighborhoodsv1connect.NewNeighborhoodsWriteServiceClient(http.DefaultClient, srv.URL),
		parcels: parcelsv1connect.NewParcelsWriteServiceClient(http.DefaultClient, srv.URL),
		pool:    pool,
	}
}

func jan1(year int) time.Time { return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC) }

func (w assignmentWriter) create(parcel int, nbhd string, from int) (*neighborhoodsv1.ParcelNeighborhood, error) {
	res, err := w.c.CreateParcelNeighborhood(context.Background(), withTrace(&neighborhoodsv1.CreateParcelNeighborhoodRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodId: nbhd, EffectiveFrom: timestamppb.New(jan1(from)),
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcelNeighborhood(), nil
}

func (w assignmentWriter) correct(parcel int, def, nbhd string, at int, tag *string) (*neighborhoodsv1.ParcelNeighborhood, error) {
	res, err := w.c.CorrectParcelNeighborhood(context.Background(), withTrace(&neighborhoodsv1.CorrectParcelNeighborhoodRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodDefinitionId: def, NeighborhoodId: nbhd,
		LegalAsOf: timestamppb.New(jan1(at).AddDate(0, 5, 0)), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcelNeighborhood(), nil
}

func (w assignmentWriter) change(parcel int, def, nbhd string, from int, tag *string) (*neighborhoodsv1.ParcelNeighborhood, error) {
	res, err := w.c.ChangeParcelNeighborhood(context.Background(), withTrace(&neighborhoodsv1.ChangeParcelNeighborhoodRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodDefinitionId: def, NeighborhoodId: nbhd,
		EffectiveFrom: timestamppb.New(jan1(from)), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcelNeighborhood(), nil
}

func (w assignmentWriter) delete(parcel int, def string, tag *string) error {
	_, err := w.c.DeleteParcelNeighborhood(context.Background(), withTrace(&neighborhoodsv1.DeleteParcelNeighborhoodRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodDefinitionId: def, Etag: tag,
	}))
	return err
}

// rows lists a parcel's assignment rows under a definition, as
// "neighborhood [from, to)" with years, 0 for open, and their trace IDs.
func (w assignmentWriter) rows(parcel int, def string) (rows, traces []string) {
	w.t.Helper()
	res, err := w.pool.Query(context.Background(), `
		SELECT n.name || ' [' || extract(year FROM lower(pn.legal_valid_range))::int || ', '
		       || coalesce(extract(year FROM upper(pn.legal_valid_range))::int, 0) || ')', pn.trace_id
		FROM core.parcel_neighborhoods pn
		JOIN core.parcels p ON p.parcel_id = pn.parcel_id
		JOIN core.neighborhood_definitions d ON d.neighborhood_definition_id = pn.neighborhood_definition_id
		JOIN core.neighborhoods n ON n.neighborhood_id = pn.neighborhood_id
		WHERE p.public_id = $1 AND d.public_id = $2
		ORDER BY lower(pn.legal_valid_range)`, tu.ParcelID(parcel), def)
	if err != nil {
		w.t.Fatal(err)
	}
	for res.Next() {
		var r, tr string
		if err := res.Scan(&r, &tr); err != nil {
			w.t.Fatal(err)
		}
		rows, traces = append(rows, r), append(traces, tr)
	}
	return rows, traces
}

func (w assignmentWriter) wantRows(label string, parcel int, def string, want ...string) {
	w.t.Helper()
	if got, _ := w.rows(parcel, def); !slices.Equal(got, want) {
		w.t.Errorf("%s: parcel %d's rows = %v, want %v", label, parcel, got, want)
	}
}

// historyCount is the number of history rows of a parcel under a definition.
func (w assignmentWriter) historyCount(parcel int, def string) int {
	w.t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM core.parcel_neighborhoods_history h
		JOIN core.parcels p ON p.parcel_id = h.parcel_id
		JOIN core.neighborhood_definitions d ON d.neighborhood_definition_id = h.neighborhood_definition_id
		WHERE p.public_id = $1 AND d.public_id = $2`, tu.ParcelID(parcel), def).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

var (
	northID  = tu.NeighborhoodID(tu.NorthNeighborhood)
	southID  = tu.NeighborhoodID(tu.SouthNeighborhood)
	unusedID = tu.NeighborhoodID(tu.UnusedNeighborhood)
	wardAID  = tu.NeighborhoodID(tu.WardANeighborhood)
)

// Criterion 5, and the first half of 11.
func TestCreateParcelNeighborhood(t *testing.T) {
	w := startAssignmentWriter(t)

	pn, err := w.create(tu.NoGeometryParcel, unusedID, 2021)
	if err != nil {
		t.Fatal(err)
	}
	if pn.GetParcelId() != tu.ParcelID(tu.NoGeometryParcel) || pn.GetNeighborhoodDefinitionId() != districtsID ||
		pn.GetNeighborhoodId() != unusedID || !pn.GetLegalValidFrom().AsTime().Equal(jan1(2021)) || pn.LegalValidTo != nil {
		t.Errorf("created %v; want parcel 21 in Unused Fixture under the districts from 2021, open", pn)
	}
	checkEtagNames(t, "created", etag.KindParcelNeighborhood, pn.GetEtag(), jan1(2021))
	if _, traces := w.rows(tu.NoGeometryParcel, districtsID); len(traces) != 1 || traces[0] != wantTraceID {
		t.Errorf("trace IDs %v, want %s", traces, wantTraceID)
	}
	w.wantRows("created", tu.NoGeometryParcel, districtsID, "Unused Fixture [2021, 0)")

	_, err = w.create(tu.NoGeometryParcel, northID, 2022)
	expectCode(t, "a second create", err, connect.CodeAlreadyExists, "ChangeParcelNeighborhood")
	_, err = w.create(tu.NoGeometryParcel, wardAID, 2019)
	expectCode(t, "from 2019, before the parcel's life", err, connect.CodeFailedPrecondition, "2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z")
	_, err = w.create(tu.VoidedParcel, wardAID, 2021)
	expectCode(t, "the voided parcel", err, connect.CodeNotFound)
	_, err = w.create(tu.NoGeometryParcel, tu.MissingID, 2021)
	expectCode(t, "an unknown neighborhood", err, connect.CodeInvalidArgument)
	w.wantRows("after the refusals", tu.NoGeometryParcel, wardsID)

	// Retiring the parcel at 2026 ends the row there (criterion 11).
	if _, err := w.parcels.RetireParcel(context.Background(), withTrace(&parcelsv1.RetireParcelRequest{
		ParcelId: tu.ParcelID(tu.NoGeometryParcel), EffectiveTo: timestamppb.New(jan1(2026)),
	})); err != nil {
		t.Fatal(err)
	}
	w.wantRows("after the parcel retired", tu.NoGeometryParcel, districtsID, "Unused Fixture [2021, 2026)")
}

// Criterion 6.
func TestCorrectParcelNeighborhood(t *testing.T) {
	w := startAssignmentWriter(t)
	p := tu.NeighborhoodHistoryParcel

	pn, err := w.correct(p, districtsID, unusedID, 2021, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pn.GetNeighborhoodId() != unusedID || !pn.GetLegalValidFrom().AsTime().Equal(jan1(2020)) || !pn.GetLegalValidTo().AsTime().Equal(jan1(2023)) {
		t.Errorf("corrected %v; want Unused Fixture over [2020, 2023)", pn)
	}
	w.wantRows("corrected", p, districtsID, "Unused Fixture [2020, 2023)", "North Fixture [2023, 0)")
	if n := w.historyCount(p, districtsID); n != 1 {
		t.Errorf("%d history rows; want the corrected row's old version", n)
	}

	_, err = w.correct(p, districtsID, wardAID, 2021, nil)
	expectCode(t, "to a neighborhood of the wards", err, connect.CodeInvalidArgument, wardsID)
	_, err = w.correct(p, tu.MissingID, northID, 2021, nil)
	expectCode(t, "an unknown definition", err, connect.CodeNotFound)
	_, err = w.correct(p, districtsID, northID, 2019, nil)
	expectCode(t, "no row at 2019", err, connect.CodeFailedPrecondition)
	w.wantRows("after the refusals", p, districtsID, "Unused Fixture [2020, 2023)", "North Fixture [2023, 0)")
}

// Criterion 7.
func TestChangeParcelNeighborhood(t *testing.T) {
	w := startAssignmentWriter(t)

	pn, err := w.change(3, districtsID, southID, 2024, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pn.GetNeighborhoodId() != southID || !pn.GetLegalValidFrom().AsTime().Equal(jan1(2024)) || pn.LegalValidTo != nil {
		t.Errorf("changed %v; want South Fixture from 2024, open", pn)
	}
	w.wantRows("changed", 3, districtsID, "North Fixture [2020, 2024)", "South Fixture [2024, 0)")
	w.wantRows("the wards", 3, wardsID, "Fixture Ward A [2020, 0)")

	_, err = w.change(3, districtsID, northID, 2024, nil)
	expectCode(t, "a change where a row starts", err, connect.CodeFailedPrecondition, "CorrectParcelNeighborhood")

	// A reopening change on parcel 6, whose ward row ended in 2023: up to no
	// later row, so open, and inside the parcel's life.
	if pn, err := w.change(tu.DatedWardParcel, wardsID, wardAID, 2024, nil); err != nil || pn.LegalValidTo != nil {
		t.Errorf("reopening: %v, %v", pn, err)
	}
	w.wantRows("reopened", tu.DatedWardParcel, wardsID, "Fixture Ward A [2020, 2023)", "Fixture Ward A [2024, 0)")
	_, err = w.change(tu.DatedWardParcel, wardsID, wardAID, 2019, nil)
	expectCode(t, "reopening before the parcel's life", err, connect.CodeFailedPrecondition, "outside the parcel's life")
}

// Criterion 10.
func TestDeleteParcelNeighborhood(t *testing.T) {
	w := startAssignmentWriter(t)
	p := tu.NeighborhoodHistoryParcel

	if err := w.delete(p, districtsID, nil); err != nil {
		t.Fatal(err)
	}
	w.wantRows("deleted", p, districtsID)
	if n := w.historyCount(p, districtsID); n != 2 {
		t.Errorf("%d history rows; want both deleted rows", n)
	}
	expectCode(t, "a repeat", w.delete(p, districtsID, nil), connect.CodeNotFound)
	expectCode(t, "an unknown definition", w.delete(p, tu.MissingID, nil), connect.CodeNotFound)
	w.wantRows("the wards untouched", 3, wardsID, "Fixture Ward A [2020, 0)")
}

// The etag cases of criterion 12.
func TestParcelNeighborhoodEtags(t *testing.T) {
	w := startAssignmentWriter(t)
	p := tu.NeighborhoodHistoryParcel

	parcelEtag := etag.Encode(etag.KindParcelAttributes, new(jan1(2020)), time.Now())
	_, err := w.correct(p, districtsID, northID, 2021, &parcelEtag)
	expectCode(t, "a parcel etag on a correction", err, connect.CodeInvalidArgument)
	expectCode(t, "a parcel etag on a delete", w.delete(p, districtsID, &parcelEtag), connect.CodeInvalidArgument)

	corrected, err := w.correct(p, districtsID, unusedID, 2021, nil)
	if err != nil {
		t.Fatal(err)
	}
	stale := etag.Encode(etag.KindParcelNeighborhood, new(jan1(2020)), time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	_, err = w.correct(p, districtsID, southID, 2021, &stale)
	expectCode(t, "a stale etag", err, connect.CodeAborted)

	// The 2020 row's etag, sent to a write at 2024, names the wrong row.
	_, err = w.correct(p, districtsID, southID, 2024, new(corrected.GetEtag()))
	expectCode(t, "another row's etag", err, connect.CodeFailedPrecondition)

	if _, err := w.correct(p, districtsID, southID, 2021, new(corrected.GetEtag())); err != nil {
		t.Errorf("the current etag: %v", err)
	}
	w.wantRows("after the etag cases", p, districtsID, "South Fixture [2020, 2023)", "North Fixture [2023, 0)")
}

func (w assignmentWriter) retire(parcel int, def string, to int, tag *string) (*neighborhoodsv1.ParcelNeighborhood, error) {
	res, err := w.c.RetireParcelNeighborhood(context.Background(), withTrace(&neighborhoodsv1.RetireParcelNeighborhoodRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodDefinitionId: def, EffectiveTo: timestamppb.New(jan1(to)), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcelNeighborhood(), nil
}

func (w assignmentWriter) move(parcel int, def string, boundary, to int, tag *string) ([]*neighborhoodsv1.ParcelNeighborhood, error) {
	res, err := w.c.MoveParcelNeighborhoodBoundary(context.Background(), withTrace(&neighborhoodsv1.MoveParcelNeighborhoodBoundaryRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodDefinitionId: def,
		Boundary: timestamppb.New(jan1(boundary)), MoveTo: timestamppb.New(jan1(to)), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcelNeighborhoods(), nil
}

func (w assignmentWriter) remove(parcel int, def string, boundary int, keep neighborhoodsv1.Keep, tag *string) (*neighborhoodsv1.ParcelNeighborhood, error) {
	res, err := w.c.RemoveParcelNeighborhoodBoundary(context.Background(), withTrace(&neighborhoodsv1.RemoveParcelNeighborhoodBoundaryRequest{
		ParcelId: tu.ParcelID(parcel), NeighborhoodDefinitionId: def,
		Boundary: timestamppb.New(jan1(boundary)), Keep: keep, Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParcelNeighborhood(), nil
}

// Criterion 8.
func TestRetireParcelNeighborhood(t *testing.T) {
	w := startAssignmentWriter(t)

	pn, err := w.retire(3, districtsID, 2025, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !pn.GetLegalValidFrom().AsTime().Equal(jan1(2020)) || !pn.GetLegalValidTo().AsTime().Equal(jan1(2025)) {
		t.Errorf("retired %v; want [2020, 2025)", pn)
	}
	checkEtagNames(t, "retired", etag.KindParcelNeighborhood, pn.GetEtag(), jan1(2020))
	w.wantRows("retired", 3, districtsID, "North Fixture [2020, 2025)")
	w.wantRows("the wards", 3, wardsID, "Fixture Ward A [2020, 0)")
	var at2025 int
	if err := w.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM core.parcel_neighborhoods pn JOIN core.parcels p USING (parcel_id)
		WHERE p.public_id = $1 AND pn.legal_valid_range @> '2025-06-01'::timestamptz`, tu.ParcelID(3)).Scan(&at2025); err != nil {
		t.Fatal(err)
	}
	if at2025 != 1 {
		t.Errorf("%d rows at 2025; want only the wards row", at2025)
	}
	if _, traces := w.rows(3, districtsID); traces[0] != wantTraceID {
		t.Errorf("trace ID %s, want %s", traces[0], wantTraceID)
	}
	if n := w.historyCount(3, districtsID); n != 1 {
		t.Errorf("%d history rows; want the open row's old version", n)
	}

	_, err = w.retire(3, districtsID, 2026, nil)
	expectCode(t, "retired again, after the end", err, connect.CodeFailedPrecondition, "already retired")
	_, err = w.retire(3, districtsID, 2020, nil)
	expectCode(t, "at the row's start", err, connect.CodeFailedPrecondition, "would be empty")
	_, err = w.retire(tu.NeighborhoodHistoryParcel, districtsID, 2021, nil)
	expectCode(t, "with a later row", err, connect.CodeFailedPrecondition, "a later row starts")
	_, err = w.retire(tu.VoidedParcel, districtsID, 2025, nil)
	expectCode(t, "the voided parcel", err, connect.CodeNotFound)

	// A change at 2026 reopens it.
	if _, err := w.change(3, districtsID, southID, 2026, nil); err != nil {
		t.Fatal(err)
	}
	w.wantRows("reopened", 3, districtsID, "North Fixture [2020, 2025)", "South Fixture [2026, 0)")
}

// Criterion 9.
func TestParcelNeighborhoodBoundaries(t *testing.T) {
	w := startAssignmentWriter(t)
	p := tu.NeighborhoodHistoryParcel

	moved, err := w.move(p, districtsID, 2023, 2022, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 2 || !moved[0].GetLegalValidTo().AsTime().Equal(jan1(2022)) || !moved[1].GetLegalValidFrom().AsTime().Equal(jan1(2022)) {
		t.Errorf("moved %v; want both rows meeting at 2022", moved)
	}
	w.wantRows("moved", p, districtsID, "South Fixture [2020, 2022)", "North Fixture [2022, 0)")

	_, err = w.remove(p, districtsID, 2022, neighborhoodsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "a merge without keep", err, connect.CodeInvalidArgument, "keep")
	kept, err := w.remove(p, districtsID, 2022, neighborhoodsv1.Keep_KEEP_LATER, nil)
	if err != nil {
		t.Fatal(err)
	}
	if kept.GetNeighborhoodId() != northID || !kept.GetLegalValidFrom().AsTime().Equal(jan1(2020)) || kept.LegalValidTo != nil {
		t.Errorf("kept %v; want North Fixture from 2020, open", kept)
	}
	w.wantRows("removed", p, districtsID, "North Fixture [2020, 0)")
	if _, traces := w.rows(p, districtsID); traces[0] != wantTraceID {
		t.Errorf("trace ID %s, want %s", traces[0], wantTraceID)
	}
	// Moved: both rows; removed: both again, the later one deleted.
	if n := w.historyCount(p, districtsID); n != 4 {
		t.Errorf("%d history rows; want 4", n)
	}
	_, err = w.remove(p, districtsID, 2020, neighborhoodsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "the first start", err, connect.CodeFailedPrecondition, "first start")
	_, err = w.move(p, districtsID, 2021, 2019, nil)
	expectCode(t, "no boundary at 2021", err, connect.CodeFailedPrecondition)

	// Parcel 21's life starts in 2020: a first start moved to 2019 would
	// gain time outside it.
	if _, err := w.create(tu.NoGeometryParcel, unusedID, 2021); err != nil {
		t.Fatal(err)
	}
	_, err = w.move(tu.NoGeometryParcel, districtsID, 2021, 2019, nil)
	expectCode(t, "a first start before the parcel's life", err, connect.CodeFailedPrecondition, "2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z")
	if _, err := w.move(tu.NoGeometryParcel, districtsID, 2021, 2020, nil); err != nil {
		t.Errorf("a first start moved to the parcel's start: %v", err)
	}

	// Once the parcel retires at 2026, removing the end the cascade set
	// would reopen the row past the parcel's life.
	if _, err := w.parcels.RetireParcel(context.Background(), withTrace(&parcelsv1.RetireParcelRequest{
		ParcelId: tu.ParcelID(tu.NoGeometryParcel), EffectiveTo: timestamppb.New(jan1(2026)),
	})); err != nil {
		t.Fatal(err)
	}
	_, err = w.remove(tu.NoGeometryParcel, districtsID, 2026, neighborhoodsv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "an end past the parcel's life", err, connect.CodeFailedPrecondition, "outside the parcel's life")
	_, err = w.move(tu.NoGeometryParcel, districtsID, 2026, 2027, nil)
	expectCode(t, "an end moved past the parcel's life", err, connect.CodeFailedPrecondition, "outside the parcel's life")
	if _, err := w.move(tu.NoGeometryParcel, districtsID, 2026, 2025, nil); err != nil {
		t.Errorf("an end moved earlier: %v", err)
	}
	w.wantRows("parcel 21", tu.NoGeometryParcel, districtsID, "Unused Fixture [2020, 2025)")
}

// The second half of criterion 11: a parcel retire trims its rows under
// every definition.
func TestParcelRetireTrimsEveryDefinition(t *testing.T) {
	w := startAssignmentWriter(t)
	if _, err := w.parcels.RetireParcel(context.Background(), withTrace(&parcelsv1.RetireParcelRequest{
		ParcelId: tu.ParcelID(tu.WardNorthParcel), EffectiveTo: timestamppb.New(jan1(2026)),
	})); err != nil {
		t.Fatal(err)
	}
	w.wantRows("the districts", tu.WardNorthParcel, districtsID, "North Fixture [2020, 2026)")
	// Neighborhood 5 shares its name with definition 1's North Fixture.
	w.wantRows("the wards", tu.WardNorthParcel, wardsID, "North Fixture [2020, 2026)")
}

// The rest of criterion 12: etags on retire, move and remove.
func TestParcelNeighborhoodBoundaryEtags(t *testing.T) {
	w := startAssignmentWriter(t)
	p := tu.NeighborhoodHistoryParcel

	parcelEtag := etag.Encode(etag.KindParcelAttributes, new(jan1(2020)), time.Now())
	stale := etag.Encode(etag.KindParcelNeighborhood, new(jan1(2023)), time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	_, err := w.retire(p, districtsID, 2025, &parcelEtag)
	expectCode(t, "a parcel etag on a retire", err, connect.CodeInvalidArgument)
	_, err = w.retire(p, districtsID, 2025, &stale)
	expectCode(t, "a stale etag on a retire", err, connect.CodeAborted)
	_, err = w.move(p, districtsID, 2023, 2022, &parcelEtag)
	expectCode(t, "a parcel etag on a move", err, connect.CodeInvalidArgument)
	_, err = w.move(p, districtsID, 2023, 2022, &stale)
	expectCode(t, "a stale etag on a move", err, connect.CodeAborted)
	_, err = w.remove(p, districtsID, 2023, neighborhoodsv1.Keep_KEEP_LATER, &stale)
	expectCode(t, "a stale etag on a remove", err, connect.CodeAborted)

	// The later row's etag names the wrong row for a remove keeping the
	// earlier one.
	moved, err := w.move(p, districtsID, 2023, 2022, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.remove(p, districtsID, 2022, neighborhoodsv1.Keep_KEEP_EARLIER, new(moved[1].GetEtag()))
	expectCode(t, "another row's etag on a remove", err, connect.CodeFailedPrecondition)
	if _, err := w.remove(p, districtsID, 2022, neighborhoodsv1.Keep_KEEP_EARLIER, new(moved[0].GetEtag())); err != nil {
		t.Errorf("the kept row's etag: %v", err)
	}
	w.wantRows("after the etag cases", p, districtsID, "South Fixture [2020, 0)")
}

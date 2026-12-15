//go:build integration

package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	neighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the neighborhood and definition writes
// (docs/archive/neighborhood-writes/spec.md, acceptance criteria 1-4), on the
// fixtures: definition 1 'Fixture districts' with North (1), South (2) and
// Unused (4) Fixture; definition 2 'Fixture wards' with Fixture Ward A (3)
// and its own North Fixture (5).

var (
	districtsID = tu.NeighborhoodDefinitionID(tu.DistrictDefinition)
	wardsID     = tu.NeighborhoodDefinitionID(tu.WardDefinition)
)

type neighborhoodWriter struct {
	t    *testing.T
	c    neighborhoodsv1connect.NeighborhoodsWriteServiceClient
	pool *pgxpool.Pool
}

func startNeighborhoodWriter(t *testing.T) neighborhoodWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return neighborhoodWriter{
		t:    t,
		c:    neighborhoodsv1connect.NewNeighborhoodsWriteServiceClient(http.DefaultClient, srv.URL),
		pool: pool,
	}
}

func (w neighborhoodWriter) create(def, name string, legacyID *string) (*neighborhoodsv1.Neighborhood, error) {
	res, err := w.c.CreateNeighborhood(context.Background(), withTrace(&neighborhoodsv1.CreateNeighborhoodRequest{
		NeighborhoodDefinitionId: def, Fields: &neighborhoodsv1.NeighborhoodFields{Name: &name}, LegacyId: legacyID,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetNeighborhood(), nil
}

func (w neighborhoodWriter) correct(id, name string, etag *string) (*neighborhoodsv1.Neighborhood, error) {
	res, err := w.c.CorrectNeighborhood(context.Background(), withTrace(&neighborhoodsv1.CorrectNeighborhoodRequest{
		NeighborhoodId: id, Fields: &neighborhoodsv1.NeighborhoodFields{Name: &name}, UpdateMask: mask("name"), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetNeighborhood(), nil
}

func (w neighborhoodWriter) delete(id string, etag *string) error {
	_, err := w.c.DeleteNeighborhood(context.Background(), withTrace(&neighborhoodsv1.DeleteNeighborhoodRequest{NeighborhoodId: id, Etag: etag}))
	return err
}

func (w neighborhoodWriter) createDefinition(name string) (*neighborhoodsv1.NeighborhoodDefinition, error) {
	res, err := w.c.CreateNeighborhoodDefinition(context.Background(), withTrace(&neighborhoodsv1.CreateNeighborhoodDefinitionRequest{
		Fields: &neighborhoodsv1.NeighborhoodDefinitionFields{Name: &name},
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetNeighborhoodDefinition(), nil
}

func (w neighborhoodWriter) correctDefinition(id, name string, etag *string) (*neighborhoodsv1.NeighborhoodDefinition, error) {
	res, err := w.c.CorrectNeighborhoodDefinition(context.Background(), withTrace(&neighborhoodsv1.CorrectNeighborhoodDefinitionRequest{
		NeighborhoodDefinitionId: id, Fields: &neighborhoodsv1.NeighborhoodDefinitionFields{Name: &name}, UpdateMask: mask("name"), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetNeighborhoodDefinition(), nil
}

func (w neighborhoodWriter) deleteDefinition(id string) error {
	_, err := w.c.DeleteNeighborhoodDefinition(context.Background(), withTrace(&neighborhoodsv1.DeleteNeighborhoodDefinitionRequest{NeighborhoodDefinitionId: id}))
	return err
}

type nbhdRow struct {
	name, definitionID, traceID string
	legacyID                    *string
	version                     time.Time
}

// row returns a neighborhood's stored row, or ok false when there is none.
func (w neighborhoodWriter) row(id string) (r nbhdRow, ok bool) {
	w.t.Helper()
	err := w.pool.QueryRow(context.Background(), `
		SELECT n.name, d.public_id::text, n.trace_id, n.legacy_id, n.system_updated_at
		FROM core.neighborhoods n
		JOIN core.neighborhood_definitions d ON d.neighborhood_definition_id = n.neighborhood_definition_id
		WHERE n.public_id = $1`, id).Scan(&r.name, &r.definitionID, &r.traceID, &r.legacyID, &r.version)
	return r, err == nil
}

// history lists a table's history names for the row with public ID id,
// oldest first, with their trace IDs.
func (w neighborhoodWriter) history(table, id string) []string {
	w.t.Helper()
	rows, err := w.pool.Query(context.Background(), `
		SELECT name || ' ' || trace_id FROM `+table+`_history WHERE public_id = $1 ORDER BY lower(system_valid_range)`, id)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// state is every neighborhood and definition row, to check that a rejected
// write changed nothing.
func (w neighborhoodWriter) state() string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT coalesce((SELECT string_agg(concat_ws('|', public_id, name, neighborhood_definition_id, legacy_id, system_updated_at), ';' ORDER BY public_id) FROM core.neighborhoods), '')
		    || '#' || coalesce((SELECT string_agg(concat_ws('|', public_id, name, legacy_id, system_updated_at), ';' ORDER BY public_id) FROM core.neighborhood_definitions), '')`).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// Criterion 1.
func TestCreateNeighborhood(t *testing.T) {
	w := startNeighborhoodWriter(t)

	east, err := w.create(districtsID, "East Fixture", new("N-EAST"))
	if err != nil {
		t.Fatal(err)
	}
	r, ok := w.row(east.GetId())
	if !ok || east.GetName() != "East Fixture" || east.GetNeighborhoodDefinitionId() != districtsID ||
		r.definitionID != districtsID || r.traceID != wantTraceID || r.legacyID == nil || *r.legacyID != "N-EAST" {
		t.Errorf("created %v, stored %+v; want East Fixture in the districts, trace %s, legacy N-EAST", east, r, wantTraceID)
	}
	if want := etag.EncodeVersion(etag.KindNeighborhood, r.version); east.GetEtag() != want {
		t.Errorf("etag %q, want the reader's %q", east.GetEtag(), want)
	}

	before := w.state()
	_, err = w.create(districtsID, "  north fixture ", nil)
	expectCode(t, "a name like the districts' North", err, connect.CodeAlreadyExists, tu.NeighborhoodID(tu.NorthNeighborhood), "North Fixture")
	if after := w.state(); after != before {
		t.Errorf("a refused create changed rows")
	}

	if south, err := w.create(wardsID, "South Fixture", nil); err != nil || south.GetNeighborhoodDefinitionId() != wardsID {
		t.Errorf("South Fixture in the wards: %v, %v", south, err)
	}
	if west, err := w.create(districtsID, " West Fixture\t", nil); err != nil || west.GetName() != "West Fixture" {
		t.Errorf("a padded name: %v, %v; want it trimmed", west, err)
	}

	_, err = w.create(districtsID, "   ", nil)
	expectCode(t, "a name of spaces", err, connect.CodeInvalidArgument)
	_, err = w.create(tu.MissingID, "Nowhere", nil)
	expectCode(t, "an unknown definition", err, connect.CodeInvalidArgument, tu.MissingID)
	_, err = w.create(wardsID, "Elsewhere", new("N-EAST"))
	expectCode(t, "a repeated legacy_id", err, connect.CodeAlreadyExists, "legacy_id")
}

// Criterion 2.
func TestCorrectNeighborhood(t *testing.T) {
	w := startNeighborhoodWriter(t)
	north := tu.NeighborhoodID(tu.NorthNeighborhood)
	stale := etag.EncodeVersion(etag.KindNeighborhood, mustRow(t, w, north).version)

	n, err := w.correct(north, "NORTH FIXTURE", nil)
	if err != nil || n.GetName() != "NORTH FIXTURE" || n.GetNeighborhoodDefinitionId() != districtsID {
		t.Fatalf("a change of case: %v, %v", n, err)
	}
	if r := mustRow(t, w, north); r.traceID != wantTraceID || n.GetEtag() != etag.EncodeVersion(etag.KindNeighborhood, r.version) {
		t.Errorf("stored %+v, returned etag %q", r, n.GetEtag())
	}
	if h := w.history("core.neighborhoods", north); len(h) != 1 || h[0] != "North Fixture fixture" {
		t.Errorf("history %v; want the old row once", h)
	}

	_, err = w.correct(north, "south fixture", nil)
	expectCode(t, "to the districts' South", err, connect.CodeAlreadyExists, tu.NeighborhoodID(tu.SouthNeighborhood))
	if n, err := w.correct(north, "Fixture Ward A", nil); err != nil || n.GetName() != "Fixture Ward A" {
		t.Errorf("to a name only the wards use: %v, %v", n, err)
	}

	before := w.state()
	_, err = w.correct(north, "North again", &stale)
	expectCode(t, "a stale etag", err, connect.CodeAborted)
	defEtag := etag.EncodeVersion(etag.KindNeighborhoodDefinition, time.Now())
	_, err = w.correct(north, "North again", &defEtag)
	expectCode(t, "a definition etag", err, connect.CodeInvalidArgument)
	if after := w.state(); after != before {
		t.Errorf("a refused correction changed rows")
	}
	_, err = w.correct(tu.MissingID, "Nowhere", nil)
	expectCode(t, "an unknown neighborhood", err, connect.CodeNotFound)
}

func mustRow(t *testing.T, w neighborhoodWriter, id string) nbhdRow {
	t.Helper()
	r, ok := w.row(id)
	if !ok {
		t.Fatalf("neighborhood %s not found", id)
	}
	return r
}

// Criterion 3.
func TestDeleteNeighborhood(t *testing.T) {
	w := startNeighborhoodWriter(t)
	ctx := context.Background()

	err := w.delete(tu.NeighborhoodID(tu.NorthNeighborhood), nil)
	expectCode(t, "the districts' North, in use", err, connect.CodeFailedPrecondition, tu.ParcelID(1))

	unused := tu.NeighborhoodID(tu.UnusedNeighborhood)
	if err := w.delete(unused, nil); err != nil {
		t.Fatalf("Unused Fixture: %v", err)
	}
	if _, ok := w.row(unused); ok {
		t.Error("Unused Fixture is still there")
	}
	if h := w.history("core.neighborhoods", unused); len(h) != 1 {
		t.Errorf("history %v; want the deleted row", h)
	}
	expectCode(t, "a repeat", w.delete(unused, nil), connect.CodeNotFound)

	// A neighborhood only an old assignment row refers to: parcel 12, with
	// no ward, is assigned to it, then that row is corrected to Ward A.
	east, err := w.create(wardsID, "East Ward", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(ctx, `
		INSERT INTO core.parcel_neighborhoods (parcel_id, neighborhood_id, neighborhood_definition_id, legal_valid_range, trace_id)
		SELECT p.parcel_id, n.neighborhood_id, n.neighborhood_definition_id, tstzrange('2020-01-01', NULL), 'test'
		FROM core.parcels p, core.neighborhoods n WHERE p.public_id = $1 AND n.public_id = $2`,
		tu.ParcelID(12), east.GetId()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(ctx, `
		UPDATE core.parcel_neighborhoods pn SET neighborhood_id = (SELECT neighborhood_id FROM core.neighborhoods WHERE public_id = $2)
		FROM core.parcels p WHERE p.parcel_id = pn.parcel_id AND p.public_id = $1 AND pn.trace_id = 'test'`,
		tu.ParcelID(12), tu.NeighborhoodID(tu.WardANeighborhood)); err != nil {
		t.Fatal(err)
	}
	// Only history refers to it now, so it's deleted, and its own history
	// keeps it for the old assignment to find.
	if err := w.delete(east.GetId(), nil); err != nil {
		t.Fatalf("a neighborhood only an old assignment refers to: %v", err)
	}
	if h := w.history("core.neighborhoods", east.GetId()); len(h) != 1 || h[0] != "East Ward "+wantTraceID {
		t.Errorf("history %v; want the deleted East Ward", h)
	}
}

// Criterion 4.
func TestNeighborhoodDefinitionWrites(t *testing.T) {
	w := startNeighborhoodWriter(t)

	zones, err := w.createDefinition("Fixture school zones")
	if err != nil {
		t.Fatal(err)
	}
	var traceID string
	var version time.Time
	if err := w.pool.QueryRow(context.Background(), `
		SELECT trace_id, system_updated_at FROM core.neighborhood_definitions WHERE public_id = $1`, zones.GetId()).Scan(&traceID, &version); err != nil {
		t.Fatal(err)
	}
	if traceID != wantTraceID || zones.GetEtag() != etag.EncodeVersion(etag.KindNeighborhoodDefinition, version) {
		t.Errorf("created %v with trace %s", zones, traceID)
	}
	_, err = w.createDefinition("fixture districts")
	expectCode(t, "a name like the districts'", err, connect.CodeAlreadyExists, districtsID)

	stale := zones.GetEtag()
	if d, err := w.correctDefinition(zones.GetId(), "Fixture School Zones", &stale); err != nil || d.GetName() != "Fixture School Zones" {
		t.Errorf("a change of case: %v, %v", d, err)
	}
	if h := w.history("core.neighborhood_definitions", zones.GetId()); len(h) != 1 || h[0] != "Fixture school zones "+wantTraceID {
		t.Errorf("history %v; want the old row once", h)
	}
	_, err = w.correctDefinition(zones.GetId(), "Fixture zones", &stale)
	expectCode(t, "a stale etag", err, connect.CodeAborted)
	nbhdEtag := etag.EncodeVersion(etag.KindNeighborhood, time.Now())
	_, err = w.correctDefinition(zones.GetId(), "Fixture zones", &nbhdEtag)
	expectCode(t, "a neighborhood etag", err, connect.CodeInvalidArgument)

	err = w.deleteDefinition(districtsID)
	expectCode(t, "the districts, with neighborhoods", err, connect.CodeFailedPrecondition, tu.NeighborhoodID(tu.NorthNeighborhood))
	if err := w.deleteDefinition(zones.GetId()); err != nil {
		t.Errorf("the new definition, with none: %v", err)
	}
	expectCode(t, "a repeat", w.deleteDefinition(zones.GetId()), connect.CodeNotFound)
}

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
	affordancesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1/affordancesv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the affordance type writes (docs/archive/affordance-type-writes/spec.md,
// acceptance criteria 1-7), on the fixture types Base zoning (1, requires a
// zoning) and Overlay (2). Parcels 1-20 have a Base zoning affordance with a
// zoning; nothing has Overlay.

var (
	baseZoningID = tu.FixtureID(tu.AffordanceTypePrefix, 1)
	overlayID    = tu.FixtureID(tu.AffordanceTypePrefix, 2)
)

type affordanceTypeWriter struct {
	t    *testing.T
	c    affordancesv1connect.AffordancesWriteServiceClient
	pool *pgxpool.Pool
}

func startAffordanceTypeWriter(t *testing.T) affordanceTypeWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return affordanceTypeWriter{
		t:    t,
		c:    affordancesv1connect.NewAffordancesWriteServiceClient(http.DefaultClient, srv.URL),
		pool: pool,
	}
}

func atFields(name string) *affordancesv1.AffordanceTypeFields {
	return &affordancesv1.AffordanceTypeFields{Name: &name}
}

func (w affordanceTypeWriter) create(f *affordancesv1.AffordanceTypeFields, legacyID *string) (*affordancesv1.AffordanceType, error) {
	res, err := w.c.CreateAffordanceType(context.Background(), withTrace(&affordancesv1.CreateAffordanceTypeRequest{Fields: f, LegacyId: legacyID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAffordanceType(), nil
}

func (w affordanceTypeWriter) mustCreate(f *affordancesv1.AffordanceTypeFields) *affordancesv1.AffordanceType {
	w.t.Helper()
	at, err := w.create(f, nil)
	if err != nil {
		w.t.Fatalf("create %q: %v", f.GetName(), err)
	}
	return at
}

func (w affordanceTypeWriter) correct(id string, f *affordancesv1.AffordanceTypeFields, etag *string, paths ...string) (*affordancesv1.AffordanceType, error) {
	res, err := w.c.CorrectAffordanceType(context.Background(), withTrace(&affordancesv1.CorrectAffordanceTypeRequest{
		AffordanceTypeId: id, Fields: f, UpdateMask: mask(paths...), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAffordanceType(), nil
}

func (w affordanceTypeWriter) delete(id string, etag *string) error {
	_, err := w.c.DeleteAffordanceType(context.Background(), withTrace(&affordancesv1.DeleteAffordanceTypeRequest{AffordanceTypeId: id, Etag: etag}))
	return err
}

// read returns an affordance type as the reader's query builds it, or nil.
func (w affordanceTypeWriter) read(id string) *affordancesv1.AffordanceType {
	w.t.Helper()
	ctx := context.Background()
	var n int64
	if err := w.pool.QueryRow(ctx, `SELECT affordance_type_id FROM core.affordance_types WHERE public_id = $1`, id).Scan(&n); err != nil {
		return nil
	}
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	at, err := readAffordanceType(ctx, tx, n)
	if err != nil {
		w.t.Fatal(err)
	}
	return at
}

type atRow struct {
	name, traceID               string
	code, description, legacyID *string
	requiresZoning              bool
	version                     time.Time
}

func (w affordanceTypeWriter) row(id string) atRow {
	w.t.Helper()
	var r atRow
	if err := w.pool.QueryRow(context.Background(), `
		SELECT name, trace_id, code, description, legacy_id, requires_zoning, system_updated_at
		FROM core.affordance_types WHERE public_id = $1`, id).Scan(
		&r.name, &r.traceID, &r.code, &r.description, &r.legacyID, &r.requiresZoning, &r.version); err != nil {
		w.t.Fatalf("affordance type %s: %v", id, err)
	}
	return r
}

// state is every affordance type row, to check that a rejected write changed
// nothing.
func (w affordanceTypeWriter) state() string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(concat_ws('|', public_id, name, code, description, legacy_id, requires_zoning, system_updated_at), ';' ORDER BY public_id), '')
		FROM core.affordance_types`).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// addZoninglessAffordance gives a fixture parcel an affordance of a type,
// with no zoning, by SQL: no affordance write API exists yet.
func (w affordanceTypeWriter) addZoninglessAffordance(parcel int, typeID string) {
	w.t.Helper()
	if _, err := w.pool.Exec(context.Background(), `
		INSERT INTO core.parcel_affordances (parcel_id, affordance_type_id, legal_valid_range, trace_id)
		SELECT p.parcel_id, t.affordance_type_id, tstzrange('2020-01-01', NULL), 'test'
		FROM core.parcels p, core.affordance_types t
		WHERE p.public_id = $1 AND t.public_id = $2`, tu.ParcelID(parcel), typeID); err != nil {
		w.t.Fatal(err)
	}
}

// Criteria 1 and 7.
func TestCreateAffordanceType(t *testing.T) {
	w := startAffordanceTypeWriter(t)

	at := w.mustCreate(&affordancesv1.AffordanceTypeFields{Name: new("Variance"), Code: new("VAR")})
	if at.GetId() == "" || at.GetName() != "Variance" || at.GetCode() != "VAR" || at.GetDescription() != "" || at.GetRequiresZoning() {
		t.Errorf("created %v; want Variance VAR with an ID, not requiring a zoning", at)
	}
	if _, err := etag.DecodeVersion(etag.KindAffordanceType, at.GetEtag()); err != nil {
		t.Errorf("etag %q: %v", at.GetEtag(), err)
	}
	if got := w.read(at.GetId()); got == nil || got.GetEtag() != at.GetEtag() {
		t.Errorf("read back %v; want %v", got, at)
	}
	if r := w.row(at.GetId()); r.traceID != wantTraceID || r.description != nil || r.legacyID != nil || r.requiresZoning {
		t.Errorf("stored %+v; want trace %s, no description or legacy_id, requires_zoning false", r, wantTraceID)
	}
	if bare := w.mustCreate(atFields("Easement")); bare.GetCode() != "" || bare.GetDescription() != "" {
		t.Errorf("a type with only a name read back as %v", bare)
	}
	yes := true
	if pd := w.mustCreate(&affordancesv1.AffordanceTypeFields{Name: new("Planned development"), RequiresZoning: &yes}); !pd.GetRequiresZoning() {
		t.Errorf("created %v; want requires_zoning", pd)
	}
}

// Criterion 2.
func TestAffordanceTypeNames(t *testing.T) {
	w := startAffordanceTypeWriter(t)

	before := w.state()
	for _, name := range []string{"base ZONING", " Base zoning ", "Base zoning "} {
		_, err := w.create(atFields(name), nil)
		expectCode(t, "create "+name, err, connect.CodeAlreadyExists, baseZoningID, `"Base zoning"`)
	}
	for what, f := range map[string]*affordancesv1.AffordanceTypeFields{
		"a name of only spaces": atFields("   "),
		"no name":               {Code: new("X1")},
		"an empty code":         {Name: new("Variance"), Code: new("")},
	} {
		_, err := w.create(f, nil)
		expectCode(t, what, err, connect.CodeInvalidArgument)
	}
	if after := w.state(); after != before {
		t.Errorf("rejected creates changed the rows:\n%s\n%s", before, after)
	}

	if at, err := w.create(atFields("Base zoning."), nil); err != nil || at.GetName() != "Base zoning." {
		t.Errorf("create a name differing by punctuation: %v, %v", at, err)
	}
	if at := w.mustCreate(atFields("  Easement\t")); at.GetName() != "Easement" {
		t.Errorf("stored %q; want it trimmed to \"Easement\"", at.GetName())
	}
	if _, err := w.create(atFields("Variance"), new("AT-7")); err != nil {
		t.Fatal(err)
	}
	_, err := w.create(atFields("Deed restriction"), new("AT-7"))
	expectCode(t, "a repeated legacy_id", err, connect.CodeAlreadyExists, "legacy_id")
}

// Criteria 3 and 7.
func TestCorrectAffordanceType(t *testing.T) {
	w := startAffordanceTypeWriter(t)
	before := w.read(overlayID)
	beforeRow := w.row(overlayID)

	at, err := w.correct(overlayID, atFields("Historic overlay"), nil, "name")
	if err != nil || at.GetName() != "Historic overlay" {
		t.Fatalf("rename Overlay: %v, %v", at, err)
	}
	if read := w.read(overlayID); read.GetName() != "Historic overlay" || read.GetEtag() == before.GetEtag() {
		t.Errorf("read back %v; want the new name with a new etag", read)
	}
	if r := w.row(overlayID); r.traceID != wantTraceID || !r.version.After(beforeRow.version) {
		t.Errorf("after a correction: trace %q, version %v (was %v)", r.traceID, r.version, beforeRow.version)
	}

	_, err = w.correct(overlayID, atFields("BASE ZONING"), nil, "name")
	expectCode(t, "take Base zoning's name", err, connect.CodeAlreadyExists, baseZoningID)

	if _, err := w.correct(overlayID, &affordancesv1.AffordanceTypeFields{Code: new("OV"), Description: new("An overlay")}, nil, "code", "description"); err != nil {
		t.Fatal(err)
	}
	at, err = w.correct(overlayID, &affordancesv1.AffordanceTypeFields{}, nil, "code", "description")
	if err != nil || at.GetCode() != "" || at.GetDescription() != "" {
		t.Errorf("clear code and description: %v, %v", at, err)
	}
	if r := w.row(overlayID); r.code != nil || r.description != nil {
		t.Errorf("stored %+v; want code and description null", r)
	}

	state := w.state()
	for what, paths := range map[string][]string{
		"name masked but unset":            {"name"},
		"requires_zoning masked but unset": {"requires_zoning"},
		"an unknown path":                  {"legacy_id"},
		"a land use path":                  {"land_use_type_id"},
		"a repeated path":                  {"code", "code"},
		"no paths":                         nil,
	} {
		_, err := w.correct(overlayID, &affordancesv1.AffordanceTypeFields{Code: new("X")}, nil, paths...)
		expectCode(t, what, err, connect.CodeInvalidArgument)
	}
	_, err = w.correct(tu.FixtureID(tu.AffordanceTypePrefix, 99), atFields("Nowhere"), nil, "name")
	expectCode(t, "an unknown type", err, connect.CodeNotFound)
	if got := w.state(); got != state {
		t.Errorf("rejected corrections changed the rows")
	}
}

// Criterion 4: requires_zoning can be set only while every affordance of
// the type has a zoning.
func TestAffordanceTypeRequiresZoning(t *testing.T) {
	w := startAffordanceTypeWriter(t)
	yes, no := true, false
	set := func(id string, v *bool) (*affordancesv1.AffordanceType, error) {
		return w.correct(id, &affordancesv1.AffordanceTypeFields{RequiresZoning: v}, nil, "requires_zoning")
	}

	w.addZoninglessAffordance(3, overlayID)
	state := w.state()
	_, err := set(overlayID, &yes)
	expectCode(t, "mark Overlay with a zoning-less affordance", err, connect.CodeFailedPrecondition,
		"parcel affordance without a zoning", tu.ParcelID(3))
	if got := w.state(); got != state {
		t.Errorf("the refused correction changed the rows")
	}

	// With the affordance zoned, it succeeds. Parcel 3's Base zoning
	// affordance has zoning 1, so the overlay takes zoning 2
	// (no_overlapping_zoning_affordance).
	if _, err := w.pool.Exec(context.Background(), `
		UPDATE core.parcel_affordances pa SET zoning_id = (SELECT zoning_id FROM core.zoning WHERE public_id = $1), trace_id = 'test'
		FROM core.affordance_types t WHERE t.affordance_type_id = pa.affordance_type_id AND t.public_id = $2`,
		tu.FixtureID(tu.ZoningPrefix, 2), overlayID); err != nil {
		t.Fatal(err)
	}
	if at, err := set(overlayID, &yes); err != nil || !at.GetRequiresZoning() {
		t.Fatalf("mark Overlay with every affordance zoned: %v, %v", at, err)
	}
	if at, err := set(overlayID, &yes); err != nil || !at.GetRequiresZoning() {
		t.Errorf("mark it again: %v, %v", at, err)
	}

	// Turning it off always succeeds, even for type 1.
	if at, err := set(baseZoningID, &no); err != nil || at.GetRequiresZoning() {
		t.Errorf("unmark Base zoning: %v, %v", at, err)
	}
}

// Criterion 5.
func TestAffordanceTypeEtagChecks(t *testing.T) {
	w := startAffordanceTypeWriter(t)
	at := w.mustCreate(atFields("Variance"))
	stale := at.GetEtag()

	if _, err := w.correct(at.GetId(), &affordancesv1.AffordanceTypeFields{Code: new("V1")}, &stale, "code"); err != nil {
		t.Fatalf("correct with a current etag: %v", err)
	}
	state := w.state()
	_, err := w.correct(at.GetId(), &affordancesv1.AffordanceTypeFields{Code: new("V2")}, &stale, "code")
	expectCode(t, "correct with a stale etag", err, connect.CodeAborted)
	expectCode(t, "delete with a stale etag", w.delete(at.GetId(), &stale), connect.CodeAborted)

	landUseTypeEtag := etag.EncodeVersion(etag.KindLandUseType, time.Now())
	_, err = w.correct(at.GetId(), &affordancesv1.AffordanceTypeFields{Code: new("V2")}, &landUseTypeEtag, "code")
	expectCode(t, "a land use type's etag", err, connect.CodeInvalidArgument)
	if got := w.state(); got != state {
		t.Errorf("rejected writes changed the rows")
	}

	if _, err := w.correct(at.GetId(), &affordancesv1.AffordanceTypeFields{Code: new("V2")}, nil, "code"); err != nil {
		t.Errorf("correct without an etag: %v", err)
	}
}

// Criterion 6: deletes are refused while a parcel affordance, current or
// old, has the type.
func TestDeleteAffordanceType(t *testing.T) {
	w := startAffordanceTypeWriter(t)
	ctx := context.Background()

	// Twenty parcels have Base zoning, so the error names ten "and more".
	err := w.delete(baseZoningID, nil)
	expectCode(t, "delete Base zoning", err, connect.CodeFailedPrecondition, "parcel affordance on parcel", tu.ParcelPrefix, "and more")

	// Give parcel 5's affordance a new type and move it back, so the history
	// trigger records an old version with that type and only a history row
	// refers to it.
	temp := w.mustCreate(atFields("Temporary"))
	for _, typeID := range []string{temp.GetId(), baseZoningID} {
		if _, err := w.pool.Exec(ctx, `
			UPDATE core.parcel_affordances
			SET affordance_type_id = (SELECT affordance_type_id FROM core.affordance_types WHERE public_id = $1),
			    trace_id = 'test'
			WHERE public_id = $2`, typeID, tu.FixtureID("42000000", 5)); err != nil {
			t.Fatal(err)
		}
	}
	err = w.delete(temp.GetId(), nil)
	expectCode(t, "delete a type only history refers to", err, connect.CodeFailedPrecondition,
		"old version of parcel affordance", tu.ParcelID(5))

	unused := w.mustCreate(atFields("Unused"))
	if err := w.delete(unused.GetId(), new(unused.GetEtag())); err != nil {
		t.Fatalf("delete an unused type: %v", err)
	}
	if w.read(unused.GetId()) != nil {
		t.Error("the deleted type is still there")
	}
	expectCode(t, "a repeated delete", w.delete(unused.GetId(), nil), connect.CodeNotFound)

	// Type 1 isn't special: once nothing refers to it, it deletes. History
	// rows can't be removed, so this uses a database with no fixtures, where
	// the first type created gets ID 1.
	pool := tu.EmptyDatabase(t).Pool(t)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	files, err := tu.MigrationFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := tu.ExecFiles(ctx, conn.Conn(), files...); err != nil {
		t.Fatal(err)
	}
	conn.Release()
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	fresh := affordanceTypeWriter{t: t, c: affordancesv1connect.NewAffordancesWriteServiceClient(http.DefaultClient, srv.URL), pool: pool}
	first := fresh.mustCreate(atFields("Base zoning"))
	var n int64
	if err := pool.QueryRow(ctx, `SELECT affordance_type_id FROM core.affordance_types WHERE public_id = $1`, first.GetId()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the first type has ID %d (%v); want 1", n, err)
	}
	if err := fresh.delete(first.GetId(), nil); err != nil {
		t.Errorf("delete type 1 with nothing referring to it: %v", err)
	}
}

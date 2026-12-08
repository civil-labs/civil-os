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
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	landusesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1/landusesv1connect"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the land use writes (docs/archive/land-use-writes/spec.md, acceptance
// criteria 1-9), on the fixture types Residential (1), Commercial (2) and
// Vacant (3), and land uses Single family (1), Retail (2) and Vacant lot (3),
// each of the type with its number. Fixture parcel n has land use
// ((n-1) % 3) + 1.

var (
	singleFamilyID = tu.FixtureID(tu.LandUsePrefix, 1)
	retailID       = tu.FixtureID(tu.LandUsePrefix, 2)
	residentialID  = tu.FixtureID(tu.LandUseTypePrefix, 1)
	commercialID   = tu.FixtureID(tu.LandUseTypePrefix, 2)
)

type landUseWriter struct {
	t       *testing.T
	c       landusesv1connect.LandUsesWriteServiceClient
	parcels parcelsv1connect.ParcelsWriteServiceClient
	pool    *pgxpool.Pool
}

func startLandUseWriter(t *testing.T) landUseWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return landUseWriter{
		t:       t,
		c:       landusesv1connect.NewLandUsesWriteServiceClient(http.DefaultClient, srv.URL),
		parcels: parcelsv1connect.NewParcelsWriteServiceClient(http.DefaultClient, srv.URL),
		pool:    pool,
	}
}

func luFields(name string) *landusesv1.LandUseFields {
	return &landusesv1.LandUseFields{Name: &name}
}

func (w landUseWriter) create(f *landusesv1.LandUseFields, legacyID *string) (*landusesv1.LandUse, error) {
	res, err := w.c.CreateLandUse(context.Background(), withTrace(&landusesv1.CreateLandUseRequest{Fields: f, LegacyId: legacyID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetLandUse(), nil
}

func (w landUseWriter) mustCreate(f *landusesv1.LandUseFields) *landusesv1.LandUse {
	w.t.Helper()
	lu, err := w.create(f, nil)
	if err != nil {
		w.t.Fatalf("create %q: %v", f.GetName(), err)
	}
	return lu
}

func (w landUseWriter) correct(id string, f *landusesv1.LandUseFields, etag *string, paths ...string) (*landusesv1.LandUse, error) {
	res, err := w.c.CorrectLandUse(context.Background(), withTrace(&landusesv1.CorrectLandUseRequest{
		LandUseId: id, Fields: f, UpdateMask: mask(paths...), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetLandUse(), nil
}

func (w landUseWriter) delete(id string, etag *string) error {
	_, err := w.c.DeleteLandUse(context.Background(), withTrace(&landusesv1.DeleteLandUseRequest{LandUseId: id, Etag: etag}))
	return err
}

func (w landUseWriter) createType(name string) (*landusesv1.LandUseType, error) {
	res, err := w.c.CreateLandUseType(context.Background(), withTrace(&landusesv1.CreateLandUseTypeRequest{
		Fields: &landusesv1.LandUseTypeFields{Name: &name},
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetLandUseType(), nil
}

func (w landUseWriter) correctType(id string, f *landusesv1.LandUseTypeFields, etag *string, paths ...string) (*landusesv1.LandUseType, error) {
	res, err := w.c.CorrectLandUseType(context.Background(), withTrace(&landusesv1.CorrectLandUseTypeRequest{
		LandUseTypeId: id, Fields: f, UpdateMask: mask(paths...), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetLandUseType(), nil
}

func (w landUseWriter) deleteType(id string, etag *string) error {
	_, err := w.c.DeleteLandUseType(context.Background(), withTrace(&landusesv1.DeleteLandUseTypeRequest{LandUseTypeId: id, Etag: etag}))
	return err
}

// read returns a land use as the reader's query builds it, or nil.
func (w landUseWriter) read(id string) *landusesv1.LandUse {
	w.t.Helper()
	var n int64
	err := w.pool.QueryRow(context.Background(), `SELECT land_use_id FROM core.land_uses WHERE public_id = $1`, id).Scan(&n)
	if err != nil {
		return nil
	}
	tx, err := w.pool.Begin(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	lu, err := readLandUse(context.Background(), tx, n)
	if err != nil {
		w.t.Fatal(err)
	}
	return lu
}

// row is a stored row's columns, for checking what a write stored.
type luRow struct {
	name, traceID     string
	code, description *string
	typeID, legacyID  *string
	version           time.Time
}

func (w landUseWriter) row(table, id string) luRow {
	w.t.Helper()
	var r luRow
	typeCol := "NULL::text"
	if table == "land_uses" {
		typeCol = "(SELECT public_id::text FROM core.land_use_types t WHERE t.land_use_type_id = x.land_use_type_id)"
	}
	if err := w.pool.QueryRow(context.Background(), `
		SELECT name, trace_id, code, description, `+typeCol+`, legacy_id, system_updated_at
		FROM core.`+table+` x WHERE public_id = $1`, id).Scan(
		&r.name, &r.traceID, &r.code, &r.description, &r.typeID, &r.legacyID, &r.version); err != nil {
		w.t.Fatalf("%s %s: %v", table, id, err)
	}
	return r
}

// state is every land use and type row, to check that a rejected write
// changed nothing.
func (w landUseWriter) state() string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(x, ';' ORDER BY x), '') FROM (
			SELECT concat_ws('|', public_id, name, code, description, land_use_type_id, legacy_id, system_updated_at) AS x FROM core.land_uses
			UNION ALL
			SELECT concat_ws('|', public_id, name, code, description, legacy_id, system_updated_at) FROM core.land_use_types
		) r`).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// Criteria 1 and 9: a create returns the land use with its type's name, and
// stores the trace ID.
func TestCreateLandUse(t *testing.T) {
	w := startLandUseWriter(t)

	lu := w.mustCreate(&landusesv1.LandUseFields{Name: new("Mixed use"), Code: new("M300"), LandUseTypeId: new(commercialID)})
	if lu.GetId() == "" || lu.GetName() != "Mixed use" || lu.GetCode() != "M300" ||
		lu.GetLandUseTypeId() != commercialID || lu.GetLandUseTypeName() != "Commercial" {
		t.Errorf("created %v; want Mixed use M300, Commercial, with an ID", lu)
	}
	if _, err := etag.DecodeVersion(etag.KindLandUse, lu.GetEtag()); err != nil {
		t.Errorf("etag %q: %v", lu.GetEtag(), err)
	}
	// GetLandUses reads the same row the same way.
	if got := w.read(lu.GetId()); got == nil || got.GetEtag() != lu.GetEtag() || got.GetName() != "Mixed use" {
		t.Errorf("read back %v; want %v", got, lu)
	}
	if r := w.row("land_uses", lu.GetId()); r.traceID != wantTraceID || r.description != nil || r.legacyID != nil {
		t.Errorf("stored %+v; want trace %s and no description or legacy_id", r, wantTraceID)
	}

	bare := w.mustCreate(luFields("Bare"))
	if bare.GetCode() != "" || bare.GetLandUseTypeId() != "" || bare.GetLandUseTypeName() != "" || bare.GetDescription() != "" {
		t.Errorf("a land use with only a name read back as %v", bare)
	}
}

// Criterion 2: names are unique after normalization, trimmed on write.
func TestLandUseNames(t *testing.T) {
	w := startLandUseWriter(t)

	before := w.state()
	for _, name := range []string{"retail", " Retail ", "RETAIL\n", "Retail "} {
		_, err := w.create(luFields(name), nil)
		expectCode(t, "create "+name, err, connect.CodeAlreadyExists, retailID, `"Retail"`)
	}
	for what, f := range map[string]*landusesv1.LandUseFields{
		"a name of only spaces": luFields("   "),
		"no name":               {Code: new("X1")},
		"an empty code":         {Name: new("Kiosk"), Code: new("")},
	} {
		_, err := w.create(f, nil)
		expectCode(t, what, err, connect.CodeInvalidArgument)
	}
	if after := w.state(); after != before {
		t.Errorf("rejected creates changed the rows:\n%s\n%s", before, after)
	}

	for _, name := range []string{"Retail.", "Retail  store"} {
		if lu, err := w.create(luFields(name), nil); err != nil || lu.GetName() != name {
			t.Errorf("create %q: %v, %v", name, lu, err)
		}
	}
	if lu := w.mustCreate(luFields("  Garden centre\t")); lu.GetName() != "Garden centre" {
		t.Errorf("stored %q; want it trimmed to \"Garden centre\"", lu.GetName())
	}
}

// Criterion 3: an unknown type, and a repeated legacy_id.
func TestCreateLandUseReferences(t *testing.T) {
	w := startLandUseWriter(t)

	unknown := tu.FixtureID(tu.LandUseTypePrefix, 99)
	_, err := w.create(&landusesv1.LandUseFields{Name: new("Orchard"), LandUseTypeId: &unknown}, nil)
	expectCode(t, "an unknown type", err, connect.CodeInvalidArgument, unknown)

	if _, err := w.create(luFields("Orchard"), new("LU-7")); err != nil {
		t.Fatal(err)
	}
	_, err = w.create(luFields("Vineyard"), new("LU-7"))
	expectCode(t, "a repeated legacy_id", err, connect.CodeAlreadyExists, "legacy_id")
}

// Criteria 4 and 9: corrections.
func TestCorrectLandUse(t *testing.T) {
	w := startLandUseWriter(t)
	before := w.row("land_uses", retailID)

	lu, err := w.correct(retailID, luFields("RETAIL"), nil, "name")
	if err != nil || lu.GetName() != "RETAIL" {
		t.Fatalf("recase Retail: %v, %v", lu, err)
	}
	after := w.row("land_uses", retailID)
	if after.traceID != wantTraceID || !after.version.After(before.version) {
		t.Errorf("after a correction: trace %q, version %v (was %v)", after.traceID, after.version, before.version)
	}

	_, err = w.correct(retailID, luFields("single family"), nil, "name")
	expectCode(t, "take Single family's name", err, connect.CodeAlreadyExists, singleFamilyID)

	lu, err = w.correct(retailID, &landusesv1.LandUseFields{}, nil, "code", "land_use_type_id")
	if err != nil || lu.GetCode() != "" || lu.GetLandUseTypeId() != "" {
		t.Errorf("clear code and type: %v, %v", lu, err)
	}
	if r := w.row("land_uses", retailID); r.code != nil || r.typeID != nil {
		t.Errorf("stored %+v; want code and type null", r)
	}

	lu, err = w.correct(retailID, &landusesv1.LandUseFields{LandUseTypeId: new(commercialID), Code: new("C201")}, nil, "land_use_type_id", "code")
	if err != nil || lu.GetLandUseTypeName() != "Commercial" || lu.GetCode() != "C201" {
		t.Errorf("set code and type: %v, %v", lu, err)
	}

	state := w.state()
	for what, paths := range map[string][]string{
		"name masked but unset": {"name"},
		"an unknown path":       {"legacy_id"},
		"a repeated path":       {"code", "code"},
		"no paths":              nil,
	} {
		_, err := w.correct(retailID, &landusesv1.LandUseFields{Code: new("X")}, nil, paths...)
		expectCode(t, what, err, connect.CodeInvalidArgument)
	}
	_, err = w.correct(tu.FixtureID(tu.LandUsePrefix, 99), luFields("Nowhere"), nil, "name")
	expectCode(t, "an unknown land use", err, connect.CodeNotFound)
	if got := w.state(); got != state {
		t.Errorf("rejected corrections changed the rows")
	}
}

// Criterion 5: etags.
func TestLandUseEtagChecks(t *testing.T) {
	w := startLandUseWriter(t)
	lu := w.mustCreate(luFields("Quarry"))
	stale := lu.GetEtag()

	if _, err := w.correct(lu.GetId(), &landusesv1.LandUseFields{Code: new("Q1")}, &stale, "code"); err != nil {
		t.Fatalf("correct with a current etag: %v", err)
	}
	state := w.state()
	_, err := w.correct(lu.GetId(), &landusesv1.LandUseFields{Code: new("Q2")}, &stale, "code")
	expectCode(t, "correct with a stale etag", err, connect.CodeAborted)
	expectCode(t, "delete with a stale etag", w.delete(lu.GetId(), &stale), connect.CodeAborted)

	typeEtag := w.readType(t, commercialID).GetEtag()
	_, err = w.correct(lu.GetId(), &landusesv1.LandUseFields{Code: new("Q2")}, &typeEtag, "code")
	expectCode(t, "a type's etag", err, connect.CodeInvalidArgument)
	if got := w.state(); got != state {
		t.Errorf("rejected writes changed the rows")
	}

	if _, err := w.correct(lu.GetId(), &landusesv1.LandUseFields{Code: new("Q2")}, nil, "code"); err != nil {
		t.Errorf("correct without an etag: %v", err)
	}
}

// readType returns a land use type as the reader builds it.
func (w landUseWriter) readType(t *testing.T, id string) *landusesv1.LandUseType {
	t.Helper()
	ctx := context.Background()
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var n int64
	if err := tx.QueryRow(ctx, `SELECT land_use_type_id FROM core.land_use_types WHERE public_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	lt, err := readLandUseType(ctx, tx, n)
	if err != nil {
		t.Fatal(err)
	}
	return lt
}

// Criterion 6: deletes are refused while a parcel, current or old, has the
// land use.
func TestDeleteLandUse(t *testing.T) {
	w := startLandUseWriter(t)
	ctx := context.Background()

	err := w.delete(singleFamilyID, nil)
	expectCode(t, "delete Single family", err, connect.CodeFailedPrecondition, tu.ParcelID(1), tu.ParcelID(4))

	// Give parcel 2 a new land use, then correct it back to Retail, so only a
	// history row refers to the new one.
	temp := w.mustCreate(luFields("Temporary"))
	correctLandUse := func(landUseID string) {
		t.Helper()
		_, err := w.parcels.CorrectParcel(ctx, withTrace(&parcelsv1.CorrectParcelRequest{
			ParcelId: tu.ParcelID(2), Fields: &parcelsv1.ParcelFields{LandUseId: &landUseID},
			UpdateMask: mask("land_use_id"), LegalAsOf: timestamppb.Now(),
		}))
		if err != nil {
			t.Fatalf("give parcel 2 land use %s: %v", landUseID, err)
		}
	}
	correctLandUse(temp.GetId())
	correctLandUse(retailID)
	var live int
	if err := w.pool.QueryRow(ctx, `
		SELECT count(*) FROM core.parcel_attributes pa JOIN core.land_uses lu USING (land_use_id)
		WHERE lu.public_id = $1`, temp.GetId()).Scan(&live); err != nil || live != 0 {
		t.Fatalf("parcel rows with the temporary land use: %d, %v; want 0", live, err)
	}
	err = w.delete(temp.GetId(), nil)
	expectCode(t, "delete a land use only history refers to", err, connect.CodeFailedPrecondition,
		"old version of parcel", tu.ParcelID(2))

	unused := w.mustCreate(luFields("Unused"))
	if err := w.delete(unused.GetId(), new(unused.GetEtag())); err != nil {
		t.Fatalf("delete an unused land use: %v", err)
	}
	if w.read(unused.GetId()) != nil {
		t.Error("the deleted land use is still there")
	}
	expectCode(t, "a repeated delete", w.delete(unused.GetId(), nil), connect.CodeNotFound)
}

// Criteria 7 and 9: the same for types.
func TestLandUseTypeWrites(t *testing.T) {
	w := startLandUseWriter(t)

	lt, err := w.createType("  Industrial ")
	if err != nil || lt.GetName() != "Industrial" || lt.GetId() == "" {
		t.Fatalf("create Industrial: %v, %v", lt, err)
	}
	if _, err := etag.DecodeVersion(etag.KindLandUseType, lt.GetEtag()); err != nil {
		t.Errorf("etag %q: %v", lt.GetEtag(), err)
	}
	if r := w.row("land_use_types", lt.GetId()); r.traceID != wantTraceID {
		t.Errorf("trace_id %q; want %s", r.traceID, wantTraceID)
	}

	_, err = w.createType("COMMERCIAL")
	expectCode(t, "a type name in use", err, connect.CodeAlreadyExists, commercialID)
	_, err = w.createType("\t")
	expectCode(t, "a type name of only whitespace", err, connect.CodeInvalidArgument)

	stale := lt.GetEtag()
	before := w.row("land_use_types", lt.GetId())
	lt, err = w.correctType(lt.GetId(), &landusesv1.LandUseTypeFields{Name: new("Heavy industrial"), Code: new("IND")}, &stale, "name", "code")
	if err != nil || lt.GetName() != "Heavy industrial" || lt.GetCode() != "IND" {
		t.Fatalf("correct Industrial: %v, %v", lt, err)
	}
	if after := w.row("land_use_types", lt.GetId()); !after.version.After(before.version) {
		t.Errorf("system_updated_at didn't move")
	}
	_, err = w.correctType(lt.GetId(), &landusesv1.LandUseTypeFields{Name: new("residential")}, nil, "name")
	expectCode(t, "take Residential's name", err, connect.CodeAlreadyExists, residentialID)
	_, err = w.correctType(lt.GetId(), &landusesv1.LandUseTypeFields{}, nil, "land_use_type_id")
	expectCode(t, "a land use path on a type", err, connect.CodeInvalidArgument)
	_, err = w.correctType(lt.GetId(), &landusesv1.LandUseTypeFields{Code: new("X")}, &stale, "code")
	expectCode(t, "a stale type etag", err, connect.CodeAborted)
	luEtag := w.read(retailID).GetEtag()
	expectCode(t, "a land use's etag on a type", w.deleteType(lt.GetId(), &luEtag), connect.CodeInvalidArgument)

	err = w.deleteType(residentialID, nil)
	expectCode(t, "delete Residential", err, connect.CodeFailedPrecondition, "land use", singleFamilyID)

	if err := w.deleteType(lt.GetId(), new(lt.GetEtag())); err != nil {
		t.Fatalf("delete an unused type: %v", err)
	}
	expectCode(t, "a repeated type delete", w.deleteType(lt.GetId(), nil), connect.CodeNotFound)
}

// Criterion 8: renaming a type changes its land uses' type name, not their
// etags.
func TestRenameLandUseType(t *testing.T) {
	w := startLandUseWriter(t)
	before := w.read(retailID)

	if _, err := w.correctType(commercialID, &landusesv1.LandUseTypeFields{Name: new("Business")}, nil, "name"); err != nil {
		t.Fatal(err)
	}
	after := w.read(retailID)
	if after.GetLandUseTypeName() != "Business" {
		t.Errorf("Retail's type name = %q; want Business", after.GetLandUseTypeName())
	}
	if after.GetEtag() != before.GetEtag() {
		t.Errorf("Retail's etag changed from %q to %q", before.GetEtag(), after.GetEtag())
	}
}

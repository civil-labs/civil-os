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
	improvementsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1/improvementsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the improvement type writes (docs/archive/improvement-type-writes/spec.md,
// acceptance criteria 1-6), on the fixture types Single family dwelling (1)
// and Retail building (2). Improvements 1-12, 16 and 18 have Single family
// dwelling; 13, 14, 15 and 17 have Retail building.

var (
	dwellingID = tu.FixtureID(tu.ImprovementTypePrefix, 1)
	retailBldg = tu.FixtureID(tu.ImprovementTypePrefix, 2)
)

type improvementTypeWriter struct {
	t    *testing.T
	c    improvementsv1connect.ImprovementsWriteServiceClient
	pool *pgxpool.Pool
}

func startImprovementTypeWriter(t *testing.T) improvementTypeWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return improvementTypeWriter{
		t:    t,
		c:    improvementsv1connect.NewImprovementsWriteServiceClient(http.DefaultClient, srv.URL),
		pool: pool,
	}
}

func itFields(name string) *improvementsv1.ImprovementTypeFields {
	return &improvementsv1.ImprovementTypeFields{Name: &name}
}

func (w improvementTypeWriter) create(f *improvementsv1.ImprovementTypeFields, legacyID *string) (*improvementsv1.ImprovementType, error) {
	res, err := w.c.CreateImprovementType(context.Background(), withTrace(&improvementsv1.CreateImprovementTypeRequest{Fields: f, LegacyId: legacyID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetImprovementType(), nil
}

func (w improvementTypeWriter) mustCreate(f *improvementsv1.ImprovementTypeFields) *improvementsv1.ImprovementType {
	w.t.Helper()
	it, err := w.create(f, nil)
	if err != nil {
		w.t.Fatalf("create %q: %v", f.GetName(), err)
	}
	return it
}

func (w improvementTypeWriter) correct(id string, f *improvementsv1.ImprovementTypeFields, etag *string, paths ...string) (*improvementsv1.ImprovementType, error) {
	res, err := w.c.CorrectImprovementType(context.Background(), withTrace(&improvementsv1.CorrectImprovementTypeRequest{
		ImprovementTypeId: id, Fields: f, UpdateMask: mask(paths...), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetImprovementType(), nil
}

func (w improvementTypeWriter) delete(id string, etag *string) error {
	_, err := w.c.DeleteImprovementType(context.Background(), withTrace(&improvementsv1.DeleteImprovementTypeRequest{ImprovementTypeId: id, Etag: etag}))
	return err
}

// read returns an improvement type as the reader's query builds it, or nil.
func (w improvementTypeWriter) read(id string) *improvementsv1.ImprovementType {
	w.t.Helper()
	ctx := context.Background()
	var n int64
	if err := w.pool.QueryRow(ctx, `SELECT improvement_type_id FROM core.improvement_types WHERE public_id = $1`, id).Scan(&n); err != nil {
		return nil
	}
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	it, err := readImprovementType(ctx, tx, n)
	if err != nil {
		w.t.Fatal(err)
	}
	return it
}

type itRow struct {
	name, traceID               string
	code, description, legacyID *string
	version                     time.Time
}

func (w improvementTypeWriter) row(id string) itRow {
	w.t.Helper()
	var r itRow
	if err := w.pool.QueryRow(context.Background(), `
		SELECT name, trace_id, code, description, legacy_id, system_updated_at
		FROM core.improvement_types WHERE public_id = $1`, id).Scan(
		&r.name, &r.traceID, &r.code, &r.description, &r.legacyID, &r.version); err != nil {
		w.t.Fatalf("improvement type %s: %v", id, err)
	}
	return r
}

// state is every improvement type row, to check that a rejected write
// changed nothing.
func (w improvementTypeWriter) state() string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(concat_ws('|', public_id, name, code, description, legacy_id, system_updated_at), ';' ORDER BY public_id), '')
		FROM core.improvement_types`).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// Criteria 1 and 6.
func TestCreateImprovementType(t *testing.T) {
	w := startImprovementTypeWriter(t)

	it := w.mustCreate(&improvementsv1.ImprovementTypeFields{Name: new("Detached garage"), Code: new("GAR")})
	if it.GetId() == "" || it.GetName() != "Detached garage" || it.GetCode() != "GAR" || it.GetDescription() != "" {
		t.Errorf("created %v; want Detached garage GAR with an ID", it)
	}
	if _, err := etag.DecodeVersion(etag.KindImprovementType, it.GetEtag()); err != nil {
		t.Errorf("etag %q: %v", it.GetEtag(), err)
	}
	if got := w.read(it.GetId()); got == nil || got.GetEtag() != it.GetEtag() {
		t.Errorf("read back %v; want %v", got, it)
	}
	if r := w.row(it.GetId()); r.traceID != wantTraceID || r.description != nil || r.legacyID != nil {
		t.Errorf("stored %+v; want trace %s and no description or legacy_id", r, wantTraceID)
	}
	if bare := w.mustCreate(itFields("Carport")); bare.GetCode() != "" || bare.GetDescription() != "" {
		t.Errorf("a type with only a name read back as %v", bare)
	}
}

// Criterion 2.
func TestImprovementTypeNames(t *testing.T) {
	w := startImprovementTypeWriter(t)

	before := w.state()
	for _, name := range []string{"retail BUILDING", " Retail building ", "Retail building "} {
		_, err := w.create(itFields(name), nil)
		expectCode(t, "create "+name, err, connect.CodeAlreadyExists, retailBldg, `"Retail building"`)
	}
	for what, f := range map[string]*improvementsv1.ImprovementTypeFields{
		"a name of only spaces": itFields("   "),
		"no name":               {Code: new("X1")},
		"an empty code":         {Name: new("Kiosk"), Code: new("")},
	} {
		_, err := w.create(f, nil)
		expectCode(t, what, err, connect.CodeInvalidArgument)
	}
	if after := w.state(); after != before {
		t.Errorf("rejected creates changed the rows:\n%s\n%s", before, after)
	}

	if it, err := w.create(itFields("Retail building."), nil); err != nil || it.GetName() != "Retail building." {
		t.Errorf("create a name differing by punctuation: %v, %v", it, err)
	}
	if it := w.mustCreate(itFields("  Barn\t")); it.GetName() != "Barn" {
		t.Errorf("stored %q; want it trimmed to \"Barn\"", it.GetName())
	}
	if _, err := w.create(itFields("Silo"), new("IT-7")); err != nil {
		t.Fatal(err)
	}
	_, err := w.create(itFields("Granary"), new("IT-7"))
	expectCode(t, "a repeated legacy_id", err, connect.CodeAlreadyExists, "legacy_id")
}

// Criteria 3 and 6.
func TestCorrectImprovementType(t *testing.T) {
	w := startImprovementTypeWriter(t)
	before := w.read(retailBldg)
	beforeRow := w.row(retailBldg)

	it, err := w.correct(retailBldg, itFields("RETAIL BUILDING"), nil, "name")
	if err != nil || it.GetName() != "RETAIL BUILDING" {
		t.Fatalf("recase Retail building: %v, %v", it, err)
	}
	if read := w.read(retailBldg); read.GetName() != "RETAIL BUILDING" || read.GetEtag() == before.GetEtag() {
		t.Errorf("read back %v; want the new name with a new etag", read)
	}
	if r := w.row(retailBldg); r.traceID != wantTraceID || !r.version.After(beforeRow.version) {
		t.Errorf("after a correction: trace %q, version %v (was %v)", r.traceID, r.version, beforeRow.version)
	}

	_, err = w.correct(retailBldg, itFields("single family dwelling"), nil, "name")
	expectCode(t, "take Single family dwelling's name", err, connect.CodeAlreadyExists, dwellingID)

	it, err = w.correct(retailBldg, &improvementsv1.ImprovementTypeFields{}, nil, "code", "description")
	if err != nil || it.GetCode() != "" || it.GetDescription() != "" {
		t.Errorf("clear code and description: %v, %v", it, err)
	}
	if r := w.row(retailBldg); r.code != nil || r.description != nil {
		t.Errorf("stored %+v; want code and description null", r)
	}

	state := w.state()
	for what, paths := range map[string][]string{
		"name masked but unset": {"name"},
		"an unknown path":       {"legacy_id"},
		"a land use path":       {"land_use_type_id"},
		"a repeated path":       {"code", "code"},
		"no paths":              nil,
	} {
		_, err := w.correct(retailBldg, &improvementsv1.ImprovementTypeFields{Code: new("X")}, nil, paths...)
		expectCode(t, what, err, connect.CodeInvalidArgument)
	}
	_, err = w.correct(tu.FixtureID(tu.ImprovementTypePrefix, 99), itFields("Nowhere"), nil, "name")
	expectCode(t, "an unknown type", err, connect.CodeNotFound)
	if got := w.state(); got != state {
		t.Errorf("rejected corrections changed the rows")
	}
}

// Criterion 4.
func TestImprovementTypeEtagChecks(t *testing.T) {
	w := startImprovementTypeWriter(t)
	it := w.mustCreate(itFields("Greenhouse"))
	stale := it.GetEtag()

	if _, err := w.correct(it.GetId(), &improvementsv1.ImprovementTypeFields{Code: new("GH1")}, &stale, "code"); err != nil {
		t.Fatalf("correct with a current etag: %v", err)
	}
	state := w.state()
	_, err := w.correct(it.GetId(), &improvementsv1.ImprovementTypeFields{Code: new("GH2")}, &stale, "code")
	expectCode(t, "correct with a stale etag", err, connect.CodeAborted)
	expectCode(t, "delete with a stale etag", w.delete(it.GetId(), &stale), connect.CodeAborted)

	landUseTypeEtag := etag.EncodeVersion(etag.KindLandUseType, time.Now())
	_, err = w.correct(it.GetId(), &improvementsv1.ImprovementTypeFields{Code: new("GH2")}, &landUseTypeEtag, "code")
	expectCode(t, "a land use type's etag", err, connect.CodeInvalidArgument)
	if got := w.state(); got != state {
		t.Errorf("rejected writes changed the rows")
	}

	if _, err := w.correct(it.GetId(), &improvementsv1.ImprovementTypeFields{Code: new("GH2")}, nil, "code"); err != nil {
		t.Errorf("correct without an etag: %v", err)
	}
}

// Criterion 5: deletes are refused while an improvement, current or old,
// has the type.
func TestDeleteImprovementType(t *testing.T) {
	w := startImprovementTypeWriter(t)
	ctx := context.Background()

	// Fourteen improvements have Single family dwelling, so the error names
	// ten "and more".
	err := w.delete(dwellingID, nil)
	expectCode(t, "delete Single family dwelling", err, connect.CodeFailedPrecondition, "improvement ", tu.ImprovementPrefix, "and more")
	err = w.delete(retailBldg, nil)
	expectCode(t, "delete Retail building", err, connect.CodeFailedPrecondition,
		tu.ImprovementID(13), tu.ImprovementID(14), tu.ImprovementID(15), tu.ImprovementID(17))

	// Record an old version of improvement 15 with a new type, so only a
	// history row refers to it. The history row is inserted directly: the
	// history trigger can't run, because it copies improvement_quality_id,
	// a column improvement_attributes_history lacks (plan, finding 9,
	// amended in PR 1).
	temp := w.mustCreate(itFields("Temporary"))
	if _, err := w.pool.Exec(ctx, `
		INSERT INTO core.improvement_attributes_history (
			improvement_attribute_id, improvement_id, address_id, improvement_type_id,
			improvement_condition_id, area_sq_m, full_bathrooms, half_bathrooms, bedrooms,
			year_built, effective_year_built, depreciation_modifier_override,
			quality_adjustment_modifier_override, units, properties, legal_valid_range,
			system_valid_range, trace_id)
		SELECT ia.improvement_attribute_id, ia.improvement_id, ia.address_id,
			(SELECT improvement_type_id FROM core.improvement_types WHERE public_id = $1),
			ia.improvement_condition_id, ia.area_sq_m, ia.full_bathrooms, ia.half_bathrooms, ia.bedrooms,
			ia.year_built, ia.effective_year_built, ia.depreciation_modifier_override,
			ia.quality_adjustment_modifier_override, ia.units, ia.properties, ia.legal_valid_range,
			tstzrange(now() - interval '1 day', now()), 'test'
		FROM core.improvement_attributes ia JOIN core.improvements i USING (improvement_id)
		WHERE i.public_id = $2`, temp.GetId(), tu.ImprovementID(15)); err != nil {
		t.Fatal(err)
	}
	err = w.delete(temp.GetId(), nil)
	expectCode(t, "delete a type only history refers to", err, connect.CodeFailedPrecondition,
		"old version of improvement", tu.ImprovementID(15))

	unused := w.mustCreate(itFields("Unused"))
	if err := w.delete(unused.GetId(), new(unused.GetEtag())); err != nil {
		t.Fatalf("delete an unused type: %v", err)
	}
	if w.read(unused.GetId()) != nil {
		t.Error("the deleted type is still there")
	}
	expectCode(t, "a repeated delete", w.delete(unused.GetId(), nil), connect.CodeNotFound)
}

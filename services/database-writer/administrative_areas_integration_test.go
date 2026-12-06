//go:build integration

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/addressrow"
	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the administrative area writes
// (docs/archive/administrative-area-writes/spec.md, acceptance criteria 1-10), on
// the fixtures' ZZ "Testland", whose area ZZ-FX "Fixture Province" every
// fixture address uses, and a country ZY "Otherland" each test creates.

var zzFXID = tu.FixtureID(tu.AdministrativeAreaPrefix, 1)

func areaFields(code, name, country *string) *addressesv1.AdministrativeAreaFields {
	return &addressesv1.AdministrativeAreaFields{Code: code, Name: name, CountryId: country}
}

func createArea(t *testing.T, w addressesv1connect.AddressesWriteServiceClient, countryID, code, name string) *addressesv1.AdministrativeArea {
	t.Helper()
	res, err := w.CreateAdministrativeArea(context.Background(), withTrace(&addressesv1.CreateAdministrativeAreaRequest{
		Fields: areaFields(new(code), new(name), new(countryID)),
	}))
	if err != nil {
		t.Fatalf("create %s %s: %v", code, name, err)
	}
	return res.Msg.GetAdministrativeArea()
}

func correctArea(w addressesv1connect.AddressesWriteServiceClient, id string, f *addressesv1.AdministrativeAreaFields, etag *string, paths ...string) (*addressesv1.AdministrativeArea, error) {
	res, err := w.CorrectAdministrativeArea(context.Background(), withTrace(&addressesv1.CorrectAdministrativeAreaRequest{
		AdministrativeAreaId: id, Fields: f, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAdministrativeArea(), nil
}

func deleteArea(w addressesv1connect.AddressesWriteServiceClient, id string, etag *string) error {
	_, err := w.DeleteAdministrativeArea(context.Background(), withTrace(&addressesv1.DeleteAdministrativeAreaRequest{
		AdministrativeAreaId: id, Etag: etag,
	}))
	return err
}

// areaState is everything an area write can change, for checking that a
// rejected one changed nothing.
func areaState(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(country_id::text || '|' || code || '|' || name || '|' || system_updated_at::text, ';' ORDER BY public_id), '')
		FROM core.administrative_areas`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// rowEtag is the etag a read gives a country's or an area's row now.
func rowEtag(t *testing.T, pool *pgxpool.Pool, kind etag.Kind, table, publicID string) string {
	t.Helper()
	var v time.Time
	if err := pool.QueryRow(context.Background(),
		`SELECT system_updated_at FROM core.`+table+` WHERE public_id = $1`, publicID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return etag.EncodeVersion(kind, v)
}

// currentAddress reads an address with GetAddressesById's columns.
func currentAddress(t *testing.T, pool *pgxpool.Pool, publicID string) *addressesv1.Address {
	t.Helper()
	a, err := addressrow.Scan(pool.QueryRow(context.Background(), `
		SELECT `+addressrow.Columns+`
		FROM core.address_attributes aa
		JOIN core.addresses a ON a.address_id = aa.address_id`+addressrow.Joins+`
		WHERE a.public_id = $1 AND upper_inf(aa.legal_valid_range)`, publicID))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Criterion 1.
func TestCreateAdministrativeArea(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	zy := create(t, w, "ZY", "Otherland")

	nu := createArea(t, w, zzID, "NU", "Unused Province")
	if nu.GetId() == "" || nu.GetCode() != "NU" || nu.GetName() != "Unused Province" || nu.GetCountryId() != zzID {
		t.Errorf("created %v; want ZZ's NU Unused Province with an ID", nu)
	}
	if _, err := etag.DecodeVersion(etag.KindAdministrativeArea, nu.GetEtag()); err != nil {
		t.Errorf("etag %q: %v", nu.GetEtag(), err)
	}
	// GetAdministrativeAreas' query.
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM core.administrative_areas ar JOIN core.countries c ON c.country_id = ar.country_id
		WHERE c.public_id = $1 AND ar.public_id = $2`, zzID, nu.GetId()).Scan(&n); err != nil || n != 1 {
		t.Errorf("ZZ lists NU %d times (%v); want once", n, err)
	}

	before := areaState(t, pool)
	_, err := w.CreateAdministrativeArea(ctx, withTrace(&addressesv1.CreateAdministrativeAreaRequest{
		Fields: areaFields(new("NU"), new("Another"), new(zzID)),
	}))
	wantCode(t, "a second NU in ZZ", err, connect.CodeAlreadyExists)
	if err != nil && !strings.Contains(err.Error(), "NU") {
		t.Errorf("%q doesn't name the code", err)
	}
	if areaState(t, pool) != before {
		t.Error("a refused create changed the areas")
	}
	if a := createArea(t, w, zy.GetId(), "NU", "Otherland Unused"); a.GetCountryId() != zy.GetId() {
		t.Errorf("ZY's NU has country %s; want ZY", a.GetCountryId())
	}
}

// Criterion 2.
func TestCreateAdministrativeAreaRejects(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	before := areaState(t, pool)
	for _, c := range []struct {
		what string
		f    *addressesv1.AdministrativeAreaFields
	}{
		{"lower case", areaFields(new("nu"), new("N"), new(zzID))},
		{"empty code", areaFields(new(""), new("N"), new(zzID))},
		{"leading hyphen", areaFields(new("-NU"), new("N"), new(zzID))},
		{"trailing hyphen", areaFields(new("NU-"), new("N"), new(zzID))},
		{"double hyphen", areaFields(new("N--U"), new("N"), new(zzID))},
		{"space", areaFields(new("N U"), new("N"), new(zzID))},
		{"11 characters", areaFields(new("ABCDE-FGHIJ"), new("N"), new(zzID))},
		{"no code", areaFields(nil, new("N"), new(zzID))},
		{"no name", areaFields(new("NU"), nil, new(zzID))},
		{"empty name", areaFields(new("NU"), new(""), new(zzID))},
		{"101-character name", areaFields(new("NU"), new(strings.Repeat("n", 101)), new(zzID))},
		{"no country", areaFields(new("NU"), new("N"), nil)},
		{"malformed country", areaFields(new("NU"), new("N"), new("zz"))},
		{"unknown country", areaFields(new("NU"), new("N"), new(tu.MissingID))},
		{"no fields", nil},
	} {
		_, err := w.CreateAdministrativeArea(ctx, withTrace(&addressesv1.CreateAdministrativeAreaRequest{Fields: c.f}))
		wantCode(t, c.what, err, connect.CodeInvalidArgument)
	}
	if areaState(t, pool) != before {
		t.Error("a rejected create changed the areas")
	}
	// The limits, just inside.
	createArea(t, w, zzID, "ABCDE-FGHI", strings.Repeat("é", 100))
}

// Criteria 3 and 4.
func TestCorrectAreaInUse(t *testing.T) {
	w, pool := startAddressWriter(t)
	zy := create(t, w, "ZY", "Otherland")

	a, err := correctArea(w, zzFXID, areaFields(nil, new("Fixture Region"), nil), nil, "name")
	if err != nil {
		t.Fatalf("rename ZZ-FX: %v", err)
	}
	if a.GetName() != "Fixture Region" || a.GetCode() != "ZZ-FX" {
		t.Errorf("renamed to %v", a)
	}
	if got := currentAddress(t, pool, tu.AddressID(1)).GetAdministrativeArea().GetName(); got != "Fixture Region" {
		t.Errorf("address 1's area reads as %q; want Fixture Region", got)
	}
	// Every field sent, code and country unchanged.
	if _, err := correctArea(w, zzFXID, areaFields(new("ZZ-FX"), new("Fixture Province"), new(zzID)), nil, "code", "name", "country_id"); err != nil {
		t.Errorf("a full form with the code and country unchanged: %v", err)
	}

	before := areaState(t, pool)
	for _, c := range []struct {
		what  string
		f     *addressesv1.AdministrativeAreaFields
		paths []string
	}{
		{"recode", areaFields(new("ZZ-FY"), nil, nil), []string{"code"}},
		{"move", areaFields(nil, nil, new(zy.GetId())), []string{"country_id"}},
		{"recode with a rename", areaFields(new("ZZ-FY"), new("Renamed"), nil), []string{"code", "name"}},
	} {
		_, err := correctArea(w, zzFXID, c.f, nil, c.paths...)
		wantCode(t, c.what+" ZZ-FX", err, connect.CodeFailedPrecondition)
		if err != nil && (!strings.Contains(err.Error(), "ZZ-FX") || !strings.Contains(err.Error(), "address "+tu.AddressPrefix)) {
			t.Errorf("%s: %q doesn't name the area and its addresses", c.what, err)
		}
	}
	if areaState(t, pool) != before {
		t.Error("a refused correction changed the areas")
	}
}

// Criterion 5, as the plan's finding 7 corrects it.
func TestCorrectUnusedArea(t *testing.T) {
	w, _ := startAddressWriter(t)
	zy := create(t, w, "ZY", "Otherland")
	nu := createArea(t, w, zzID, "NU", "Unused Province")

	nv, err := correctArea(w, nu.GetId(), areaFields(new("NV"), nil, nil), nil, "code")
	if err != nil || nv.GetCode() != "NV" {
		t.Fatalf("recode NU to NV: %v, %v", nv, err)
	}
	zyNV := createArea(t, w, zy.GetId(), "NV", "Otherland NV")
	_, err = correctArea(w, nu.GetId(), areaFields(nil, nil, new(zy.GetId())), nil, "country_id")
	wantCode(t, "move NV to ZY, which has an NV", err, connect.CodeAlreadyExists)
	if err != nil && !strings.Contains(err.Error(), "ZY") {
		t.Errorf("%q doesn't name the country", err)
	}
	if err := deleteArea(w, zyNV.GetId(), nil); err != nil {
		t.Fatal(err)
	}
	moved, err := correctArea(w, nu.GetId(), areaFields(nil, nil, new(zy.GetId())), nil, "country_id")
	if err != nil || moved.GetCountryId() != zy.GetId() {
		t.Errorf("move NV to ZY: %v, %v", moved, err)
	}
	_, err = correctArea(w, nu.GetId(), areaFields(nil, nil, new(tu.MissingID)), nil, "country_id")
	wantCode(t, "move to an unknown country", err, connect.CodeInvalidArgument)
}

// Criterion 6, and an area more than 10 addresses use.
func TestAreaUsedByHistoryOnly(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	x := createArea(t, w, zzID, "ZX", "Former Province")
	// Address 1 moves to ZX and back, so only its history refers to ZX.
	for _, area := range []string{x.GetId(), zzFXID} {
		if _, err := pool.Exec(ctx, `
			UPDATE core.address_attributes
			SET administrative_area_id = (SELECT administrative_area_id FROM core.administrative_areas WHERE public_id = $2)
			WHERE address_id = (SELECT address_id FROM core.addresses WHERE public_id = $1)`, tu.AddressID(1), area); err != nil {
			t.Fatal(err)
		}
	}
	_, err := correctArea(w, x.GetId(), areaFields(new("ZY"), nil, nil), nil, "code")
	wantCode(t, "recode an area only history uses", err, connect.CodeFailedPrecondition)
	err = deleteArea(w, x.GetId(), nil)
	wantCode(t, "delete an area only history uses", err, connect.CodeFailedPrecondition)
	if err != nil && !strings.Contains(err.Error(), "old version of address "+tu.AddressID(1)) {
		t.Errorf("refusal %q doesn't name address 1's old version", err)
	}

	err = deleteArea(w, zzFXID, nil)
	wantCode(t, "delete ZZ-FX", err, connect.CodeFailedPrecondition)
	if err != nil {
		msg := err.Error()
		if !strings.Contains(msg, "and more") {
			t.Errorf("refusal %q doesn't say there are more", msg)
		}
		if n := strings.Count(strings.SplitN(msg, ";", 2)[0], tu.AddressPrefix+"-"); n != 10 {
			t.Errorf("refusal names %d current addresses, want 10: %s", n, msg)
		}
	}
}

// Criterion 7.
func TestCorrectAreaMask(t *testing.T) {
	w, pool := startAddressWriter(t)
	nu := createArea(t, w, zzID, "NU", "Unused Province")
	before := areaState(t, pool)
	for _, c := range []struct {
		what  string
		f     *addressesv1.AdministrativeAreaFields
		paths []string
	}{
		{"no mask", areaFields(new("NV"), nil, nil), nil},
		{"code unset", areaFields(nil, new("N"), nil), []string{"code"}},
		{"name unset", areaFields(new("NV"), nil, nil), []string{"name"}},
		{"country unset", areaFields(new("NV"), nil, nil), []string{"country_id"}},
		{"another path", areaFields(new("NV"), nil, nil), []string{"code", "etag"}},
		{"a bad code", areaFields(new("nv"), nil, nil), []string{"code"}},
	} {
		_, err := correctArea(w, nu.GetId(), c.f, nil, c.paths...)
		wantCode(t, c.what, err, connect.CodeInvalidArgument)
	}
	_, err := correctArea(w, "nu", areaFields(nil, new("N"), nil), nil, "name")
	wantCode(t, "a malformed ID", err, connect.CodeInvalidArgument)
	_, err = correctArea(w, tu.MissingID, areaFields(nil, new("N"), nil), nil, "name")
	wantCode(t, "an unknown area", err, connect.CodeNotFound)
	if areaState(t, pool) != before {
		t.Error("a rejected correction changed the areas")
	}
}

// Criterion 8, with the etag types of the spec's Etag section.
func TestAreaEtags(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	nu := createArea(t, w, zzID, "NU", "Unused Province")
	read := nu.GetEtag()

	if _, err := correctArea(w, nu.GetId(), areaFields(nil, new("Renamed"), nil), new(read), "name"); err != nil {
		t.Fatalf("correct with the etag read: %v", err)
	}
	before := areaState(t, pool)
	_, err := correctArea(w, nu.GetId(), areaFields(nil, new("Again"), nil), new(read), "name")
	wantCode(t, "correct with a stale etag", err, connect.CodeAborted)
	wantCode(t, "delete with a stale etag", deleteArea(w, nu.GetId(), new(read)), connect.CodeAborted)
	if areaState(t, pool) != before {
		t.Error("a stale etag changed the areas")
	}

	// A write to the area's country doesn't make its etag stale.
	current := rowEtag(t, pool, etag.KindAdministrativeArea, "administrative_areas", nu.GetId())
	if _, err := w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: zzID, Fields: fields(nil, new("New Testland")), UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := correctArea(w, nu.GetId(), areaFields(nil, new("After"), nil), new(current), "name"); err != nil {
		t.Errorf("an etag read before the country's rename: %v", err)
	}
	if _, err := correctArea(w, nu.GetId(), areaFields(nil, new("No etag"), nil), nil, "name"); err != nil {
		t.Errorf("no etag: %v", err)
	}

	// ZZ and ZZ-FX written in one transaction share a version, but not a
	// token.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE core.countries SET name = name WHERE public_id = $1`, zzID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE core.administrative_areas SET name = name WHERE public_id = $1`, zzFXID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	zzFX := rowEtag(t, pool, etag.KindAdministrativeArea, "administrative_areas", zzFXID)
	zz := rowEtag(t, pool, etag.KindCountry, "countries", zzID)
	zzV, _ := etag.DecodeVersion(etag.KindCountry, zz)
	fxV, _ := etag.DecodeVersion(etag.KindAdministrativeArea, zzFX)
	if !zzV.Equal(fxV) {
		t.Fatalf("ZZ and ZZ-FX versions differ: %v, %v", zzV, fxV)
	}
	address := etag.Encode(etag.KindAddress, nil, time.Now())
	for what, token := range map[string]string{"ZZ's etag": zz, "an address etag": address} {
		_, err := correctArea(w, zzFXID, areaFields(nil, new("X"), nil), new(token), "name")
		wantCode(t, what+" on CorrectAdministrativeArea", err, connect.CodeInvalidArgument)
		wantCode(t, what+" on DeleteAdministrativeArea", deleteArea(w, zzFXID, new(token)), connect.CodeInvalidArgument)
	}
	_, err = w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: zzID, Fields: fields(nil, new("X")), UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}}, Etag: new(zzFX),
	}))
	wantCode(t, "ZZ-FX's etag on CorrectCountry", err, connect.CodeInvalidArgument)
}

// Criterion 9.
func TestDeleteAdministrativeArea(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	before := areaState(t, pool)
	wantCode(t, "delete ZZ-FX", deleteArea(w, zzFXID, nil), connect.CodeFailedPrecondition)
	if areaState(t, pool) != before {
		t.Error("a refused delete changed the areas")
	}

	nu := createArea(t, w, zzID, "NU", "Unused Province")
	if err := deleteArea(w, nu.GetId(), new(nu.GetEtag())); err != nil {
		t.Fatalf("delete NU: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM core.administrative_areas WHERE public_id = $1`, nu.GetId()).Scan(&n); err != nil || n != 0 {
		t.Errorf("NU left %d rows (%v)", n, err)
	}
	wantCode(t, "a repeated delete", deleteArea(w, nu.GetId(), nil), connect.CodeNotFound)
	wantCode(t, "a malformed ID", deleteArea(w, "nu", nil), connect.CodeInvalidArgument)
}

// Criterion 10.
func TestAreaWritesTraceAndVersion(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	nu := createArea(t, w, zzID, "NU", "Unused Province")
	version := func() time.Time {
		var v time.Time
		var trace string
		if err := pool.QueryRow(ctx, `SELECT system_updated_at, trace_id FROM core.administrative_areas WHERE public_id = $1`, nu.GetId()).Scan(&v, &trace); err != nil {
			t.Fatal(err)
		}
		if trace != wantTraceID {
			t.Errorf("trace_id = %q, want %q", trace, wantTraceID)
		}
		return v
	}
	v := version()
	for _, f := range []struct {
		f    *addressesv1.AdministrativeAreaFields
		path string
	}{
		{areaFields(nil, new("Renamed"), nil), "name"},
		{areaFields(new("NV"), nil, nil), "code"},
	} {
		if _, err := correctArea(w, nu.GetId(), f.f, nil, f.path); err != nil {
			t.Fatal(err)
		}
		if next := version(); !next.After(v) {
			t.Errorf("after correcting %s, system_updated_at = %v; want after %v", f.path, next, v)
		} else {
			v = next
		}
	}
}

// A recode holding the area's lock makes an address write that sets the
// area wait, and the address is built with the new code
// (docs/archive/administrative-area-writes/plan.md, finding 3).
func TestAddressWriteWaitsForRecode(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	nu := createArea(t, w, zzID, "NU", "Unused Province")

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM core.administrative_areas WHERE public_id = $1 FOR UPDATE`, nu.GetId()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE core.administrative_areas SET code = 'NV' WHERE public_id = $1`, nu.GetId()); err != nil {
		t.Fatal(err)
	}

	done := make(chan *addressesv1.Address, 1)
	go func() {
		res, err := w.CreateAddress(ctx, withTrace(&addressesv1.CreateAddressRequest{
			Fields: &addressesv1.AddressFields{
				AddressLine_1: new("9 Lock Way"), Locality: new("Testville"),
				CountryId: new(zzID), AdministrativeAreaId: new(nu.GetId()),
			},
			EffectiveFrom: timestamppb.New(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)),
		}))
		if err != nil {
			t.Errorf("create the address: %v", err)
			done <- nil
			return
		}
		done <- res.Msg.GetAddress()
	}()
	select {
	case <-done:
		t.Fatal("the address write didn't wait for the recode's lock")
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if a := <-done; a != nil && a.GetFormattedAddress() != "9 Lock Way, Testville NV" {
		t.Errorf("formatted address %q; want it built with the new code NV", a.GetFormattedAddress())
	}
}

// An address write that has locked the area makes a recode wait, and then
// find the area in use (docs/archive/administrative-area-writes/plan.md, finding 3).
func TestRecodeWaitsForAddressWrite(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	nu := createArea(t, w, zzID, "NU", "Unused Province")

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// As an address write does: read the area FOR KEY SHARE, then insert.
	var areaID, countryID int64
	if err := tx.QueryRow(ctx, `
		SELECT administrative_area_id, country_id FROM core.administrative_areas
		WHERE public_id = $1 FOR KEY SHARE`, nu.GetId()).Scan(&areaID, &countryID); err != nil {
		t.Fatal(err)
	}
	var addressID int64
	if err := tx.QueryRow(ctx, `INSERT INTO core.addresses (trace_id) VALUES ('test') RETURNING address_id`).Scan(&addressID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO core.address_attributes (address_id, country_id, administrative_area_id, address_line_1, formatted_address, legal_valid_range, trace_id)
		VALUES ($1, $2, $3, '9 Lock Way', '9 Lock Way NU', tstzrange('2020-01-01', NULL), 'test')`,
		addressID, countryID, areaID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := correctArea(w, nu.GetId(), areaFields(new("NV"), nil, nil), nil, "code")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the recode didn't wait for the address write: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "recode an area a concurrent address write began using", <-done, connect.CodeFailedPrecondition)
}


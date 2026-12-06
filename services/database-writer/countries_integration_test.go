//go:build integration

package main

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the country writes (docs/archive/country-writes/spec.md, acceptance
// criteria 1-8), on the fixtures' ZZ "Testland", listed as "Testland" and
// "Republic of Testland".

var zzID = tu.FixtureID(tu.CountryPrefix, 1)

// The trace ID traceparent carries.
const wantTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"

func fields(code, name *string) *addressesv1.CountryFields {
	return &addressesv1.CountryFields{Code: code, Name: name}
}

// names returns a country's names, mapped to whether each is its own.
func names(t *testing.T, pool *pgxpool.Pool, countryID string) map[string]bool {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT cn.name, core.search_normalize(cn.name) = core.search_normalize(c.name)
		FROM core.country_names cn JOIN core.countries c ON c.country_id = cn.country_id
		WHERE c.public_id = $1`, countryID)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]bool)
	for rows.Next() {
		var name string
		var own bool
		if err := rows.Scan(&name, &own); err != nil {
			t.Fatal(err)
		}
		out[name] = own
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// nameID returns the public ID of a listed name.
func nameID(t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`SELECT public_id::text FROM core.country_names WHERE name = $1`, name).Scan(&id); err != nil {
		t.Fatalf("name %q: %v", name, err)
	}
	return id
}

// countryState is everything a country write can change, for checking that a
// rejected one changed nothing.
func countryState(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(x, ';' ORDER BY x), '') FROM (
			SELECT code || '|' || name || '|' || system_updated_at::text AS x FROM core.countries
			UNION ALL
			SELECT country_id::text || '|' || name FROM core.country_names
		) r`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func create(t *testing.T, w addressesv1connect.AddressesWriteServiceClient, code, name string) *addressesv1.Country {
	t.Helper()
	res, err := w.CreateCountry(context.Background(), withTrace(&addressesv1.CreateCountryRequest{
		Fields: fields(new(code), new(name)),
	}))
	if err != nil {
		t.Fatalf("create %s %s: %v", code, name, err)
	}
	return res.Msg.GetCountry()
}

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	got := codeOK
	if err != nil {
		got = connect.CodeOf(err)
	}
	if got != want {
		t.Errorf("%s: got %v (%v), want %v", what, got, err, want)
	}
}

// Criterion 1.
func TestCreateCountry(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)

	c := create(t, w, "ZY", "Otherland")
	if c.GetId() == "" || c.GetCode() != "ZY" || c.GetName() != "Otherland" {
		t.Errorf("created %v; want ZY Otherland with an ID", c)
	}
	if _, err := etag.DecodeVersion(etag.KindCountry, c.GetEtag()); err != nil {
		t.Errorf("etag %q: %v", c.GetEtag(), err)
	}
	if got := names(t, pool, c.GetId()); !maps.Equal(got, map[string]bool{"Otherland": true}) {
		t.Errorf("ZY's names = %v; want Otherland, own", got)
	}
	// GetCountriesByName's match.
	var found string
	if err := pool.QueryRow(ctx, `
		SELECT c.code FROM core.country_names cn JOIN core.countries c ON c.country_id = cn.country_id
		WHERE core.search_normalize(cn.name) = core.search_normalize('otherland')`).Scan(&found); err != nil || found != "ZY" {
		t.Errorf("otherland finds %q, %v; want ZY", found, err)
	}

	before := countryState(t, pool)
	for _, c := range []struct {
		what, code, name, mention string
	}{
		{"a code in use", "ZY", "Elsewhere", "ZY"},
		{"a name of another country", "ZX", "TESTLAND!", "ZZ"},
	} {
		_, err := w.CreateCountry(ctx, withTrace(&addressesv1.CreateCountryRequest{Fields: fields(&c.code, &c.name)}))
		wantCode(t, c.what, err, connect.CodeAlreadyExists)
		if err != nil && !strings.Contains(err.Error(), c.mention) {
			t.Errorf("%s: %v doesn't name %s", c.what, err, c.mention)
		}
	}
	if after := countryState(t, pool); after != before {
		t.Errorf("rejected creates changed the countries:\n before %s\n after  %s", before, after)
	}
}

// Criterion 2.
func TestCreateCountryInvalid(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	before := countryState(t, pool)
	for what, f := range map[string]*addressesv1.CountryFields{
		"lowercase code":   fields(new("zy"), new("Otherland")),
		"one letter":       fields(new("Z"), new("Otherland")),
		"three letters":    fields(new("ZZZ"), new("Otherland")),
		"a digit":          fields(new("Z1"), new("Otherland")),
		"no code":          fields(nil, new("Otherland")),
		"no name":          fields(new("ZY"), nil),
		"empty name":       fields(new("ZY"), new("")),
		"a name of 101":    fields(new("ZY"), new(strings.Repeat("é", 101))),
		"punctuation only": fields(new("ZY"), new("!!")),
		"no fields":        nil,
	} {
		_, err := w.CreateCountry(ctx, withTrace(&addressesv1.CreateCountryRequest{Fields: f}))
		wantCode(t, what, err, connect.CodeInvalidArgument)
	}
	// 100 characters, not bytes.
	_, err := w.CreateCountry(ctx, withTrace(&addressesv1.CreateCountryRequest{Fields: fields(new("ZY"), new(strings.Repeat("é", 100)))}))
	wantCode(t, "a name of 100 two-byte characters", err, codeOK)
	if t.Failed() {
		return
	}
	if after := countryState(t, pool); after == before {
		t.Error("the valid create wrote nothing")
	}
}

// Criterion 3.
func TestCorrectCountryName(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	create(t, w, "ZY", "Otherland")

	correct := func(name string) error {
		_, err := w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
			CountryId: zzID, Fields: fields(nil, &name), UpdateMask: mask("name"),
		}))
		return err
	}

	if err := correct("New Testland"); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"New Testland": true, "Testland": false, "Republic of Testland": false}
	if got := names(t, pool, zzID); !maps.Equal(got, want) {
		t.Errorf("after renaming to New Testland, names = %v; want %v", got, want)
	}

	// Adopts the listed row, adding none.
	if err := correct("republic of testland"); err != nil {
		t.Fatal(err)
	}
	want = map[string]bool{"New Testland": false, "Testland": false, "Republic of Testland": true}
	if got := names(t, pool, zzID); !maps.Equal(got, want) {
		t.Errorf("after renaming to republic of testland, names = %v; want %v", got, want)
	}

	before := countryState(t, pool)
	err := correct("Otherland")
	wantCode(t, "renaming to another country's name", err, connect.CodeAlreadyExists)
	if err != nil && !strings.Contains(err.Error(), "ZY") {
		t.Errorf("%v doesn't name ZY", err)
	}
	wantCode(t, "renaming to punctuation", correct("!!"), connect.CodeInvalidArgument)
	if after := countryState(t, pool); after != before {
		t.Errorf("rejected renames changed the countries:\n before %s\n after  %s", before, after)
	}
}

// Criterion 4.
func TestCorrectCountryCode(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	create(t, w, "ZY", "Otherland")
	namesBefore := names(t, pool, zzID)

	res, err := w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: zzID, Fields: fields(new("ZW"), new("Ignored")), UpdateMask: mask("code"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c := res.Msg.GetCountry(); c.GetCode() != "ZW" || c.GetName() != "Testland" {
		t.Errorf("corrected to %v; want ZW Testland", c)
	}
	if got := names(t, pool, zzID); !maps.Equal(got, namesBefore) {
		t.Errorf("names = %v; want unchanged %v", got, namesBefore)
	}
	// An address in it reads back with the new code.
	var addressCountry string
	if err := pool.QueryRow(ctx, `
		SELECT c.code FROM core.addresses a
		JOIN core.address_attributes aa ON aa.address_id = a.address_id
		JOIN core.countries c ON c.country_id = aa.country_id
		WHERE a.public_id = $1 AND upper_inf(aa.legal_valid_range)`, tu.AddressID(1)).Scan(&addressCountry); err != nil || addressCountry != "ZW" {
		t.Errorf("address 1's country = %q, %v; want ZW", addressCountry, err)
	}

	before := countryState(t, pool)
	for _, c := range []struct {
		what string
		req  *addressesv1.CorrectCountryRequest
		want connect.Code
	}{
		{"a code in use", &addressesv1.CorrectCountryRequest{CountryId: zzID, Fields: fields(new("ZY"), nil), UpdateMask: mask("code")}, connect.CodeAlreadyExists},
		{"name masked but unset", &addressesv1.CorrectCountryRequest{CountryId: zzID, Fields: fields(new("ZV"), nil), UpdateMask: mask("code", "name")}, connect.CodeInvalidArgument},
		{"another path", &addressesv1.CorrectCountryRequest{CountryId: zzID, Fields: fields(new("ZV"), nil), UpdateMask: mask("code", "id")}, connect.CodeInvalidArgument},
		{"an empty mask", &addressesv1.CorrectCountryRequest{CountryId: zzID, Fields: fields(new("ZV"), nil), UpdateMask: mask()}, connect.CodeInvalidArgument},
		{"no mask", &addressesv1.CorrectCountryRequest{CountryId: zzID, Fields: fields(new("ZV"), nil)}, connect.CodeInvalidArgument},
		{"a bad code", &addressesv1.CorrectCountryRequest{CountryId: zzID, Fields: fields(new("zv"), nil), UpdateMask: mask("code")}, connect.CodeInvalidArgument},
		{"an unknown country", &addressesv1.CorrectCountryRequest{CountryId: "00000000-0000-0000-0000-000000000000", Fields: fields(new("ZV"), nil), UpdateMask: mask("code")}, connect.CodeNotFound},
		{"a malformed ID", &addressesv1.CorrectCountryRequest{CountryId: "zz", Fields: fields(new("ZV"), nil), UpdateMask: mask("code")}, connect.CodeInvalidArgument},
	} {
		_, err := w.CorrectCountry(ctx, withTrace(c.req))
		wantCode(t, c.what, err, c.want)
	}
	if after := countryState(t, pool); after != before {
		t.Errorf("rejected corrections changed the countries:\n before %s\n after  %s", before, after)
	}
}

// Criterion 5, and an address etag sent to a country write.
func TestCountryEtag(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	c := create(t, w, "ZY", "Otherland")
	read := c.GetEtag()

	// Adding a name doesn't make it stale.
	if _, err := w.AddCountryName(ctx, withTrace(&addressesv1.AddCountryNameRequest{CountryId: c.GetId(), Name: "Otherlandia"})); err != nil {
		t.Fatal(err)
	}
	res, err := w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: c.GetId(), Fields: fields(nil, new("Other Land")), UpdateMask: mask("name"), Etag: &read,
	}))
	if err != nil {
		t.Fatalf("correct with the etag read after create: %v", err)
	}
	if res.Msg.GetCountry().GetEtag() == read {
		t.Error("the correction didn't change the etag")
	}

	before := countryState(t, pool)
	_, err = w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: c.GetId(), Fields: fields(new("ZX"), nil), UpdateMask: mask("code"), Etag: &read,
	}))
	wantCode(t, "correct with a stale etag", err, connect.CodeAborted)
	_, err = w.DeleteCountry(ctx, withTrace(&addressesv1.DeleteCountryRequest{CountryId: c.GetId(), Etag: &read}))
	wantCode(t, "delete with a stale etag", err, connect.CodeAborted)

	addressEtag := etag.Encode(etag.KindAddress, nil, time.Now())
	_, err = w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: c.GetId(), Fields: fields(new("ZX"), nil), UpdateMask: mask("code"), Etag: &addressEtag,
	}))
	wantCode(t, "correct with an address etag", err, connect.CodeInvalidArgument)
	if after := countryState(t, pool); after != before {
		t.Errorf("rejected writes changed the countries:\n before %s\n after  %s", before, after)
	}

	// Without one, the last write wins.
	_, err = w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: c.GetId(), Fields: fields(new("ZX"), nil), UpdateMask: mask("code"),
	}))
	wantCode(t, "correct without an etag", err, codeOK)
}

// Criterion 6.
func TestDeleteCountry(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	del := func(id string) error {
		_, err := w.DeleteCountry(ctx, withTrace(&addressesv1.DeleteCountryRequest{CountryId: id}))
		return err
	}

	before := countryState(t, pool)
	err := del(zzID)
	wantCode(t, "delete ZZ", err, connect.CodeFailedPrecondition)
	if err != nil {
		msg := err.Error()
		// 21 fixture addresses: 10 named, and more.
		if !strings.Contains(msg, "ZZ-FX") || !strings.Contains(msg, "and more") {
			t.Errorf("refusal %q doesn't name ZZ-FX, and more addresses", msg)
		}
		if n := strings.Count(msg, tu.AddressPrefix+"-"); n != 10 {
			t.Errorf("refusal names %d addresses, want 10: %s", n, msg)
		}
		// The wording the shared referrer check keeps for countries.
		const prefix = "failed_precondition: cannot delete country ZZ: it is referred to by administrative area ZZ-FX; address "
		if !strings.HasPrefix(msg, prefix) {
			t.Errorf("refusal %q doesn't start %q", msg, prefix)
		}
	}
	if after := countryState(t, pool); after != before {
		t.Error("a refused delete changed the countries")
	}

	// A country with names and nothing else.
	c := create(t, w, "ZY", "Otherland")
	if _, err := w.AddCountryName(ctx, withTrace(&addressesv1.AddCountryNameRequest{CountryId: c.GetId(), Name: "Otherlandia"})); err != nil {
		t.Fatal(err)
	}
	if err := del(c.GetId()); err != nil {
		t.Fatalf("delete ZY: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM core.countries WHERE code = 'ZY')
		     + (SELECT count(*) FROM core.country_names WHERE name IN ('Otherland', 'Otherlandia'))`).Scan(&left); err != nil || left != 0 {
		t.Errorf("after deleting ZY, %d rows left (%v); want none", left, err)
	}
	wantCode(t, "a repeated delete", del(c.GetId()), connect.CodeNotFound)
	wantCode(t, "a malformed ID", del("zy"), connect.CodeInvalidArgument)

	// A country only an old version of an address refers to: address 1 moves
	// to it, without its area (which is ZZ's), and back.
	x := create(t, w, "ZX", "Formerland")
	for _, sql := range []string{
		`UPDATE core.address_attributes SET administrative_area_id = NULL, country_id = (SELECT country_id FROM core.countries WHERE code = 'ZX')
		 WHERE address_id = (SELECT address_id FROM core.addresses WHERE public_id = $1)`,
		`UPDATE core.address_attributes SET country_id = (SELECT country_id FROM core.countries WHERE public_id = '` + zzID + `')
		 WHERE address_id = (SELECT address_id FROM core.addresses WHERE public_id = $1)`,
	} {
		if _, err := pool.Exec(ctx, sql, tu.AddressID(1)); err != nil {
			t.Fatal(err)
		}
	}
	err = del(x.GetId())
	wantCode(t, "delete a country only history refers to", err, connect.CodeFailedPrecondition)
	if err != nil && !strings.Contains(err.Error(), "old version of address "+tu.AddressID(1)) {
		t.Errorf("refusal %q doesn't name address 1's old version", err)
	}
}

// Criterion 7.
func TestCountryNames(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	create(t, w, "ZY", "Otherland")
	add := func(countryID, name string) (*addressesv1.CountryName, error) {
		res, err := w.AddCountryName(ctx, withTrace(&addressesv1.AddCountryNameRequest{CountryId: countryID, Name: name}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetName(), nil
	}
	remove := func(id string) error {
		_, err := w.RemoveCountryName(ctx, withTrace(&addressesv1.RemoveCountryNameRequest{CountryNameId: id}))
		return err
	}

	n, err := add(zzID, "Testlandia")
	if err != nil {
		t.Fatal(err)
	}
	if n.GetId() == "" || n.GetName() != "Testlandia" || n.GetCountryId() != zzID || n.GetOwn() {
		t.Errorf("added %v; want Testlandia in ZZ, not own", n)
	}

	before := countryState(t, pool)
	for _, c := range []struct {
		what, country, name, mention string
		want                         connect.Code
	}{
		{"this country's name in other case", zzID, "TESTLAND", "ZZ", connect.CodeAlreadyExists},
		{"another country's name", zzID, "otherland", "ZY", connect.CodeAlreadyExists},
		{"punctuation only", zzID, "!!", "", connect.CodeInvalidArgument},
		{"too long", zzID, strings.Repeat("x", 201), "", connect.CodeInvalidArgument},
		{"an unknown country", "00000000-0000-0000-0000-000000000000", "Nowhere", "", connect.CodeNotFound},
	} {
		_, err := add(c.country, c.name)
		wantCode(t, c.what, err, c.want)
		if err != nil && c.mention != "" && !strings.Contains(err.Error(), c.mention) {
			t.Errorf("%s: %v doesn't name %s", c.what, err, c.mention)
		}
	}
	if after := countryState(t, pool); after != before {
		t.Error("rejected adds changed the names")
	}

	republic := nameID(t, pool, "Republic of Testland")
	if err := remove(republic); err != nil {
		t.Fatalf("remove Republic of Testland: %v", err)
	}
	wantCode(t, "a repeated remove", remove(republic), connect.CodeNotFound)
	wantCode(t, "remove the own name", remove(nameID(t, pool, "Testland")), connect.CodeFailedPrecondition)
	wantCode(t, "a malformed ID", remove("x"), connect.CodeInvalidArgument)
	want := map[string]bool{"Testland": true, "Testlandia": false}
	if got := names(t, pool, zzID); !maps.Equal(got, want) {
		t.Errorf("ZZ's names = %v; want %v", got, want)
	}
}

// Criterion 8.
func TestCountryWritesTrace(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	version := func() time.Time {
		t.Helper()
		var v time.Time
		if err := pool.QueryRow(ctx, `SELECT system_updated_at FROM core.countries WHERE public_id = $1`, zzID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	before := version()
	if _, err := w.CorrectCountry(ctx, withTrace(&addressesv1.CorrectCountryRequest{
		CountryId: zzID, Fields: fields(new("ZW"), new("New Testland")), UpdateMask: mask("code", "name"),
	})); err != nil {
		t.Fatal(err)
	}
	if !version().After(before) {
		t.Error("system_updated_at didn't move on a correction")
	}
	c := create(t, w, "ZY", "Otherland")
	if _, err := w.AddCountryName(ctx, withTrace(&addressesv1.AddCountryNameRequest{CountryId: c.GetId(), Name: "Otherlandia"})); err != nil {
		t.Fatal(err)
	}

	var traces []string
	rows, err := pool.Query(ctx, `
		SELECT trace_id FROM core.countries WHERE code IN ('ZW', 'ZY')
		UNION ALL
		SELECT trace_id FROM core.country_names WHERE name IN ('New Testland', 'Otherland', 'Otherlandia')`)
	if err != nil {
		t.Fatal(err)
	}
	traces, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(traces) != 5 {
		t.Fatalf("found %d written rows, want 5", len(traces))
	}
	for _, tr := range traces {
		if tr != wantTraceID {
			t.Errorf("trace_id = %q, want %q", tr, wantTraceID)
		}
	}
}

// A rename that makes a name the country's own, committed while a removal of
// that name waits on the country's lock, makes the removal fail
// (docs/archive/country-writes/plan.md, finding 6).
func TestRemoveCountryNameWaitsForRename(t *testing.T) {
	ctx := context.Background()
	w, pool := startAddressWriter(t)
	republic := nameID(t, pool, "Republic of Testland")

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM core.countries WHERE public_id = $1 FOR UPDATE`, zzID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE core.countries SET name = 'Republic of Testland' WHERE public_id = $1`, zzID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := w.RemoveCountryName(ctx, withTrace(&addressesv1.RemoveCountryNameRequest{CountryNameId: republic}))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the removal didn't wait for the rename's lock: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "remove a name a concurrent rename made own", <-done, connect.CodeFailedPrecondition)
}

//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"

	"github.com/civil-labs/civil-os/internal/etag"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the legal bounds, etag and reference IDs on address reads
// (docs/archive/address-writes/spec.md, acceptance criterion 8).

var fixtureStart = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// systemUpdatedAt reads the system_updated_at of address n's attribute row
// starting at from (nil: unbounded below).
func systemUpdatedAt(t *testing.T, pool *pgxpool.Pool, n int, from *time.Time) time.Time {
	t.Helper()
	var v time.Time
	err := pool.QueryRow(context.Background(), `
		SELECT aa.system_updated_at
		FROM core.address_attributes aa JOIN core.addresses a USING (address_id)
		WHERE a.public_id = $1 AND lower(aa.legal_valid_range) IS NOT DISTINCT FROM $2`,
		tu.AddressID(n), from).Scan(&v)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// checkRow checks an address's bounds, and that its etag names the row
// starting at from with version.
func checkRow(t *testing.T, label string, a *addressesv1.Address, from, to *time.Time, version time.Time) {
	t.Helper()
	switch {
	case from == nil && a.LegalValidFrom != nil:
		t.Errorf("%s: legal_valid_from = %v, want unset", label, a.LegalValidFrom.AsTime())
	case from != nil && (a.LegalValidFrom == nil || !a.LegalValidFrom.AsTime().Equal(*from)):
		t.Errorf("%s: legal_valid_from = %v, want %v", label, a.LegalValidFrom, *from)
	}
	switch {
	case to == nil && a.LegalValidTo != nil:
		t.Errorf("%s: legal_valid_to = %v, want unset", label, a.LegalValidTo.AsTime())
	case to != nil && (a.LegalValidTo == nil || !a.LegalValidTo.AsTime().Equal(*to)):
		t.Errorf("%s: legal_valid_to = %v, want %v", label, a.LegalValidTo, *to)
	}
	gotFrom, gotVersion, err := etag.Decode(etag.KindAddress, a.GetEtag())
	if err != nil {
		t.Fatalf("%s: etag %q: %v", label, a.GetEtag(), err)
	}
	if (gotFrom == nil) != (from == nil) || (from != nil && !gotFrom.Equal(*from)) {
		t.Errorf("%s: etag names the row starting %v, want %v", label, gotFrom, from)
	}
	if !gotVersion.Equal(version) {
		t.Errorf("%s: etag version %v, want %v", label, gotVersion, version)
	}
}

func TestAddressBoundsAndEtags(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	n := tu.HistoricalAddress
	id := tu.AddressID(n)
	change := tu.HistoryChange

	now := addressesByID(t, r, nil, id)[id]
	checkRow(t, "address 5 now", now, &change, nil, systemUpdatedAt(t, pool, n, &change))
	early := addressesByID(t, r, at(beforeHistory), id)[id]
	checkRow(t, "address 5 at 2022", early, &fixtureStart, &change, systemUpdatedAt(t, pool, n, &fixtureStart))
	if now.GetEtag() == early.GetEtag() {
		t.Errorf("both rows have etag %q", now.GetEtag())
	}

	if got, want := now.GetCountry().GetId(), tu.FixtureID(tu.CountryPrefix, 1); got != want {
		t.Errorf("country id = %q, want %q", got, want)
	}
	if got, want := now.GetAdministrativeArea().GetId(), tu.FixtureID(tu.AdministrativeAreaPrefix, 1); got != want {
		t.Errorf("administrative area id = %q, want %q", got, want)
	}

	// An update to the current row changes its etag, through the history
	// trigger, and leaves the earlier row's alone.
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.address_attributes aa SET postal_code = 'ZZ001'
		FROM core.addresses a
		WHERE a.address_id = aa.address_id AND a.public_id = $1 AND lower(aa.legal_valid_range) = $2`,
		id, change); err != nil {
		t.Fatal(err)
	}
	after := addressesByID(t, r, nil, id)[id]
	if after.GetEtag() == now.GetEtag() {
		t.Errorf("current etag unchanged by an update: %q", after.GetEtag())
	}
	checkRow(t, "address 5 now, updated", after, &change, nil, systemUpdatedAt(t, pool, n, &change))
	if got := addressesByID(t, r, at(beforeHistory), id)[id].GetEtag(); got != early.GetEtag() {
		t.Errorf("2022 etag changed from %q to %q by an update to the current row", early.GetEtag(), got)
	}
}

// A row unbounded below has no legal_valid_from, and its etag says so
// (docs/archive/address-writes/plan.md, finding 3).
func TestAddressUnboundedStart(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	n := 3
	id := tu.AddressID(n)
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.address_attributes aa SET legal_valid_range = tstzrange(NULL, NULL)
		FROM core.addresses a
		WHERE a.address_id = aa.address_id AND a.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	r := startReaderOn(t, pool)

	a := addressesByID(t, r, at(time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)), id)[id]
	if a == nil {
		t.Fatal("address 3 missing in 1900 with an unbounded row")
	}
	checkRow(t, "address 3 unbounded", a, nil, nil, systemUpdatedAt(t, pool, n, nil))
}

// The country and administrative area are optional, so an address without
// them has neither, and still has its bounds and etag.
func TestAddressWithoutReferences(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	n := 4
	id := tu.AddressID(n)
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.address_attributes aa SET country_id = NULL, administrative_area_id = NULL
		FROM core.addresses a
		WHERE a.address_id = aa.address_id AND a.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	r := startReaderOn(t, pool)

	a := addressesByID(t, r, nil, id)[id]
	if a.Country != nil || a.AdministrativeArea != nil {
		t.Errorf("address 4 country %v, area %v, want neither", a.Country, a.AdministrativeArea)
	}
	checkRow(t, "address 4", a, &fixtureStart, nil, systemUpdatedAt(t, pool, n, &fixtureStart))
}

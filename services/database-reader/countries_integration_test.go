//go:build integration

package main

import (
	"context"
	"maps"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Country and administrative area reads
// (docs/archive/countries-and-administrative-areas/spec.md, criteria 5 and 6).

var (
	zzID   = tu.FixtureID(tu.CountryPrefix, 1)
	zzFXID = tu.FixtureID(tu.AdministrativeAreaPrefix, 1)
)

func TestGetCountries(t *testing.T) {
	r := startReader(t)
	res, err := r.addresses.GetCountries(context.Background(), connect.NewRequest(&addressesv1.GetCountriesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	zz := res.Msg.GetCountries()[zzID]
	if zz.GetId() != zzID || zz.GetCode() != "ZZ" || zz.GetName() != "Testland" {
		t.Errorf("countries[%s] = %v; want ZZ, Testland", zzID, zz)
	}
}

func TestGetAdministrativeAreas(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)

	// A country with no areas. Every area has a country
	// (docs/archive/address-area-country-constraint/spec.md).
	var emptyID string
	if err := pool.QueryRow(ctx, `INSERT INTO core.countries (code, name, trace_id)
		VALUES ('YY', 'Emptyland', 'test') RETURNING public_id::text`).Scan(&emptyID); err != nil {
		t.Fatal(err)
	}

	areas := func(countryID string) (map[string]*addressesv1.AdministrativeArea, error) {
		res, err := r.addresses.GetAdministrativeAreas(ctx, connect.NewRequest(&addressesv1.GetAdministrativeAreasRequest{CountryId: countryID}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetAdministrativeAreas(), nil
	}

	got, err := areas(zzID)
	if err != nil {
		t.Fatal(err)
	}
	fx := got[zzFXID]
	if len(got) != 1 || fx.GetId() != zzFXID || fx.GetCode() != "ZZ-FX" || fx.GetName() != "Fixture Province" || fx.GetCountryId() != zzID {
		t.Errorf("ZZ's areas = %v; want only ZZ-FX, in ZZ", got)
	}

	if got, err := areas(emptyID); err != nil || len(got) != 0 {
		t.Errorf("YY's areas = %v, %v; want none", got, err)
	}

	for _, c := range []struct {
		name, id string
		want     connect.Code
	}{
		{"unknown UUID", "00000000-0000-0000-0000-000000000000", connect.CodeNotFound},
		{"empty", "", connect.CodeInvalidArgument},
		{"malformed", "not-a-uuid", connect.CodeInvalidArgument},
	} {
		if _, err := areas(c.id); connect.CodeOf(err) != c.want {
			t.Errorf("%s country_id: got %v, want %v", c.name, err, c.want)
		}
	}
}

func TestGetCountriesByName(t *testing.T) {
	r := startReader(t)
	names := []string{"Testland", "republic of testland!", "Atlantis"}
	res, err := r.addresses.GetCountriesByName(context.Background(), connect.NewRequest(&addressesv1.GetCountriesByNameRequest{Names: names}))
	if err != nil {
		t.Fatal(err)
	}
	got := res.Msg.GetCountries()
	for _, name := range names[:2] {
		if c := got[name]; c.GetId() != zzID || c.GetCode() != "ZZ" || c.GetName() != "Testland" {
			t.Errorf("countries[%q] = %v; want ZZ, Testland", name, c)
		}
	}
	if len(got) != 2 {
		t.Errorf("got %d names, want 2 (Atlantis absent): %v", len(got), got)
	}
}

// An address's area carries the area's own country.
func TestAddressAreaCountry(t *testing.T) {
	r := startReader(t)
	id := tu.AddressID(1)
	res, err := r.addresses.GetAddressesById(context.Background(), connect.NewRequest(&addressesv1.GetAddressesByIdRequest{AddressIds: []string{id}}))
	if err != nil {
		t.Fatal(err)
	}
	ar := res.Msg.GetAddresses()[id].GetAdministrativeArea()
	if ar.GetId() != zzFXID || ar.GetCountryId() != zzID {
		t.Errorf("address 1's area = %v; want ZZ-FX with country %s", ar, zzID)
	}
}

// Every Country read carries the same etag, encoding system_updated_at, and an
// update changes it (docs/archive/country-writes/spec.md, criterion 9).
func TestCountryEtags(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)

	etags := func() []string {
		t.Helper()
		all, err := r.addresses.GetCountries(ctx, connect.NewRequest(&addressesv1.GetCountriesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		byName, err := r.addresses.GetCountriesByName(ctx, connect.NewRequest(&addressesv1.GetCountriesByNameRequest{Names: []string{"Testland"}}))
		if err != nil {
			t.Fatal(err)
		}
		id := tu.AddressID(1)
		addr, err := r.addresses.GetAddressesById(ctx, connect.NewRequest(&addressesv1.GetAddressesByIdRequest{AddressIds: []string{id}}))
		if err != nil {
			t.Fatal(err)
		}
		if c := addr.Msg.GetAddresses()[id].GetCountry(); c.GetId() != zzID {
			t.Fatalf("address 1's country = %v; want ZZ", c)
		}
		return []string{
			all.Msg.GetCountries()[zzID].GetEtag(),
			byName.Msg.GetCountries()["Testland"].GetEtag(),
			addr.Msg.GetAddresses()[id].GetCountry().GetEtag(),
		}
	}

	before := etags()
	var version time.Time
	if err := pool.QueryRow(ctx, `SELECT system_updated_at FROM core.countries WHERE public_id = $1`, zzID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	for i, e := range before {
		v, err := etag.DecodeVersion(etag.KindCountry, e)
		if err != nil || !v.Equal(version.Truncate(time.Microsecond)) {
			t.Errorf("etag %d = %q, decodes to %v, %v; want %v", i, e, v, err, version)
		}
	}

	if _, err := pool.Exec(ctx, `UPDATE core.countries SET name = name WHERE public_id = $1`, zzID); err != nil {
		t.Fatal(err)
	}
	after := etags()
	for i := range after {
		if after[i] == before[i] || after[i] != after[0] {
			t.Errorf("after an update, etag %d = %q; want a new one shared by every read (before: %q)", i, after[i], before[i])
		}
	}
}

// docs/archive/administrative-area-writes/spec.md, Etag and criterion 11: every
// AdministrativeArea read carries one etag, of the area's kind.
func TestAdministrativeAreaEtags(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)

	etags := func() []string {
		t.Helper()
		areas, err := r.addresses.GetAdministrativeAreas(ctx, connect.NewRequest(&addressesv1.GetAdministrativeAreasRequest{CountryId: zzID}))
		if err != nil {
			t.Fatal(err)
		}
		id := tu.AddressID(1)
		addr, err := r.addresses.GetAddressesById(ctx, connect.NewRequest(&addressesv1.GetAddressesByIdRequest{AddressIds: []string{id}}))
		if err != nil {
			t.Fatal(err)
		}
		if a := addr.Msg.GetAddresses()[id].GetAdministrativeArea(); a.GetId() != zzFXID {
			t.Fatalf("address 1's area = %v; want ZZ-FX", a)
		}
		return []string{
			areas.Msg.GetAdministrativeAreas()[zzFXID].GetEtag(),
			addr.Msg.GetAddresses()[id].GetAdministrativeArea().GetEtag(),
		}
	}

	before := etags()
	var version time.Time
	if err := pool.QueryRow(ctx, `SELECT system_updated_at FROM core.administrative_areas WHERE public_id = $1`, zzFXID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	for i, e := range before {
		v, err := etag.DecodeVersion(etag.KindAdministrativeArea, e)
		if err != nil || !v.Equal(version.Truncate(time.Microsecond)) {
			t.Errorf("etag %d = %q, decodes to %v, %v; want %v", i, e, v, err, version)
		}
		if _, err := etag.DecodeVersion(etag.KindCountry, e); err == nil {
			t.Errorf("etag %d = %q decodes as a country's", i, e)
		}
	}

	if _, err := pool.Exec(ctx, `UPDATE core.administrative_areas SET name = name WHERE public_id = $1`, zzFXID); err != nil {
		t.Fatal(err)
	}
	after := etags()
	for i := range after {
		if after[i] == before[i] || after[i] != after[0] {
			t.Errorf("after an update, etag %d = %q; want a new one shared by every read (before: %q)", i, after[i], before[i])
		}
	}
}

// docs/archive/country-writes/spec.md, GetCountryNames and criterion 9.
func TestGetCountryNames(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)

	names := func(countryID string) (map[string]bool, error) {
		res, err := r.addresses.GetCountryNames(ctx, connect.NewRequest(&addressesv1.GetCountryNamesRequest{CountryId: countryID}))
		if err != nil {
			return nil, err
		}
		out := make(map[string]bool)
		for id, n := range res.Msg.GetNames() {
			if n.GetId() != id || n.GetCountryId() != countryID {
				t.Errorf("names[%s] = %v; want its own id and country %s", id, n, countryID)
			}
			out[n.GetName()] = n.GetOwn()
		}
		return out, nil
	}

	got, err := names(zzID)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"Testland": true, "Republic of Testland": false}; !maps.Equal(got, want) {
		t.Errorf("ZZ's names (name: own) = %v; want %v", got, want)
	}

	// A country whose own name a loader didn't list.
	var otherID string
	if err := pool.QueryRow(ctx, `
		WITH c AS (INSERT INTO core.countries (code, name, trace_id)
		           VALUES ('ZY', 'Otherland', 'test') RETURNING country_id, public_id)
		INSERT INTO core.country_names (country_id, name, trace_id)
		SELECT country_id, 'Other Land Republic', 'test' FROM c
		RETURNING (SELECT public_id::text FROM c)`).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	if got, err := names(otherID); err != nil || !maps.Equal(got, map[string]bool{"Other Land Republic": false}) {
		t.Errorf("ZY's names = %v, %v; want one, not own", got, err)
	}

	// Case, punctuation and spacing don't matter to own.
	if _, err := pool.Exec(ctx, `UPDATE core.countries SET name = 'other-land  REPUBLIC' WHERE public_id = $1`, otherID); err != nil {
		t.Fatal(err)
	}
	if got, err := names(otherID); err != nil || !got["Other Land Republic"] {
		t.Errorf("ZY's names after renaming to a spelling of its listed name = %v, %v; want it own", got, err)
	}

	for _, c := range []struct {
		name, id string
		want     connect.Code
	}{
		{"unknown UUID", "00000000-0000-0000-0000-000000000000", connect.CodeNotFound},
		{"empty", "", connect.CodeInvalidArgument},
		{"malformed", "not-a-uuid", connect.CodeInvalidArgument},
	} {
		if _, err := names(c.id); connect.CodeOf(err) != c.want {
			t.Errorf("%s country_id: got %v, want %v", c.name, err, c.want)
		}
	}
}

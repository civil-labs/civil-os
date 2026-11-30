//go:build integration

package main

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Country and administrative area reads
// (docs/countries-and-administrative-areas/spec.md, criteria 5 and 6).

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

	// A country with no areas, and an area with no country.
	var emptyID string
	if err := pool.QueryRow(ctx, `INSERT INTO core.countries (code, name, trace_id)
		VALUES ('YY', 'Emptyland', 'test') RETURNING public_id::text`).Scan(&emptyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO core.administrative_areas (code, name, trace_id)
		VALUES ('NC', 'No Country', 'test')`); err != nil {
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

//go:build integration

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// TestAddressAreaCountry checks that a write's administrative area belongs
// to its country (docs/archive/countries-and-administrative-areas/spec.md,
// "Writer check", criterion 9), that an area with no country is rejected,
// and that SQL can't store a mismatch either
// (docs/archive/address-area-country-constraint/spec.md, criteria 1 and 5).
func TestAddressAreaCountry(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()

	zz := tu.FixtureID(tu.CountryPrefix, 1)
	zzFX := tu.FixtureID(tu.AdministrativeAreaPrefix, 1)
	var yy, noCountryArea string
	if err := pool.QueryRow(ctx, `INSERT INTO core.countries (code, name, trace_id)
		VALUES ('YY', 'Otherland', 'test') RETURNING public_id::text`).Scan(&yy); err != nil {
		t.Fatal(err)
	}
	// The schema can't hold an area with no country. This test's own
	// database drops the rule to make one, so the writer's check is seen.
	if _, err := pool.Exec(ctx, `ALTER TABLE core.administrative_areas ALTER COLUMN country_id DROP NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO core.administrative_areas (code, name, trace_id)
		VALUES ('NC', 'No Country', 'test') RETURNING public_id::text`).Scan(&noCountryArea); err != nil {
		t.Fatal(err)
	}

	create := func(country, area *string) error {
		_, err := c.CreateAddress(ctx, withTrace(&addressesv1.CreateAddressRequest{
			Fields: &addressesv1.AddressFields{
				AddressLine_1: ptr("1 Check Way"), CountryId: country, AdministrativeAreaId: area,
			},
			EffectiveFrom: timestamppb.New(y2020),
		}))
		return err
	}
	// rejected checks err is InvalidArgument and names both codes.
	rejected := func(label string, err error, codes ...string) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v, want InvalidArgument", label, err)
			return
		}
		for _, code := range codes {
			if !strings.Contains(err.Error(), code) {
				t.Errorf("%s: error %q doesn't name %s", label, err, code)
			}
		}
	}

	if err := create(&zz, &zzFX); err != nil {
		t.Errorf("create in ZZ with ZZ-FX: %v", err)
	}
	rejected("create in YY with ZZ-FX", create(&yy, &zzFX), "(ZZ-FX) belongs to ZZ, not YY")
	rejected("create with no country and ZZ-FX", create(nil, &zzFX), "(ZZ-FX) belongs to ZZ, not no country")
	rejected("create in YY with an area that has no country", create(&yy, &noCountryArea), "(NC) has no country")
	rejected("create with no country and an area that has no country", create(nil, &noCountryArea), "(NC) has no country")
	if err := create(&yy, nil); err != nil {
		t.Errorf("create with no area: %v", err)
	}

	// Corrections and changes of country_id alone, on an address in ZZ-FX,
	// are checked against the area they keep. A rejected write changes nothing.
	id := tu.AddressID(1)
	before := snapshot(t, pool, id)
	_, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{CountryId: &yy}, UpdateMask: mask("country_id"),
	}))
	rejected("correct country_id to YY", err, "ZZ-FX", "not YY")
	_, err = c.ChangeAddress(ctx, withTrace(&addressesv1.ChangeAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{CountryId: &yy}, UpdateMask: mask("country_id"),
		EffectiveFrom: timestamppb.New(y2023.AddDate(1, 0, 0)),
	}))
	rejected("change country_id to YY", err, "ZZ-FX", "not YY")
	if after := snapshot(t, pool, id); after != before {
		t.Errorf("a rejected write changed the address:\nbefore %s\nafter  %s", before, after)
	}

	// SQL can't make the mismatch the writer refuses.
	_, err = pool.Exec(ctx, `UPDATE core.address_attributes SET country_id = c.country_id
		FROM core.addresses a, core.countries c
		WHERE a.address_id = address_attributes.address_id AND a.public_id = $1 AND c.public_id = $2`, id, yy)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgForeignKeyViolation || pgErr.ConstraintName != fkAddressAreaCountry {
		t.Errorf("SQL update of address 1 to YY: got %v, want a violation of %s", err, fkAddressAreaCountry)
	}
}

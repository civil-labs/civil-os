//go:build integration

package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for docs/archive/address-area-country-constraint/spec.md.

// The spec's "Before a deployment migrates" queries, which list every row
// that blocks the migration.
var (
	areasWithoutCountryQuery = `
		SELECT administrative_area_id, code, name
		FROM core.administrative_areas
		WHERE country_id IS NULL`
	areaWithoutCountryAddressesQuery = `
		SELECT address_id, legal_valid_range, administrative_area_id
		FROM core.address_attributes
		WHERE administrative_area_id IS NOT NULL AND country_id IS NULL`
	mismatchedAddressesQuery = `
		SELECT aa.address_id, aa.legal_valid_range, c.code AS country, ar.code AS area, arc.code AS area_country
		FROM core.address_attributes aa
		JOIN core.administrative_areas ar ON ar.administrative_area_id = aa.administrative_area_id
		LEFT JOIN core.countries c ON c.country_id = aa.country_id
		LEFT JOIN core.countries arc ON arc.country_id = ar.country_id
		WHERE aa.country_id IS NOT NULL
		  AND ar.country_id IS DISTINCT FROM aa.country_id`
)

// seedAreaCountry adds countries AA (1) and BB (2), area A1 (1) in AA, and
// address 1 with no attribute rows.
func seedAreaCountry(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	mustExec(t, conn, `INSERT INTO core.countries (country_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'AA', 'Alphaland', 'test'), (2, 'BB', 'Betaland', 'test')`)
	mustExec(t, conn, `INSERT INTO core.administrative_areas (administrative_area_id, country_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 1, 'A1', 'Area One', 'test')`)
	mustExec(t, conn, `INSERT INTO core.addresses (address_id, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'test')`)
}

// addressRowSQL inserts an attribute row for address 1 with the given
// country, area and legal range.
const addressRowSQL = `INSERT INTO core.address_attributes
	(address_id, country_id, administrative_area_id, formatted_address, legal_valid_range, trace_id)
	VALUES (1, $1, $2, '1 Test Way', $3::tstzrange, 'test')`

func rowCount(t *testing.T, conn *pgx.Conn, query string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(context.Background(), `SELECT count(*) FROM (`+query+`) q`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// constraintsApplied reports whether any part of the migration is in the
// schema: a NOT NULL area country, or either new constraint.
func constraintsApplied(t *testing.T, conn *pgx.Conn) bool {
	t.Helper()
	var applied bool
	err := conn.QueryRow(context.Background(), `SELECT
		(SELECT attnotnull FROM pg_attribute
		 WHERE attrelid = 'core.administrative_areas'::regclass AND attname = 'country_id')
		OR EXISTS (SELECT 1 FROM pg_constraint
		 WHERE conname IN ('fk_country_id_administrative_area_id', 'chk_address_attributes_area_needs_country'))`).Scan(&applied)
	if err != nil {
		t.Fatal(err)
	}
	return applied
}

// Criterion 6: each kind of blocking row fails the migration and leaves the
// schema as it was, the spec's queries list it, and once it's fixed the
// migration applies.
func TestAreaCountryMigrationBlocks(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup string // SQL that adds the blocking row
		query string // the spec query that lists it
		code  string // the SQLSTATE the migration fails with
		fix   string // SQL that fixes it
	}{
		{
			name:  "an area with no country",
			setup: `INSERT INTO core.administrative_areas (code, name, trace_id) VALUES ('N1', 'Nowhere', 'test')`,
			query: areasWithoutCountryQuery,
			code:  "23502", // not_null_violation
			fix:   `UPDATE core.administrative_areas SET country_id = 2 WHERE code = 'N1'`,
		},
		{
			name: "an address with an area and no country",
			setup: `INSERT INTO core.address_attributes (address_id, administrative_area_id, formatted_address, legal_valid_range, trace_id)
				VALUES (1, 1, '1 Test Way', tstzrange('2020-01-01', NULL), 'test')`,
			query: areaWithoutCountryAddressesQuery,
			code:  "23514", // check_violation
			fix:   `UPDATE core.address_attributes SET country_id = 1 WHERE address_id = 1`,
		},
		{
			name: "a current address in another country than its area",
			setup: `INSERT INTO core.address_attributes (address_id, country_id, administrative_area_id, formatted_address, legal_valid_range, trace_id)
				VALUES (1, 2, 1, '1 Test Way', tstzrange('2020-01-01', NULL), 'test')`,
			query: mismatchedAddressesQuery,
			code:  "23503", // foreign_key_violation
			fix:   `UPDATE core.address_attributes SET country_id = 1 WHERE address_id = 1`,
		},
		{
			name: "a past address row in another country than its area",
			setup: `INSERT INTO core.address_attributes (address_id, country_id, administrative_area_id, formatted_address, legal_valid_range, trace_id)
				VALUES (1, 2, 1, '1 Old Way', tstzrange('2020-01-01', '2023-01-01'), 'test'),
				       (1, 1, 1, '1 Test Way', tstzrange('2023-01-01', NULL), 'test')`,
			query: mismatchedAddressesQuery,
			code:  "23503",
			fix:   `UPDATE core.address_attributes SET country_id = 1 WHERE address_id = 1 AND country_id = 2`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			conn, rest := migrated(t, areaCountryMigration)
			seedAreaCountry(t, conn)
			mustExec(t, conn, c.setup)

			if n := rowCount(t, conn, c.query); n != 1 {
				t.Errorf("the spec's query lists %d rows; want 1", n)
			}
			err := testutil.ExecFiles(ctx, conn, rest[0])
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != c.code {
				t.Fatalf("the migration over a blocking row: got %v; want SQLSTATE %s", err, c.code)
			}
			if constraintsApplied(t, conn) {
				t.Error("the failed migration left part of its change behind")
			}

			mustExec(t, conn, c.fix)
			if n := rowCount(t, conn, c.query); n != 0 {
				t.Errorf("after the fix the spec's query lists %d rows; want 0", n)
			}
			if err := testutil.ExecFiles(ctx, conn, rest[0]); err != nil {
				t.Fatalf("the migration failed after the fix: %v", err)
			}
		})
	}
}

// Criteria 1 to 4, over the finished schema.
func TestAreaCountryConstraints(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	seedAreaCountry(t, conn)

	violates := func(err error, code, constraint string) bool {
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && pgErr.Code == code && (constraint == "" || pgErr.ConstraintName == constraint)
	}
	const (
		notNull    = "23502"
		check      = "23514"
		foreignKey = "23503"
		fk         = "fk_country_id_administrative_area_id"
		chk        = "chk_address_attributes_area_needs_country"
	)

	// Criterion 1: an area in another country, by insert or update.
	_, err := conn.Exec(ctx, addressRowSQL, 2, 1, "[2020-01-01,)")
	if !violates(err, foreignKey, fk) {
		t.Errorf("insert in BB with A1: got %v; want a violation of %s", err, fk)
	}
	mustExec(t, conn, addressRowSQL, 1, 1, "[2020-01-01,)")
	_, err = conn.Exec(ctx, `UPDATE core.address_attributes SET country_id = 2 WHERE address_id = 1`)
	if !violates(err, foreignKey, fk) {
		t.Errorf("update to BB with A1: got %v; want a violation of %s", err, fk)
	}

	// Criterion 2: an area needs a country; a country needs no area.
	mustExec(t, conn, `INSERT INTO core.addresses (address_id, trace_id) OVERRIDING SYSTEM VALUE VALUES (2, 'test'), (3, 'test'), (4, 'test')`)
	_, err = conn.Exec(ctx, `INSERT INTO core.address_attributes
		(address_id, administrative_area_id, formatted_address, legal_valid_range, trace_id)
		VALUES (2, 1, '2 Test Way', tstzrange('2020-01-01', NULL), 'test')`)
	if !violates(err, check, chk) {
		t.Errorf("insert with A1 and no country: got %v; want a violation of %s", err, chk)
	}
	_, err = conn.Exec(ctx, `UPDATE core.address_attributes SET country_id = NULL WHERE address_id = 1`)
	if !violates(err, check, chk) {
		t.Errorf("update to no country with A1: got %v; want a violation of %s", err, chk)
	}
	mustExec(t, conn, `INSERT INTO core.address_attributes
		(address_id, country_id, formatted_address, legal_valid_range, trace_id)
		VALUES (3, 1, '3 Test Way', tstzrange('2020-01-01', NULL), 'test')`)
	mustExec(t, conn, `INSERT INTO core.address_attributes
		(address_id, formatted_address, legal_valid_range, trace_id)
		VALUES (4, '4 Test Way', tstzrange('2020-01-01', NULL), 'test')`)

	// Criterion 3: an area needs a country, on insert and on update.
	_, err = conn.Exec(ctx, `INSERT INTO core.administrative_areas (code, name, trace_id) VALUES ('N1', 'Nowhere', 'test')`)
	if !violates(err, notNull, "") {
		t.Errorf("insert an area with no country: got %v; want a not-null violation", err)
	}
	_, err = conn.Exec(ctx, `UPDATE core.administrative_areas SET country_id = NULL WHERE administrative_area_id = 1`)
	if !violates(err, notNull, "") {
		t.Errorf("update an area to no country: got %v; want a not-null violation", err)
	}

	// Criterion 4: with the key deferred, an area and its address move to BB
	// together. Moving the area alone fails at COMMIT.
	moveArea := func(withAddress bool) error {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SET CONSTRAINTS fk_country_id_administrative_area_id DEFERRED`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE core.administrative_areas SET country_id = 2 WHERE administrative_area_id = 1`); err != nil {
			return err
		}
		if withAddress {
			if _, err := tx.Exec(ctx, `UPDATE core.address_attributes SET country_id = 2 WHERE administrative_area_id = 1`); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}
	if err := moveArea(false); !violates(err, foreignKey, fk) {
		t.Errorf("move A1 alone, deferred: got %v; want a violation of %s at COMMIT", err, fk)
	}
	if err := moveArea(true); err != nil {
		t.Errorf("move A1 and its address together, deferred: %v", err)
	}
	var country int
	if err := conn.QueryRow(ctx, `SELECT country_id FROM core.address_attributes WHERE address_id = 1`).Scan(&country); err != nil || country != 2 {
		t.Errorf("address 1's country = %d, %v; want 2", country, err)
	}
}

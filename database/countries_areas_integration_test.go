//go:build integration

package database_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the country and administrative area schema
// (docs/countries-and-administrative-areas/spec.md, acceptance criteria 1-4,
// 7 and 10).

// migrated returns a connection to an empty database with the migrations
// applied: all of them, or only those before the country and area change
// when before is true. It also returns the files not yet applied.
func migrated(t *testing.T, before bool) (*pgx.Conn, []string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, testutil.EmptyDatabase(t).URL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })

	files, err := testutil.MigrationFiles()
	if err != nil {
		t.Fatal(err)
	}
	split := len(files)
	if before {
		split = -1
		for i, f := range files {
			sql, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(sql), `CREATE TABLE "core"."country_names"`) {
				split = i
				break
			}
		}
		if split < 0 {
			t.Fatal("no migration creates core.country_names")
		}
	}
	if err := testutil.ExecFiles(ctx, conn, files[:split]...); err != nil {
		t.Fatal(err)
	}
	return conn, files[split:]
}

func mustExec(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// uniqueViolation reports whether err is a unique violation (23505).
func uniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Criterion 1: rows loaded before the migration, with fixed IDs, survive it
// unchanged, and the migration adds none.
func TestCountryAreaMigrationKeepsRows(t *testing.T) {
	ctx := context.Background()
	conn, rest := migrated(t, true)

	mustExec(t, conn, `INSERT INTO core.countries (country_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'AA', 'Alphaland', 'test'), (185, 'BB', 'Betaland', 'test')`)
	mustExec(t, conn, `INSERT INTO core.administrative_areas (administrative_area_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'A1', 'Area One', 'test'), (17, 'A2', 'Area Two', 'test')`)

	snapshot := func() string {
		t.Helper()
		var s string
		err := conn.QueryRow(ctx, `SELECT
			(SELECT string_agg(format('%s|%s|%s|%s', country_id, public_id, code, name), ',' ORDER BY country_id) FROM core.countries)
			|| ';' ||
			(SELECT string_agg(format('%s|%s|%s|%s', administrative_area_id, public_id, code, name), ',' ORDER BY administrative_area_id) FROM core.administrative_areas)`).Scan(&s)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()

	if err := testutil.ExecFiles(ctx, conn, rest...); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(); after != before {
		t.Errorf("rows changed:\nbefore %s\nafter  %s", before, after)
	}
	var withCountry, names int
	if err := conn.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM core.administrative_areas WHERE country_id IS NOT NULL),
		(SELECT count(*) FROM core.country_names)`).Scan(&withCountry, &names); err != nil {
		t.Fatal(err)
	}
	if withCountry != 0 || names != 0 {
		t.Errorf("the migration set %d areas' country and added %d names; want 0 and 0", withCountry, names)
	}
}

// Criterion 2: generated IDs start at 1000 and 10000.
func TestCountryAreaIdentityStarts(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, false)

	var country, area int64
	if err := conn.QueryRow(ctx, `INSERT INTO core.countries (code, name, trace_id)
		VALUES ('AA', 'Alphaland', 'test') RETURNING country_id`).Scan(&country); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `INSERT INTO core.administrative_areas (code, name, trace_id)
		VALUES ('A1', 'Area One', 'test') RETURNING administrative_area_id`).Scan(&area); err != nil {
		t.Fatal(err)
	}
	if country != 1000 || area != 10000 {
		t.Errorf("generated IDs %d and %d; want 1000 and 10000", country, area)
	}
}

// Criteria 3 and 4: codes are unique, areas' within their country, and a
// normalized name finds at most one country.
func TestCountryAreaUniqueness(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, false)

	mustExec(t, conn, `INSERT INTO core.countries (country_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'AA', 'Alphaland', 'test'), (2, 'BB', 'Betaland', 'test')`)
	mustExec(t, conn, `INSERT INTO core.administrative_areas (country_id, code, name, trace_id)
		VALUES (1, 'X1', 'Alpha X1', 'test'), (2, 'X1', 'Beta X1', 'test'), (NULL, 'N1', 'Nowhere', 'test')`)
	mustExec(t, conn, `INSERT INTO core.country_names (country_id, name, trace_id) VALUES (1, 'Alphaland', 'test')`)

	for _, c := range []struct{ what, sql string }{
		{"a second country with code AA", `INSERT INTO core.countries (code, name, trace_id) VALUES ('AA', 'Other', 'test')`},
		{"a second X1 in country 1", `INSERT INTO core.administrative_areas (country_id, code, name, trace_id) VALUES (1, 'X1', 'Other', 'test')`},
		{"a second N1 with no country", `INSERT INTO core.administrative_areas (country_id, code, name, trace_id) VALUES (NULL, 'N1', 'Other', 'test')`},
		{"ALPHALAND! for another country", `INSERT INTO core.country_names (country_id, name, trace_id) VALUES (2, 'ALPHALAND!', 'test')`},
		{"ALPHALAND! for the same country", `INSERT INTO core.country_names (country_id, name, trace_id) VALUES (1, 'ALPHALAND!', 'test')`},
	} {
		if _, err := conn.Exec(ctx, c.sql); !uniqueViolation(err) {
			t.Errorf("%s: got %v, want a unique violation", c.what, err)
		}
	}
}

// Criterion 10: an update moves system_updated_at even when it doesn't set it.
func TestReferenceRowsTouchSystemUpdatedAt(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, false)

	mustExec(t, conn, `INSERT INTO core.countries (country_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'AA', 'Alphaland', 'test')`)
	mustExec(t, conn, `INSERT INTO core.administrative_areas (country_id, code, name, trace_id) VALUES (1, 'X1', 'Alpha X1', 'test')`)
	mustExec(t, conn, `INSERT INTO core.country_names (country_id, name, trace_id) VALUES (1, 'Alphaland', 'test')`)

	for _, table := range []string{"countries", "administrative_areas", "country_names"} {
		var inserted time.Time
		if err := conn.QueryRow(ctx, `SELECT system_updated_at FROM core.`+table).Scan(&inserted); err != nil {
			t.Fatal(err)
		}
		// Each statement is its own transaction, so now() moves on.
		var updated time.Time
		if err := conn.QueryRow(ctx, `UPDATE core.`+table+` SET name = name || ' (renamed)'
			RETURNING system_updated_at`).Scan(&updated); err != nil {
			t.Fatal(err)
		}
		if !updated.After(inserted) {
			t.Errorf("%s: system_updated_at %v after the update, not later than %v", table, updated, inserted)
		}
	}
}

// Criterion 7's IDs, and the fixtures' links.
func TestCountryAreaFixtures(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)

	var country, area, areaCountry int64
	var names int
	err := pool.QueryRow(ctx, `SELECT c.country_id, a.administrative_area_id, a.country_id,
		(SELECT count(*) FROM core.country_names n WHERE n.country_id = c.country_id)
		FROM core.countries c, core.administrative_areas a
		WHERE c.public_id = $1::uuid AND a.public_id = $2::uuid`,
		testutil.FixtureID(testutil.CountryPrefix, 1), testutil.FixtureID(testutil.AdministrativeAreaPrefix, 1),
	).Scan(&country, &area, &areaCountry, &names)
	if err != nil {
		t.Fatal(err)
	}
	if country != 1000 || area != 10000 || areaCountry != country || names != 2 {
		t.Errorf("ZZ is %d, ZZ-FX is %d in country %d, and ZZ has %d names; want 1000, 10000 in 1000, and 2",
			country, area, areaCountry, names)
	}
}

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

// Tests for docs/neighborhood-writes/spec.md, criterion 13.

const (
	// The first of the two migrations drops the old assignment tables.
	neighborhoodsMigration = `DROP TABLE "core"."parcel_neighborhood_definitions"`

	// The spec's script, run before migrating.
	neighborhoodsPreMigrationScript = `
BEGIN;
DELETE FROM core.parcel_neighborhood_definitions;
DELETE FROM core.neighborhoods;
DELETE FROM core.neighborhood_definitions WHERE NOT is_legal;
ALTER TABLE core.neighborhood_definitions_history DISABLE TRIGGER history_immutable;
DELETE FROM core.neighborhood_definitions_history WHERE NOT is_legal;
ALTER TABLE core.neighborhood_definitions_history ENABLE TRIGGER history_immutable;
COMMIT;`

	// The spec's query listing definition names that would clash.
	definitionNameClashQuery = `
SELECT core.normalize_name(name) AS normalized,
       array_agg(public_id::text || ' ' || quote_literal(name)) AS rows
FROM core.neighborhood_definitions GROUP BY 1 HAVING count(*) > 1`
)

// migratedBeforeNeighborhoods returns a database on the old schema, seeded,
// and the two neighborhood migrations: the first two from the change on.
// Later migrations aren't applied.
func migratedBeforeNeighborhoods(t *testing.T) (*pgx.Conn, [2]string) {
	t.Helper()
	conn, rest := migrated(t, neighborhoodsMigration)
	if len(rest) < 2 {
		t.Fatalf("%d migrations from the neighborhood change on; want at least its 2", len(rest))
	}
	// Two definitions, one non-legal, renamed so it has a history row. Three
	// neighborhoods, North under both definitions. Legal and non-legal
	// assignments, one non-legal with a range, and a legal one changed so
	// it has a history row.
	mustExec(t, conn, `
		INSERT INTO core.parcels (trace_id) VALUES ('test'), ('test');
		INSERT INTO core.neighborhood_definitions (name, is_legal, trace_id)
		VALUES ('Fixture districts', true, 'test'), ('Fixture market areas', false, 'test');
		UPDATE core.neighborhood_definitions SET name = 'Fixture markets' WHERE neighborhood_definition_id = 2;
		INSERT INTO core.neighborhoods (name, trace_id)
		VALUES ('North Fixture', 'test'), ('South Fixture', 'test'), ('Market A', 'test');
		INSERT INTO core.parcel_neighborhood_definitions
			(parcel_id, neighborhood_id, neighborhood_definition_id, is_legal, legal_valid_range, trace_id)
		VALUES (1, 1, 1, true, '[2020-01-01,)', 'test'),
		       (2, 2, 1, true, '[2020-01-01,)', 'test'),
		       (1, 1, 2, false, NULL, 'test'),
		       (2, 3, 2, false, '[2020-01-01,2023-01-01)', 'test');
		UPDATE core.parcel_neighborhood_definitions SET legal_valid_range = '[2020-01-01,2025-01-01)'
		WHERE parcel_neighborhood_definition_id = 1`)
	return conn, [2]string{rest[0], rest[1]}
}

func migrationFails(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("the second migration: got %v; want SQLSTATE %s", err, code)
	}
}

// secondMigrationApplied reports whether any part of the second migration
// is in the schema: the new assignment table, or definitions without
// is_legal.
func secondMigrationApplied(t *testing.T, conn *pgx.Conn) bool {
	t.Helper()
	var table, isLegal bool
	if err := conn.QueryRow(context.Background(), `
		SELECT to_regclass('core.parcel_neighborhoods') IS NOT NULL,
		       EXISTS (SELECT FROM information_schema.columns
		               WHERE table_schema = 'core' AND table_name = 'neighborhood_definitions' AND column_name = 'is_legal')`,
	).Scan(&table, &isLegal); err != nil {
		t.Fatal(err)
	}
	return table || !isLegal
}

func TestNeighborhoodMigrationWithoutScript(t *testing.T) {
	ctx := context.Background()
	conn, files := migratedBeforeNeighborhoods(t)

	if err := testutil.ExecFiles(ctx, conn, files[0]); err != nil {
		t.Fatalf("the first migration: %v", err)
	}
	migrationFails(t, testutil.ExecFiles(ctx, conn, files[1]), "23502") // not_null_violation
	if secondMigrationApplied(t, conn) {
		t.Error("the failed migration left part of its change behind")
	}
}

func TestNeighborhoodMigrationWithScript(t *testing.T) {
	ctx := context.Background()
	conn, files := migratedBeforeNeighborhoods(t)

	mustExec(t, conn, neighborhoodsPreMigrationScript)
	if n := rowCount(t, conn, definitionNameClashQuery); n != 0 {
		t.Errorf("the clash query lists %d names; want 0", n)
	}
	if err := testutil.ExecFiles(ctx, conn, files[0], files[1]); err != nil {
		t.Fatalf("the migrations after the script: %v", err)
	}

	for query, want := range map[string]int{
		`SELECT FROM core.neighborhood_definitions`:                                              1,
		`SELECT FROM core.neighborhood_definitions WHERE name = 'Fixture districts'`:             1,
		`SELECT FROM core.neighborhood_definitions_history WHERE neighborhood_definition_id = 2`: 0,
		`SELECT FROM core.neighborhoods`:                                                         0,
		`SELECT FROM core.parcel_neighborhoods`:                                                  0,
		`SELECT FROM core.parcel_neighborhoods_history`:                                          0,
	} {
		if n := rowCount(t, conn, query); n != want {
			t.Errorf("%s: %d rows; want %d", query, n, want)
		}
	}
	// The guard is back on.
	if _, err := conn.Exec(ctx, `DELETE FROM core.neighborhood_definitions_history`); err == nil {
		t.Error("history_immutable was left off")
	}
}

func TestNeighborhoodMigrationNameClash(t *testing.T) {
	ctx := context.Background()
	conn, files := migratedBeforeNeighborhoods(t)
	mustExec(t, conn, `INSERT INTO core.neighborhood_definitions (name, is_legal, trace_id) VALUES ('FIXTURE DISTRICTS', true, 'test')`)

	mustExec(t, conn, neighborhoodsPreMigrationScript)
	if n := rowCount(t, conn, definitionNameClashQuery); n != 1 {
		t.Errorf("the clash query lists %d names; want 1", n)
	}
	if err := testutil.ExecFiles(ctx, conn, files[0]); err != nil {
		t.Fatalf("the first migration: %v", err)
	}
	migrationFails(t, testutil.ExecFiles(ctx, conn, files[1]), "23505") // unique_violation
	if secondMigrationApplied(t, conn) {
		t.Error("the failed migration left part of its change behind")
	}

	mustExec(t, conn, `UPDATE core.neighborhood_definitions SET name = 'Fixture wards' WHERE name = 'FIXTURE DISTRICTS'`)
	if err := testutil.ExecFiles(ctx, conn, files[1]); err != nil {
		t.Fatalf("the second migration after the rename: %v", err)
	}
}

// The new schema refuses what the spec says it refuses.
func TestNeighborhoodConstraints(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	mustExec(t, conn, `
		INSERT INTO core.parcels (trace_id) VALUES ('test');
		INSERT INTO core.neighborhood_definitions (name, trace_id) VALUES ('Fixture districts', 'test'), ('Fixture wards', 'test');
		INSERT INTO core.neighborhoods (name, neighborhood_definition_id, trace_id)
		VALUES ('North Fixture', 1, 'test'), ('Fixture Ward A', 2, 'test')`)

	for _, c := range []struct {
		name, sql, code string
	}{
		{"a neighborhood without a definition",
			`INSERT INTO core.neighborhoods (name, trace_id) VALUES ('South Fixture', 'test')`, "23502"},
		{"an assignment without a range",
			`INSERT INTO core.parcel_neighborhoods (parcel_id, neighborhood_id, neighborhood_definition_id, trace_id)
			 VALUES (1, 1, 1, 'test')`, "23502"},
		{"an assignment to a neighborhood of another definition",
			`INSERT INTO core.parcel_neighborhoods (parcel_id, neighborhood_id, neighborhood_definition_id, legal_valid_range, trace_id)
			 VALUES (1, 2, 1, '[2020-01-01,)', 'test')`, "23503"},
		{"a second NORTH FIXTURE in definition 1",
			`INSERT INTO core.neighborhoods (name, neighborhood_definition_id, trace_id) VALUES ('NORTH FIXTURE', 1, 'test')`, "23505"},
		{"a definition named FIXTURE DISTRICTS",
			`INSERT INTO core.neighborhood_definitions (name, trace_id) VALUES ('FIXTURE DISTRICTS', 'test')`, "23505"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(ctx, c.sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != c.code {
				t.Errorf("got %v; want SQLSTATE %s", err, c.code)
			}
		})
	}

	mustExec(t, conn, `
		INSERT INTO core.neighborhood_definitions (name, trace_id) VALUES ('Fixture planning areas', 'test');
		INSERT INTO core.neighborhoods (name, neighborhood_definition_id, trace_id)
		SELECT 'North Fixture', neighborhood_definition_id, 'test'
		FROM core.neighborhood_definitions WHERE name = 'Fixture planning areas'`)
}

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

// TestMigrationsApplyToEmptyDatabase applies every migration, in order, to a
// database created from template0.
func TestMigrationsApplyToEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	db := testutil.EmptyDatabase(t)
	conn, err := pgx.Connect(ctx, db.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	files, err := testutil.MigrationFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no migrations found")
	}
	if err := testutil.ExecFiles(ctx, conn, files...); err != nil {
		t.Fatal(err)
	}

	for _, fn := range []string{"core.get_parcel_tiles", "core.get_primary_improvements", "core.search_normalize"} {
		var ok bool
		if err := conn.QueryRow(ctx, "SELECT to_regproc($1) IS NOT NULL", fn).Scan(&ok); err != nil || !ok {
			t.Errorf("function %s missing after migrations (err=%v)", fn, err)
		}
	}

	// Address search (docs/archive/parcel-search/spec.md): pg_trgm lives in the
	// extensions schema, and the trigram index is GIN over the normalised
	// address.
	var trgmSchema string
	if err := conn.QueryRow(ctx, `SELECT n.nspname FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_trgm'`).Scan(&trgmSchema); err != nil {
		t.Errorf("pg_trgm not installed: %v", err)
	} else if trgmSchema != "extensions" {
		t.Errorf("pg_trgm is in schema %q, want extensions", trgmSchema)
	}

	var indexdef string
	if err := conn.QueryRow(ctx, `SELECT indexdef FROM pg_indexes
		WHERE schemaname = 'core' AND tablename = 'address_attributes'
		  AND indexname = 'idx_address_attributes_formatted_address_trgm'`).Scan(&indexdef); err != nil {
		t.Errorf("address search index missing: %v", err)
	} else {
		for _, want := range []string{"USING gin", "search_normalize(formatted_address)", "gin_trgm_ops"} {
			if !strings.Contains(indexdef, want) {
				t.Errorf("address search index %q does not contain %q", indexdef, want)
			}
		}
	}
}

// TestSearchNormalize checks core.search_normalize, which the address search
// applies to both the query and the indexed address.
func TestSearchNormalize(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)

	for _, tc := range []struct {
		in, want *string
	}{
		{ptr("12 Fixture Way"), ptr("12 fixture way")},
		{ptr("12, FIXTURE-way"), ptr("12 fixture way")},
		{ptr("  --12   Fixture__Way!! "), ptr("12 fixture way")},
		{ptr("#4B"), ptr("4b")},
		{ptr("--"), ptr("")},
		{nil, nil}, // STRICT: NULL in, NULL out
	} {
		var got *string
		if err := pool.QueryRow(ctx, "SELECT core.search_normalize($1::text)", tc.in).Scan(&got); err != nil {
			t.Fatalf("search_normalize(%v): %v", show(tc.in), err)
		}
		if show(got) != show(tc.want) {
			t.Errorf("search_normalize(%s) = %s, want %s", show(tc.in), show(got), show(tc.want))
		}
	}

	// The fixtures are too small for the planner to choose the index on its
	// own, so seqscans are disabled for this one transaction.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `EXPLAIN SELECT address_id FROM core.address_attributes
		WHERE core.search_normalize(formatted_address) LIKE '%fixture%'`)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(plan, "\n"); !strings.Contains(joined, "idx_address_attributes_formatted_address_trgm") {
		t.Errorf("LIKE on the normalised address does not use the trigram index:\n%s", joined)
	}
}

// TestNormalizeName checks core.normalize_name and core.trim_space, which
// decide when two lookup names are the same name
// (docs/archive/land-use-writes/spec.md, Normalized names).
func TestNormalizeName(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)

	normalize := func(in *string) *string {
		t.Helper()
		var got *string
		if err := pool.QueryRow(ctx, "SELECT core.normalize_name($1::text)", in).Scan(&got); err != nil {
			t.Fatalf("normalize_name(%s): %v", show(in), err)
		}
		return got
	}
	const nbsp, ideographic = "\u00a0", "\u3000"
	for _, tc := range []struct {
		in, want *string
	}{
		{ptr("  Retail\t"), ptr("retail")},
		{ptr("RETAIL\n"), ptr("retail")},
		{ptr(nbsp + "Retail" + ideographic), ptr("retail")},
		{ptr("STRAßE"), ptr("strasse")},
		{ptr("Single  family"), ptr("single  family")}, // inner spaces kept
		{ptr("Retail."), ptr("retail.")},               // punctuation kept
		{ptr("Café"), ptr("café")},                     // accents kept
		{ptr("Cafe\u0301"), ptr("café")},               // decomposed accents composed
		{ptr(" \t\n" + nbsp), ptr("")},
		{nil, nil}, // STRICT: NULL in, NULL out
	} {
		if got := normalize(tc.in); show(got) != show(tc.want) {
			t.Errorf("normalize_name(%s) = %s, want %s", show(tc.in), show(got), show(tc.want))
		}
	}
	// Names that are the same, and names that aren't.
	for _, pair := range [][2]string{{"STRAßE", "strasse"}, {"ΟΔΟΣ", "οδος"}, {"Café", "Cafe\u0301"}} {
		if a, b := normalize(&pair[0]), normalize(&pair[1]); show(a) != show(b) {
			t.Errorf("%q and %q normalize to %s and %s, want the same", pair[0], pair[1], show(a), show(b))
		}
	}
	for _, pair := range [][2]string{{"Café", "Cafe"}, {"Single family", "Single  family"}, {"Retail", "Retail."}} {
		if a, b := normalize(&pair[0]), normalize(&pair[1]); show(a) == show(b) {
			t.Errorf("%q and %q both normalize to %s, want them distinct", pair[0], pair[1], show(a))
		}
	}

	// Names are unique by it: a land use, land use type or improvement type
	// whose name normalizes like another in its table is refused, by SQL as
	// by the API.
	for _, tc := range []struct{ table, name, index string }{
		{"land_uses", "RETAIL", "idx_land_uses_name_unique"},
		{"land_uses", " single family\t", "idx_land_uses_name_unique"},
		{"land_use_types", "COMMERCIAL", "idx_land_use_types_name_unique"},
		{"improvement_types", "RETAIL BUILDING", "idx_improvement_types_name_unique"},
	} {
		_, err := pool.Exec(ctx, `INSERT INTO core.`+tc.table+` (name, trace_id) VALUES ($1, 'test')`, tc.name)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != tc.index {
			t.Errorf("inserting %q into %s: %v, want a unique violation on %s", tc.name, tc.table, err, tc.index)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO core.land_uses (name, trace_id) VALUES ('Retail.', 'test')`); err != nil {
		t.Errorf("a name that differs by punctuation: %v", err)
	}

	for _, tc := range []struct{ in, want string }{
		{nbsp + " Garden centre\t", "Garden centre"}, // case kept, ends trimmed
		{"Single  family", "Single  family"},
		{"Retail\u200b", "Retail\u200b"}, // zero-width space isn't whitespace
	} {
		var got string
		if err := pool.QueryRow(ctx, "SELECT core.trim_space($1::text)", tc.in).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("trim_space(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func ptr(s string) *string { return &s }

func show(s *string) string {
	if s == nil {
		return "NULL"
	}
	return "\"" + *s + "\""
}

// TestFixturesLoad checks the synthetic dataset loads and has the shape that
// internal/testutil/fixtures.go documents.
func TestFixturesLoad(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)

	var parcels, active, primary int
	err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM core.parcels),
		(SELECT count(*) FROM core.parcels WHERE NOT is_voided),
		(SELECT count(*) FROM core.parcel_improvements pi JOIN core.parcels p USING (parcel_id) WHERE pi.is_primary AND NOT p.is_voided)`).Scan(&parcels, &active, &primary)
	if err != nil {
		t.Fatal(err)
	}
	if parcels != testutil.ParcelCount || active != testutil.ActiveParcelCount || primary != testutil.ImprovedParcels {
		t.Errorf("got %d parcels, %d active, %d primary improvements; want %d, %d, %d",
			parcels, active, primary, testutil.ParcelCount, testutil.ActiveParcelCount, testutil.ImprovedParcels)
	}

	// search_path is set per database, so unqualified names resolve.
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM parcel_attributes").Scan(&n); err != nil {
		t.Fatalf("unqualified table name: %v", err)
	}

	tile := testutil.FixtureTile
	var size int
	if err := pool.QueryRow(ctx, "SELECT length(core.get_parcel_tiles($1, $2, $3))", tile.Z, tile.X, tile.Y).Scan(&size); err != nil {
		t.Fatal(err)
	}
	if size == 0 {
		t.Error("fixture tile is empty")
	}
}

// TestBathroomsRenameKeepsValues applies the migrations up to the full and
// half bathrooms change over a row with bathrooms set, then the rest, and
// checks the count survives as full_bathrooms (docs/archive/full-half-bathrooms/spec.md).
// A migration that dropped and re-added the column would lose it.
func TestBathroomsRenameKeepsValues(t *testing.T) {
	ctx := context.Background()
	db := testutil.EmptyDatabase(t)
	conn, err := pgx.Connect(ctx, db.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	files, err := testutil.MigrationFiles()
	if err != nil {
		t.Fatal(err)
	}
	rename := -1
	for i, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(sql), `RENAME COLUMN "bathrooms" TO "full_bathrooms"`) {
			rename = i
			break
		}
	}
	if rename < 0 {
		t.Fatal("no migration renames bathrooms to full_bathrooms")
	}
	if err := testutil.ExecFiles(ctx, conn, files[:rename]...); err != nil {
		t.Fatal(err)
	}

	// Only the column matters here, so skip the foreign keys rather than
	// building the improvement, address and type rows they point to.
	if _, err := conn.Exec(ctx, `SET session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO core.improvement_attributes
		(improvement_id, address_id, improvement_type_id, bathrooms, legal_valid_range, trace_id)
		VALUES (1, 1, 1, 3, tstzrange('2020-01-01 00:00:00+00', NULL), 'test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SET session_replication_role = DEFAULT`); err != nil {
		t.Fatal(err)
	}

	if err := testutil.ExecFiles(ctx, conn, files[rename:]...); err != nil {
		t.Fatal(err)
	}
	var full, half *int32
	if err := conn.QueryRow(ctx, `SELECT full_bathrooms, half_bathrooms FROM core.improvement_attributes`).Scan(&full, &half); err != nil {
		t.Fatal(err)
	}
	if full == nil || *full != 3 || half != nil {
		t.Errorf("after the migration: full_bathrooms = %v, half_bathrooms = %v; want 3 and null", deref(full), deref(half))
	}
}

func deref(p *int32) any {
	if p == nil {
		return nil
	}
	return *p
}

// TestLookupRowsTouchSystemUpdatedAt: on the lookup tables, which have no
// history trigger, an update moves system_updated_at even when it doesn't
// set it (docs/archive/countries-and-administrative-areas/spec.md, criterion 10, and
// docs/archive/lookup-system-updated-at/spec.md, criterion 1).
func TestLookupRowsTouchSystemUpdatedAt(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")

	mustExec(t, conn, `INSERT INTO core.countries (country_id, code, name, trace_id)
		OVERRIDING SYSTEM VALUE VALUES (1, 'AA', 'Alphaland', 'test')`)
	mustExec(t, conn, `INSERT INTO core.administrative_areas (country_id, code, name, trace_id) VALUES (1, 'X1', 'Alpha X1', 'test')`)
	mustExec(t, conn, `INSERT INTO core.country_names (country_id, name, trace_id) VALUES (1, 'Alphaland', 'test')`)
	tables := []string{"countries", "administrative_areas", "country_names",
		"affordance_types", "land_use_types", "land_uses", "improvement_types"}
	for _, table := range tables[3:] {
		mustExec(t, conn, `INSERT INTO core.`+table+` (name, trace_id) VALUES ('A', 'test')`)
	}

	for _, table := range tables {
		var inserted time.Time
		if err := conn.QueryRow(ctx, `SELECT system_updated_at FROM core.`+table).Scan(&inserted); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		// Each statement is its own transaction, so now() moves on.
		var updated time.Time
		if err := conn.QueryRow(ctx, `UPDATE core.`+table+` SET name = name || ' (renamed)'
			RETURNING system_updated_at`).Scan(&updated); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if !updated.After(inserted) {
			t.Errorf("%s: system_updated_at %v after the update, not later than %v", table, updated, inserted)
		}
	}
}

// systemUpdatedAtUnguarded lists each table with a system_updated_at column
// but no enabled BEFORE UPDATE row trigger that sets it: one calling
// core.touch_system_updated_at, or the table's own core.record_<table>_history.
const systemUpdatedAtUnguarded = `
	SELECT n.nspname || '.' || c.relname
	FROM pg_attribute a
	JOIN pg_class c ON c.oid = a.attrelid AND c.relkind IN ('r', 'p')
	JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE a.attname = 'system_updated_at' AND NOT a.attisdropped
	  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
	  AND NOT EXISTS (
	    SELECT 1 FROM pg_trigger t
	    JOIN pg_proc p ON p.oid = t.tgfoid
	    JOIN pg_namespace pn ON pn.oid = p.pronamespace
	    WHERE t.tgrelid = c.oid AND NOT t.tgisinternal AND t.tgenabled <> 'D'
	      AND t.tgtype & 1 = 1    -- ROW
	      AND t.tgtype & 2 = 2    -- BEFORE
	      AND t.tgtype & 16 = 16  -- UPDATE
	      AND pn.nspname = 'core'
	      AND p.proname IN ('touch_system_updated_at', 'record_' || c.relname || '_history'))
	ORDER BY 1`

// TestSystemUpdatedAtTriggers: every table with a system_updated_at column
// has a trigger that keeps it current (docs/archive/lookup-system-updated-at/spec.md,
// "The guard test"). A new table with the column needs a
// touch_<table>_system_updated_at trigger or a history twin.
func TestSystemUpdatedAtTriggers(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")

	var withColumn int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid AND c.relkind IN ('r', 'p')
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE a.attname = 'system_updated_at' AND NOT a.attisdropped
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')`).Scan(&withColumn); err != nil {
		t.Fatal(err)
	}
	if withColumn == 0 {
		t.Fatal("no table has a system_updated_at column; the catalog query is wrong")
	}

	rows, err := conn.Query(ctx, systemUpdatedAtUnguarded)
	if err != nil {
		t.Fatal(err)
	}
	unguarded, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(unguarded) > 0 {
		t.Errorf("tables whose system_updated_at no trigger keeps current: %v", unguarded)
	}
}

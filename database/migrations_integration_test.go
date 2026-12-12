//go:build integration

package database_test

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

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

	// Names are unique by it: a land use, land use type, improvement type or
	// affordance type whose name normalizes like another in its table is refused, by SQL as
	// by the API.
	for _, tc := range []struct{ table, name, index string }{
		{"land_uses", "RETAIL", "idx_land_uses_name_unique"},
		{"land_uses", " single family\t", "idx_land_uses_name_unique"},
		{"land_use_types", "COMMERCIAL", "idx_land_use_types_name_unique"},
		{"improvement_types", "RETAIL BUILDING", "idx_improvement_types_name_unique"},
		{"affordance_types", "BASE ZONING", "idx_affordance_types_name_unique"},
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

// historySearchPathPinned says whether the history trigger functions pin
// search_path = pg_catalog, pg_temp in the schema
// (docs/history-function-hardening/spec.md, The pin in the HCL).
const historySearchPathPinned = false

// definerFunctions lists every SECURITY DEFINER function outside the
// system schemas and extensions, with whether it is a history trigger
// function (core.record_<table>_history, the function of a trigger on
// <table>) and its search_path setting, if any.
const definerFunctions = `
	SELECT n.nspname || '.' || p.proname,
	       n.nspname = 'core' AND EXISTS (
	         SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
	         WHERE t.tgfoid = p.oid AND NOT t.tgisinternal
	           AND p.proname = 'record_' || c.relname || '_history'),
	       coalesce((SELECT s FROM unnest(p.proconfig) s WHERE s LIKE 'search_path=%'), '')
	FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	WHERE p.prosecdef
	  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
	  AND NOT EXISTS (SELECT 1 FROM pg_depend d
	                  WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
	ORDER BY 1`

// historyTables lists each table with a history trigger, schema-qualified.
const historyTables = `
	SELECT n.nspname || '.' || c.relname
	FROM pg_trigger t
	JOIN pg_class c ON c.oid = t.tgrelid
	JOIN pg_namespace n ON n.oid = c.relnamespace
	JOIN pg_proc p ON p.oid = t.tgfoid
	JOIN pg_namespace pn ON pn.oid = p.pronamespace
	WHERE NOT t.tgisinternal AND pn.nspname = 'core'
	  AND p.proname = 'record_' || c.relname || '_history'
	ORDER BY 1`

// TestDefinerFunctions guards the history trigger functions against a
// caller who puts functions of their own ahead of pg_catalog in
// search_path (docs/history-function-hardening/spec.md, The guard test).
func TestDefinerFunctions(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)

	// Part 1: the history functions are the only SECURITY DEFINER
	// functions, and pin search_path if the schema says they do.
	rows, err := pool.Query(ctx, definerFunctions)
	if err != nil {
		t.Fatal(err)
	}
	var history []string
	for rows.Next() {
		var name, path string
		var isHistory bool
		if err := rows.Scan(&name, &isHistory, &path); err != nil {
			t.Fatal(err)
		}
		if !isHistory {
			t.Errorf("%s is SECURITY DEFINER but not a history trigger function", name)
			continue
		}
		history = append(history, name)
		if historySearchPathPinned && path != "search_path=pg_catalog, pg_temp" {
			t.Errorf("%s: search_path %q, want pg_catalog, pg_temp", name, path)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(history) == 0 {
		t.Fatal("no SECURITY DEFINER functions found; the catalog query is wrong")
	}
	t.Logf("%d SECURITY DEFINER history functions", len(history))

	// Part 2: a probe role redirects now(), tstzrange() and = through its
	// own schema; no history function may run one as another role.
	probeHistoryFunctions(t, pool, false)
	if historySearchPathPinned {
		probeHistoryFunctions(t, pool, true)
	}
}

// probeHistoryFunctions updates one row of every table with a history
// trigger as a probe role whose search_path puts its own now(),
// tstzrange() and = ahead of pg_catalog. Each records the role it runs as.
// With unpinned, the functions' search_path is reset first, so only their
// qualified names protect them. Everything is rolled back.
func probeHistoryFunctions(t *testing.T, pool *pgxpool.Pool, unpinned bool) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Roles are cluster-wide, so the name is unique to this run. The
	// rollback removes it.
	probe := "probe_" + strings.ReplaceAll(strings.ToLower(time.Now().Format("150405.000000000")), ".", "_")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	asOwner := func() {
		exec(`RESET ROLE`)
		exec(`SET LOCAL search_path = pg_catalog, core, geo, extensions`)
	}
	asProbe := func() {
		exec(`SET LOCAL ROLE ` + probe)
		exec(`SET LOCAL search_path = ` + probe + `, pg_catalog`)
	}

	asOwner()
	var owner string
	if err := tx.QueryRow(ctx, `SELECT current_user`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	trows, err := tx.Query(ctx, historyTables)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(trows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) == 0 {
		t.Fatal("no tables with a history trigger found; the catalog query is wrong")
	}

	seedHistoryTables(t, tx)
	if unpinned {
		for _, f := range tables {
			_, table, _ := strings.Cut(f, ".")
			exec(`ALTER FUNCTION core.record_` + table + `_history() RESET search_path`)
		}
	}

	exec(`CREATE ROLE ` + probe + ` NOLOGIN NOSUPERUSER`)
	exec(`CREATE SCHEMA ` + probe + ` AUTHORIZATION ` + probe)
	exec(`GRANT USAGE ON SCHEMA core, geo, extensions TO ` + probe)
	for _, table := range tables {
		exec(`GRANT SELECT, UPDATE ON ` + table + ` TO ` + probe)
	}
	asProbe()
	for _, sql := range []string{
		`CREATE TABLE log (who text NOT NULL)`,
		`CREATE FUNCTION now() RETURNS timestamptz LANGUAGE sql
			AS $$ INSERT INTO ` + probe + `.log VALUES (current_user); SELECT pg_catalog.now() $$`,
		`CREATE FUNCTION tstzrange(timestamptz, timestamptz, text) RETURNS tstzrange LANGUAGE sql
			AS $$ INSERT INTO ` + probe + `.log VALUES (current_user); SELECT pg_catalog.tstzrange($1, $2, $3) $$`,
		`CREATE FUNCTION text_eq(text, text) RETURNS boolean LANGUAGE sql
			AS $$ INSERT INTO ` + probe + `.log VALUES (current_user); SELECT pg_catalog.texteq($1, $2) $$`,
		`CREATE OPERATOR = (LEFTARG = text, RIGHTARG = text, FUNCTION = ` + probe + `.text_eq)`,
	} {
		exec(sql)
	}
	// The probe works: its own now() resolves ahead of pg_catalog's.
	exec(`SELECT now()`)
	asOwner()
	var probed int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+probe+`.log`).Scan(&probed); err != nil || probed == 0 {
		t.Fatalf("the probe's now() didn't run (%d rows, %v)", probed, err)
	}

	run := "as migrated"
	if unpinned {
		run = "unpinned"
	}
	var checked int
	for _, table := range tables {
		var before, after int
		count := func(n *int) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+table+`_history`).Scan(n)
		}
		exec(`SAVEPOINT probe_table`)
		if err := count(&before); err != nil {
			t.Fatal(err)
		}
		var hasRow bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM `+table+`)`).Scan(&hasRow); err != nil {
			t.Fatal(err)
		}
		if !hasRow {
			t.Errorf("%s (%s): no row to update; give it a fixture row or an insert in this test", table, run)
			exec(`ROLLBACK TO SAVEPOINT probe_table`)
			continue
		}
		asProbe()
		_, err := tx.Exec(ctx, `UPDATE `+table+` SET trace_id = trace_id WHERE ctid = (SELECT ctid FROM `+table+` LIMIT 1)`)
		if err != nil {
			t.Errorf("%s (%s): update: %v", table, run, err)
			exec(`ROLLBACK TO SAVEPOINT probe_table`)
			asOwner()
			continue
		}
		asOwner()
		if err := count(&after); err != nil {
			t.Fatal(err)
		}
		if after != before+1 {
			t.Errorf("%s (%s): %d history rows after the update, want %d", table, run, after, before+1)
		}
		var redirected []string
		lrows, err := tx.Query(ctx, `SELECT DISTINCT who FROM `+probe+`.log WHERE who <> $1`, probe)
		if err != nil {
			t.Fatal(err)
		}
		if redirected, err = pgx.CollectRows(lrows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		if len(redirected) > 0 {
			t.Errorf("%s (%s): the probe's functions ran as %v inside the history trigger", table, run, redirected)
		}
		exec(`ROLLBACK TO SAVEPOINT probe_table`)
		checked++
	}
	t.Logf("%s run: probed %d of %d tables with a history trigger (owner %s)", run, checked, len(tables), owner)
}

// seedHistoryTables gives a row to the two tables with a history trigger
// that the fixtures leave empty, inside tx.
func seedHistoryTables(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx := context.Background()
	for _, sql := range []string{
		`INSERT INTO core.system_settings (trace_id) VALUES ('test')`,
		`INSERT INTO geo.improvement_geometry (improvement_id, geom_web, legal_valid_range, trace_id)
		SELECT improvement_id,
		       extensions.ST_Force3D(extensions.ST_Multi(extensions.ST_MakeEnvelope(-140.0, -40.0, -139.9996, -39.9996, 4326))),
		       tstzrange('2020-01-01 00:00:00+00', NULL), 'test'
		FROM core.improvements ORDER BY improvement_id LIMIT 1`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
}

// historyTriggers lists each table with an enabled BEFORE row trigger on
// UPDATE and DELETE that calls record_<table>_history, in whatever schema
// the function is (the geo tables' functions are in core), and the
// table's <table>_history beside it, if there is one.
const historyTriggers = `
	SELECT n.nspname || '.' || c.relname,
	       coalesce(to_regclass(pg_catalog.quote_ident(n.nspname) || '.' || pg_catalog.quote_ident(c.relname || '_history'))::text, '')
	FROM pg_trigger t
	JOIN pg_class c ON c.oid = t.tgrelid
	JOIN pg_namespace n ON n.oid = c.relnamespace
	JOIN pg_proc p ON p.oid = t.tgfoid
	JOIN pg_namespace pn ON pn.oid = p.pronamespace
	WHERE NOT t.tgisinternal AND t.tgenabled <> 'D'
	  AND t.tgtype & 1 = 1   -- row
	  AND t.tgtype & 2 = 2   -- before
	  AND t.tgtype & 8 = 8   -- delete
	  AND t.tgtype & 16 = 16 -- update
	  AND p.proname = 'record_' || c.relname || '_history'
	  AND pn.nspname NOT IN ('pg_catalog', 'information_schema')
	ORDER BY 1`

// TestHistoryTriggers updates and deletes a row of every table with a
// history trigger, and checks that each statement succeeds and records the
// old row (docs/archive/improvement-attribute-history/spec.md, The guard test). A
// history table that lacks a column its trigger copies fails here.
// Everything is rolled back.
func TestHistoryTriggers(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	rows, err := tx.Query(ctx, historyTriggers)
	if err != nil {
		t.Fatal(err)
	}
	type pair struct{ table, history string }
	pairs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pair, error) {
		var p pair
		return p, r.Scan(&p.table, &p.history)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) == 0 {
		t.Fatal("no tables with a history trigger found; the catalog query is wrong")
	}

	seedHistoryTables(t, tx)

	var checked int
	for _, p := range pairs {
		table := p.table
		if p.history == "" {
			t.Errorf("%s: has a history trigger but no %s_history beside it", table, table)
			continue
		}
		var hasRow bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM `+table+`)`).Scan(&hasRow); err != nil {
			t.Fatal(err)
		}
		if !hasRow {
			t.Errorf("%s: no row to update; give it a fixture row or an insert in seedHistoryTables", table)
			continue
		}
		history := func() int {
			t.Helper()
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+p.history).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}

		exec(`SAVEPOINT history_table`)
		before := history()
		update := `UPDATE ` + table + ` SET trace_id = trace_id WHERE ctid = (SELECT ctid FROM ` + table + ` LIMIT 1) RETURNING ctid::text`
		var ctid string
		if err := tx.QueryRow(ctx, update).Scan(&ctid); err != nil {
			t.Errorf("%s: UPDATE: %v", table, err)
			exec(`ROLLBACK TO SAVEPOINT history_table`)
			continue
		}
		if got := history(); got != before+1 {
			t.Errorf("%s: %d history rows after the UPDATE, want %d", table, got, before+1)
		}

		// A row that others refer to can't be deleted: 23503, or 23001 for a
		// foreign key declared ON DELETE RESTRICT. Postgres checks foreign
		// keys after BEFORE row triggers, so either still shows the trigger
		// ran without error.
		exec(`SAVEPOINT history_delete`)
		_, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE ctid = $1::tid`, ctid)
		var pgErr *pgconn.PgError
		switch {
		case err == nil:
			if got := history(); got != before+2 {
				t.Errorf("%s: %d history rows after the DELETE, want %d", table, got, before+2)
			}
		case errors.As(err, &pgErr) && (pgErr.Code == "23503" || pgErr.Code == "23001"):
			exec(`ROLLBACK TO SAVEPOINT history_delete`)
		default:
			t.Errorf("%s: DELETE: %v", table, err)
		}
		exec(`ROLLBACK TO SAVEPOINT history_table`)
		checked++
	}
	t.Logf("checked %d of %d tables with a history trigger", checked, len(pairs))
}

// TestImprovementAttributesHistory: updating and deleting an improvement
// attribute row records the old row, quality included
// (docs/archive/improvement-attribute-history/spec.md, criterion 1). Everything is
// rolled back.
func TestImprovementAttributesHistory(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	// Fixture improvement 1 has one attribute row, with quality 1.
	var id int64
	var quality *int64
	if err := tx.QueryRow(ctx, `SELECT ia.improvement_attribute_id, ia.improvement_quality_id
		FROM core.improvement_attributes ia JOIN core.improvements i USING (improvement_id)
		WHERE i.public_id = $1`, testutil.ImprovementID(1)).Scan(&id, &quality); err != nil {
		t.Fatal(err)
	}
	if quality == nil {
		t.Fatal("fixture improvement 1 has no quality; the test needs one")
	}
	// history returns the quality of each history row of the attribute, oldest first.
	history := func() []*int64 {
		t.Helper()
		rows, err := tx.Query(ctx, `SELECT improvement_quality_id FROM core.improvement_attributes_history
			WHERE improvement_attribute_id = $1 ORDER BY improvement_attribute_history_id`, id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[*int64])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if _, err := tx.Exec(ctx, `UPDATE core.improvement_attributes
		SET improvement_quality_id = NULL, trace_id = 'test' WHERE improvement_attribute_id = $1`, id); err != nil {
		t.Fatalf("update: %v", err)
	}
	got := history()
	if len(got) != 1 || got[0] == nil || *got[0] != *quality {
		t.Errorf("after the update, history qualities %v, want [%d]", show64(got), *quality)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM core.improvement_attributes WHERE improvement_attribute_id = $1`, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got = history()
	if len(got) != 2 || got[1] != nil {
		t.Errorf("after the delete, history qualities %v, want [%d <nil>]", show64(got), *quality)
	}
}

func show64(v []*int64) []string {
	s := make([]string, len(v))
	for i, p := range v {
		s[i] = "<nil>"
		if p != nil {
			s[i] = strconv.FormatInt(*p, 10)
		}
	}
	return s
}

// TestAffordanceRequiresZoning checks the triggers that replace
// chk_require_origin (docs/archive/affordance-type-writes/spec.md, Enforcing
// requires_zoning, criteria 9 to 11): an affordance of a type that requires
// a zoning must name one, whatever the type's ID, and a type can't be marked
// while an affordance of it has none.
func TestAffordanceRequiresZoning(t *testing.T) {
	ctx := context.Background()
	pool := testutil.FixtureDatabase(t).Pool(t)

	// violation fails unless err is a check violation of constraint on table.
	violation := func(t *testing.T, err error, constraint, table string) {
		t.Helper()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != constraint || pgErr.TableName != table {
			t.Errorf("got %v, want a check violation of %s on %s", err, constraint, table)
		}
	}
	// inTx runs fn in a transaction that is rolled back.
	inTx := func(t *testing.T, fn func(tx pgx.Tx)) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		fn(tx)
	}
	// addAffordance gives fixture parcel 1 an affordance of the named type,
	// with no zoning.
	addAffordance := func(tx pgx.Tx, typeName string) error {
		_, err := tx.Exec(ctx, `INSERT INTO core.parcel_affordances
			(parcel_id, affordance_type_id, legal_valid_range, trace_id)
			SELECT p.parcel_id, t.affordance_type_id, tstzrange('2020-01-01', NULL), 'test'
			FROM core.parcels p, core.affordance_types t
			WHERE p.public_id = $1 AND t.name = $2`, testutil.ParcelID(1), typeName)
		return err
	}
	// try runs fn in a savepoint of tx that is rolled back, and returns
	// fn's error.
	try := func(t *testing.T, tx pgx.Tx, fn func(sp pgx.Tx) error) error {
		t.Helper()
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer sp.Rollback(ctx)
		return fn(sp)
	}
	exec := func(t *testing.T, tx pgx.Tx, sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	// Criterion 9: the rule follows requires_zoning, not the type's ID.
	t.Run("affordance", func(t *testing.T) {
		inTx(t, func(tx pgx.Tx) {
			var baseID int64
			if err := tx.QueryRow(ctx, `SELECT affordance_type_id FROM core.affordance_types WHERE name = 'Base zoning'`).Scan(&baseID); err != nil {
				t.Fatal(err)
			}
			if baseID != 1 {
				t.Fatalf("fixture Base zoning has ID %d; the test expects 1", baseID)
			}
			violation(t, try(t, tx, func(sp pgx.Tx) error { return addAffordance(sp, "Base zoning") }),
				"chk_affordance_requires_zoning", "parcel_affordances")

			// An update that drops a Base zoning affordance's zoning.
			violation(t, try(t, tx, func(sp pgx.Tx) error {
				_, err := sp.Exec(ctx, `UPDATE core.parcel_affordances SET zoning_id = NULL, trace_id = 'test'
					WHERE public_id = $1`, testutil.FixtureID("42000000", 1))
				return err
			}), "chk_affordance_requires_zoning", "parcel_affordances")

			if err := addAffordance(tx, "Overlay"); err != nil {
				t.Errorf("a zoning-less Overlay affordance: %v", err)
			}

			// A new type that requires a zoning, at another ID.
			exec(t, tx, `INSERT INTO core.affordance_types (name, requires_zoning, trace_id) VALUES ('Planned development', true, 'test')`)
			violation(t, try(t, tx, func(sp pgx.Tx) error { return addAffordance(sp, "Planned development") }),
				"chk_affordance_requires_zoning", "parcel_affordances")

			// Type 1 is no longer special.
			exec(t, tx, `UPDATE core.affordance_types SET requires_zoning = false WHERE affordance_type_id = 1`)
			if err := addAffordance(tx, "Base zoning"); err != nil {
				t.Errorf("a zoning-less affordance of type 1, which doesn't require a zoning: %v", err)
			}
		})
	})

	// Criterion 10: a type can't be marked while an affordance of it has no
	// zoning.
	t.Run("type", func(t *testing.T) {
		inTx(t, func(tx pgx.Tx) {
			exec(t, tx, `UPDATE core.affordance_types SET requires_zoning = true WHERE name = 'Overlay'`)
			exec(t, tx, `UPDATE core.affordance_types SET requires_zoning = false WHERE name = 'Overlay'`)
			if err := addAffordance(tx, "Overlay"); err != nil {
				t.Fatal(err)
			}
			_, err := tx.Exec(ctx, `UPDATE core.affordance_types SET requires_zoning = true WHERE name = 'Overlay'`)
			violation(t, err, "chk_affordance_type_requires_zoning", "affordance_types")
		})
	})

	// Criterion 11: marking a type waits for an uncommitted zoning-less
	// affordance of it, then fails once that commits.
	t.Run("concurrent", func(t *testing.T) {
		a, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Rollback(ctx)
		if err := addAffordance(a, "Overlay"); err != nil {
			t.Fatal(err)
		}

		done := make(chan error, 1)
		go func() {
			_, err := pool.Exec(ctx, `UPDATE core.affordance_types SET requires_zoning = true WHERE name = 'Overlay'`)
			done <- err
		}()

		// Wait until the update is blocked on the advisory lock.
		deadline := time.Now().Add(10 * time.Second)
		for {
			var waiting bool
			if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_locks
				WHERE locktype = 'advisory' AND classid = 41 AND NOT granted)`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case err := <-done:
				t.Fatalf("the update finished before the insert committed: %v", err)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("the update never waited on the advisory lock")
			}
			time.Sleep(20 * time.Millisecond)
		}

		if err := a.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			violation(t, err, "chk_affordance_type_requires_zoning", "affordance_types")
		case <-time.After(10 * time.Second):
			t.Fatal("the update didn't finish after the insert committed")
		}
	})
}

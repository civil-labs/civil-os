# Plan: keep `system_updated_at` current on the other lookup tables

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (#114) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-11-30 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **One PR**, `feat/lookup-system-updated-at`, branched from `main`, titled
  `feat: keep system_updated_at current on the lookup tables`. It changes
  only the schema and tests, so its release effect is the Go module.
- **Atlas** follows the `atlas-migrations` skill: the agent edits only the
  HCL and stops for review. The owner runs `mise run db:diff` and
  `mise run db:validate`. The agent never writes in `database/migrations`.
- **Commits** end with the `Co-Authored-By` line, and the PR body with the
  Claude Code line.

## Findings from planning

These were checked against the code. None changes the spec.

1. **No ordering work.** `core.touch_system_updated_at` exists since #112,
   and a trigger names its function in `execute`, so Atlas can see the
   dependency anyway. One `db:diff` is enough.
2. **Inserts need only `name` and `trace_id`.** In all four tables every
   other column is nullable or has a default, and `land_uses.land_use_type_id`
   is nullable. So the update test can insert a bare row into each, with
   no parent rows.
3. **Criterion 1 extends the existing test.**
   `TestReferenceRowsTouchSystemUpdatedAt`
   (`database/countries_areas_integration_test.go`) already inserts, updates
   `name` in a later statement, and compares, for three tables. The four
   lookup tables also have `name`, so its loop takes them too. It moves to
   `database/migrations_integration_test.go`, since it's no longer about
   countries, and is renamed `TestLookupRowsTouchSystemUpdatedAt`.
4. **The guard's catalog query.** One query lists the tables with no
   qualifying trigger:

   ```sql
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
   ORDER BY 1
   ```

   A second query counts the tables with the column, and the test fails if
   that is zero (the spec's "a broken catalog query can't pass").
5. **Today's state.** Before the change, the query returns exactly the four
   tables (run once against a migrated database while planning). The
   names are built from `pg_namespace` and `pg_class`, not
   `oid::regclass::text`, which drops `core.` because `core` is on the
   search path. Every history table has its `record_<table>_history` trigger
   firing `BEFORE UPDATE OR DELETE`, which passes the bit tests above.

## Steps

**1. HCL** (no commit yet). In `database/schema/schema.pg.hcl`'s
`### Timestamp Triggers` section, after the three existing triggers:
- `touch_affordance_types_system_updated_at`,
  `touch_land_use_types_system_updated_at`,
  `touch_land_uses_system_updated_at` and
  `touch_improvement_types_system_updated_at`, each in the existing style;
- the section comment points to `docs/archive/lookup-system-updated-at/spec.md` in
  place of the intent.

`mise run check` passes. Then **stop** and give the owner what the skill's
step 2 lists. The expected SQL is the four `CREATE TRIGGER` statements in
the spec. The operational effect is a brief lock per table while each
trigger is created.

**2. Migration.** After approval, the owner runs `! mise run db:diff` and
`! mise run db:validate`. The agent reads the generated file, checks it
holds only the four triggers, and runs `scripts/check-migrations-size.sh
database/migrations`.

**3. Tests**, in one commit with the HCL and the generated files
(`feat: keep system_updated_at current on the lookup tables`):
- **`TestLookupRowsTouchSystemUpdatedAt`** (criterion 1): finding 3's move
  and rename, with the four tables added to the loop. Each gets a bare
  `INSERT … (name, trace_id)`.
- **`TestSystemUpdatedAtTriggers`** (criterion 2), in
  `database/migrations_integration_test.go`: finding 4's queries over an
  empty database with every migration applied. It fails, naming the
  tables, if the first query returns any.
- **Criterion 2's failure case**, checked once by hand: in a scratch run,
  `DROP TRIGGER touch_land_uses_system_updated_at ON core.land_uses` after
  the migrations, and confirm the guard names `core.land_uses`. Do the same
  with one history trigger. Record both in the PR, and don't commit the
  scratch change.

**4. Checks:** `mise run check`, `mise run test:integration`, and e2e in its
own compose project (`docker compose -p civil-os-e2e up --build --wait`,
`go test -tags e2e ./test/e2e/...`, then `down -v`). That leaves any
default stack's database alone.

## Final verification

| Criterion | Check |
|---|---|
| 1 | `TestLookupRowsTouchSystemUpdatedAt` |
| 2 | `TestSystemUpdatedAtTriggers`, plus the hand check in the PR |
| 3 | Reading the generated migration (step 2) |
| 4 | Step 4 |

## Risks

- **Locks on deploy.** Each `CREATE TRIGGER` waits for running
  transactions on its table. A long loader transaction on `land_uses`
  would hold the migration up. Migrate outside load windows.
- **A history function that stops setting the column** would still pass
  the guard, which trusts the function's name (spec, "The guard test").
  The existing history tests would catch it.

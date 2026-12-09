# Spec: fix the improvement attribute history trigger

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) (#178) |

This spec fixes the history trigger on `core.improvement_attributes`, which
makes every `UPDATE` and `DELETE` on that table fail. It also adds a test
that exercises every history trigger, so a mismatch like this can't come
back unnoticed. The order of the work goes in `plan.md`.

## Background

- **History triggers.** 33 tables, in the `core` and `geo` schemas, have a
  `BEFORE UPDATE OR DELETE` row trigger that calls
  `<schema>.record_<table>_history()`. Each function inserts the old row
  into `<table>_history`, naming the columns, with a `system_valid_range`
  built from `OLD.system_updated_at`. On `UPDATE` it also sets
  `NEW.system_updated_at`. Every one of them is `SECURITY DEFINER`, so
  callers need no grants on the history tables.
- **The bug.** `core.record_improvement_attributes_history()` copies
  `improvement_quality_id`, but `core.improvement_attributes_history` has
  no such column. The insert fails, and so does the statement that fired
  the trigger. This has been the case since the initial migration.
- **The only mismatch.** Checked against `schema.pg.hcl` on 2026-12-08:
  the other 32 functions name only columns their history tables have, and
  every function copies every column of its base table except
  `system_updated_at`. The intent counted 31 because it missed the two
  `geo` tables, `parcel_geometry` and `improvement_geometry`, which match.
- **The history table** has `improvement_type_id` and
  `improvement_condition_id` as nullable `bigint`s with no foreign key and
  no index. Its two indexes are on `improvement_attribute_id` and
  `improvement_id`.
- **Nothing caught it.** No civil-os code updates or deletes
  `improvement_attributes`, and no test runs the history triggers as a
  group. `TestSystemUpdatedAtTriggers`, in
  `database/migrations_integration_test.go`, is a guard of the same kind:
  it finds tables in the catalog and checks that each has a trigger.
- **Fixture coverage.** The fixtures have rows in 31 of the 33 tables. The
  other two are `core.system_settings` and `geo.improvement_geometry`.
- **Every table with a history trigger has `trace_id`**, so
  `SET trace_id = trace_id` is an `UPDATE` that works on any of them.
- **The workaround.** The improvement type writer test
  `TestDeleteImprovementType` (history-only case) inserts its history row
  directly, because an `UPDATE` would fail
  ([`../archive/improvement-type-writes/plan.md`](../archive/improvement-type-writes/plan.md),
  finding 9, amended).

## Decisions

| Question | Decision |
|---|---|
| The fix | **Add `improvement_quality_id` to `core.improvement_attributes_history`**: a nullable `bigint`, with no foreign key and no index, as `improvement_condition_id` is. The trigger function is unchanged. |
| Backfill | **None.** The trigger has never succeeded, so the only history rows are ones inserted directly. They get `NULL`. |
| The test's shape | **Found from the catalog**, as `TestSystemUpdatedAtTriggers` does. A new table with a history trigger is covered without anyone adding it to a list. See [The guard test](#the-guard-test). |
| Tables without fixture rows | **The test inserts a row** for `core.system_settings` and `geo.improvement_geometry`. If it finds a table with no fixture rows and no insert of its own, it fails and names the table. |
| A static check | **None.** The intent asked whether to also compare each function's column list with its history table in `mise run check`. That means parsing plpgsql out of the HCL, and the guard test catches everything it would and more, such as a misspelt column. |
| Spec or plan | **Both, short.** The owner asked for a spec. The plan can be brief. |
| Release | **`fix:`**, a patch release. The schema change is additive and the API doesn't change. |

## Schema change

In `table "improvement_attributes_history"`, after
`improvement_condition_id`:

```hcl
column "improvement_quality_id" {
  type = bigint
  null = true
}
```

The agent changes the HCL; the owner runs `mise run db:diff` and
`db:validate`. The migration should be a single
`ALTER TABLE "core"."improvement_attributes_history" ADD COLUMN "improvement_quality_id" bigint NULL;`.
Postgres appends the column at the end of the table. The trigger names its
columns, so the order doesn't matter. Adding a nullable column with no
default doesn't rewrite the table, and takes only a brief
`ACCESS EXCLUSIVE` lock.

No grants change: the trigger function is `SECURITY DEFINER`, and the
reader doesn't read the history table's columns by position.

## The guard test

`TestHistoryTriggers`, in `database/migrations_integration_test.go`, runs
on the fixture database:

1. **Find the triggers.** From `pg_trigger`, list each enabled,
   non-internal `BEFORE` row trigger on `UPDATE` and `DELETE` whose
   function is `record_<table>_history` in the table's schema, together
   with the table's schema. Fail if the list is empty, in case the query
   is wrong. Fail if a table named `<table>_history` doesn't exist beside
   it.
2. **Give every table a row.** For `core.system_settings` and
   `geo.improvement_geometry`, insert one row with synthetic values (an
   improvement geometry on a fixture improvement). Fail if any other
   table has no rows, naming it, so that a new table either gets fixture
   rows or an insert here.
3. **Exercise each table**, inside one transaction that is rolled back at
   the end, with a savepoint per table so one failure doesn't hide the
   rest:
   - `UPDATE <table> SET trace_id = trace_id` on one row (picked by
     `ctid`). It must succeed, and `<table>_history` must gain exactly one
     row.
   - `DELETE` that row. It must succeed, adding one more history row, or
     fail with a foreign-key violation (`23503`) because another row
     refers to it. Postgres checks foreign keys after `BEFORE` row
     triggers run, so a `23503` still shows that the trigger ran without
     error. Any other error fails the test.
4. **Report every failure at once**, naming the table, the statement and
   the error, so a broken schema shows all its problems in one run.

On `main` before the fix, the test fails on `core.improvement_attributes`
only, with the error in the intent.

## The workaround goes

`TestDeleteImprovementType`'s history-only case goes back to what the
improvement type plan first intended: it gives improvement 15 the new type
with an `UPDATE` and moves it back with another, so the trigger writes the
history row. The direct insert, and the comment explaining it, are removed.

## Documentation

- The comment above the trigger function in `schema.pg.hcl` is unchanged.
  The history table's new column gets no comment of its own, as its
  neighbours have none.
- No public docs change: the API doesn't expose history rows.

## Release

`fix: record improvement attribute history`. A patch release. The release
notes say that updates and deletes on `core.improvement_attributes` work
again, which loaders that correct improvements in place depend on.

## Acceptance criteria

1. Migration test: after the migrations, an `UPDATE` of an
   `improvement_attributes` row succeeds and adds a history row carrying
   the old `improvement_quality_id`. A `DELETE` of a row with no referrers
   succeeds and adds another.
2. `TestHistoryTriggers` passes on every table with a history trigger, and
   reports how many it checked: 33 at the time of writing.
3. `TestHistoryTriggers` fails, naming `core.improvement_attributes`, when
   run against the migrations without the fix. The plan records the
   output.
4. `TestDeleteImprovementType` creates its history-only referrer by
   `UPDATE` and passes.
5. `mise run test:integration` and the e2e smoke tests pass.

## Out of scope

- Hardening the history functions against the caller's `search_path`.
  That's #181 (`docs/history-function-hardening/`). Its
  `TestDefinerFunctions` skips `core.improvement_attributes` until this
  fix lands. If #181 is merged first, this spec's implementation removes
  that exception; otherwise #181 does.
- Reading improvement history through the API.
- Improvement write APIs.

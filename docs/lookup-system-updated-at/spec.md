# Spec: keep `system_updated_at` current on the other lookup tables

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-11-30 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) (#111) |

This spec covers the triggers that keep `system_updated_at` current on four
lookup tables, and a test that stops any table with the column going
without one. The order of the work goes in `plan.md`.

## Background

A table's `system_updated_at` moves on update in one of two ways:
- **Tables with a history twin:** the `record_<table>_history` trigger
  function sets `NEW.system_updated_at` to the transaction time as it copies
  the old row.
- **`countries`, `administrative_areas` and `country_names`:** a
  `touch_<table>_system_updated_at` trigger calls
  `core.touch_system_updated_at()`, which sets `NEW.system_updated_at =
  now()` (#112, [`../countries-and-administrative-areas/spec.md`](../countries-and-administrative-areas/spec.md)).

Four tables have the column and neither trigger, so their value is only
ever the insert time:

| Table | Columns besides IDs and `trace_id` |
|---|---|
| `affordance_types` | `name` |
| `land_use_types` | `legacy_id`, `code`, `name`, `description` |
| `land_uses` | `legacy_id`, `land_use_type_id`, `code`, `name`, `description` |
| `improvement_types` | `legacy_id`, `code`, `name`, `description` |

No history table has a `system_updated_at`. They record
`system_valid_range` instead, and `history_immutable` stops updates to
them.

## Decisions

The intent's open questions:

| Question | Decision |
|---|---|
| Where the guard test lives | **A migration integration test over the database catalog.** It checks what the migrations actually create, including a trigger a hand edit or a future generated migration might drop. Parsing the HCL would check the source, not the result, and would need an HCL parser in the tests. |
| One change or folded in | **Its own change.** The countries work has merged (#112, #113), so there is nothing to fold it into. |

## Schema

In `database/schema/schema.pg.hcl`, four `trigger` blocks in the existing
`### Timestamp Triggers` section, one per table, in the style of the three
already there:

```hcl
trigger "touch_land_uses_system_updated_at" {
  on = table.land_uses

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}
```

The others are `touch_affordance_types_system_updated_at`,
`touch_land_use_types_system_updated_at` and
`touch_improvement_types_system_updated_at`. The section's comment, which
points to the intent for "the other lookup tables", now points to this
spec.

The function already exists (#112), so the migration only creates the four
triggers:

```sql
CREATE TRIGGER "touch_affordance_types_system_updated_at" BEFORE UPDATE ON "core"."affordance_types" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- and the same for land_use_types, land_uses and improvement_types
```

Creating a trigger takes a brief `SHARE ROW EXCLUSIVE` lock on its table.
No rows are read or rewritten, and existing values aren't backfilled.

## The guard test

`TestSystemUpdatedAtTriggers`, a new test in
`database/migrations_integration_test.go`. Over an empty database with
every migration applied, it:

1. lists every table, in any schema other than `pg_catalog` and
   `information_schema`, that has a `system_updated_at` column;
2. for each, looks in `pg_trigger` for an enabled, row-level,
   `BEFORE UPDATE` trigger (not an internal one) whose function is
   either `core.touch_system_updated_at`, or `core.record_<table>_history`
   for that same table;
3. fails, naming each table that has none.

The test also fails if it finds no tables at all, so a broken catalog query
can't pass.

The guard trusts that the history functions set `system_updated_at`, which
every one does today. A table added later with the column and no trigger
fails the test, and its author either adds `touch_<table>_system_updated_at`
or a history twin.

## Out of scope

- History tables for the lookup tables.
- Backfilling `system_updated_at` on existing rows.
- Changing how the history triggers set the column.
- Any API change. No read returns these tables' `system_updated_at`.

## Acceptance criteria

1. Updating a row in `affordance_types`, `land_use_types`, `land_uses` or
   `improvement_types`, in a later transaction than its insert, moves its
   `system_updated_at` forward, even when the update doesn't set it.
2. `TestSystemUpdatedAtTriggers` passes, and fails if any one of the seven
   `touch_*` triggers, or any history trigger, is dropped.
3. The new migration only creates the four triggers.
4. `mise run check`, `mise run test:integration` and e2e pass.

Criterion 1 is a migration integration test, like
`TestReferenceRowsTouchSystemUpdatedAt` from #112, and may extend it.
Criterion 2's failure case is checked by hand once, by dropping a trigger
in a test database, and noted in the PR.

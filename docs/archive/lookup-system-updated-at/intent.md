# Intent: keep `system_updated_at` current on the other lookup tables

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-11-30 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Follows** | [`../countries-and-administrative-areas/spec.md`](../countries-and-administrative-areas/spec.md) (#110) |

## Problem

Every table with a history twin keeps `system_updated_at` current: its
`record_*_history` trigger sets `NEW.system_updated_at = now()` on every
update. Lookup tables have no history twin, so nothing sets it on update.
The column records when a row was inserted, however often the row changes
afterwards, which is not what its name says.

The countries and administrative areas spec (#110) fixes this for
`countries`, `administrative_areas` and `country_names`, with a shared
`core.touch_system_updated_at()` function and a `BEFORE UPDATE` trigger on
each. Four other lookup tables have a `system_updated_at` and the same gap:

- `affordance_types`
- `land_use_types`
- `land_uses`
- `improvement_types`

Loaders insert and update these rows, so their `system_updated_at` goes
stale whenever a loader renames a land use or changes an improvement type's
description.

## Proposed outcome

1. **Each of the four tables gets a `BEFORE UPDATE` row trigger** calling
   `core.touch_system_updated_at()`, named and styled like the three from
   #110 (`touch_<table>_system_updated_at`).
2. **Every lookup table with a `system_updated_at` keeps it current**,
   whether a loader, a future write API or SQL makes the update.
3. **A test guards against the gap reopening.** Every table with a
   `system_updated_at` column must either have a history trigger or a
   `touch_*` trigger. This applies to tables added later too.

## Constraints

- **Depends on #110's function.** `core.touch_system_updated_at()` is
  created by the countries and administrative areas work. This change
  reuses it, and doesn't define a second one.
- **No history tables.** The lookup tables stay without history twins.
- **No data change.** Existing values aren't backfilled. They stay as each
  row's insert time until the row is next updated.
- **Migrations follow the Atlas rules** (the `atlas-migrations` skill).

## Success criteria

- Updating a row in any of the four tables, in a later transaction than its
  insert, moves its `system_updated_at` forward, even when the update
  doesn't set it.
- The guard test lists every table with `system_updated_at` and fails if
  one has neither kind of trigger.
- The migration only creates triggers, and the fixtures, integration and e2e
  tests pass.

## Open questions (carry into spec)

- **Where the guard test lives.** A migration integration test that queries
  `information_schema` and `pg_trigger`, or a unit test that parses the
  HCL?
- **One change or folded in.** Ship this as its own small PR after the
  countries work, or add it to that work's schema PR if both are ready at
  once?

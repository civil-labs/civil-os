# Intent: fix the improvement attribute history trigger

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Found in** | #177, the improvement type writes ([`../archive/improvement-type-writes/plan.md`](../archive/improvement-type-writes/plan.md), finding 9, amended) |

## Problem

**Every `UPDATE` or `DELETE` on `core.improvement_attributes` fails.**

The `BEFORE UPDATE OR DELETE` trigger `record_improvement_attributes_history`
calls `core.record_improvement_attributes_history()`, which copies the old
row into `core.improvement_attributes_history`. Its column list includes
`improvement_quality_id`, but the history table has no such column, so the
insert fails and so does the statement that fired it:

```
ERROR:  column "improvement_quality_id" of relation "improvement_attributes_history" does not exist
```

It has been this way since the initial migration (`49eb51b`). Inserts don't
fire the trigger, so loads that only insert work. What fails:

- a loader or operator that corrects or removes an improvement attribute
  row in place;
- any future improvement write API, which would update and delete these
  rows on every correction, change or boundary move;
- tests that need a history row. #177's delete test inserts one directly as
  a workaround.

**It's the only such mismatch.** Checked against the schema on 2026-12-08:
the other 30 `record_*_history` functions copy exactly the columns their
history tables have.

**Nothing caught it.** No civil-os code or test updates or deletes an
improvement attribute row, and no test exercises the history triggers as a
group.

## Proposed outcome

1. **The history table gains `improvement_quality_id`**, a nullable
   `bigint` with no foreign key, as its `improvement_condition_id` is. Old
   versions of an improvement then keep their quality, as they keep their
   condition and type.
2. **The trigger function is unchanged.** It already copies the right
   columns, once the table has them.
3. **A test exercises every history trigger.** For each table with a
   `record_*_history` trigger, a migration integration test updates and
   deletes a fixture row in a rolled-back transaction, and checks that the
   statement succeeds and that a history row appears. A test like this
   would have caught the bug, and it catches the next mismatch too.
4. **A `fix:` release.** The change is additive to the schema and invisible
   to the API.

## Constraints

- **The owner generates the migration.** The agent changes
  `schema.pg.hcl` only (`atlas-migrations` skill).
- **No backfill is needed.** The trigger has never succeeded, so the only
  history rows are ones inserted directly, which get `NULL`.
- **Adding a nullable column without a default** doesn't rewrite the table
  and takes only a brief lock.
- **Synthetic data only.**

## Success criteria

- `UPDATE` and `DELETE` on an `improvement_attributes` row succeed, and the
  old row, with its `improvement_quality_id`, appears in
  `improvement_attributes_history`.
- The new test covers every table with a history trigger and passes. It
  fails if a history table lacks a column its trigger copies.
- `TestDeleteImprovementType`'s history-only case
  (`services/database-writer/improvement_types_integration_test.go`)
  creates its history row through the trigger, by an `UPDATE` and back, as
  the archived plan first intended, instead of inserting it directly.

## Open questions (carry into spec)

- **The generic test's shape.** One test that discovers the triggers from
  the catalog (`pg_trigger`), or a fixed list? Discovering them covers new
  tables without anyone remembering to add them. Some history tables may
  have no fixture rows to update, in which case the test inserts one or
  skips the table and says so.
- **A schema-level check as well?** A static check that compares each
  function's insert column list with its history table, run in
  `mise run check`, would fail before any database starts. Is it worth the
  parsing, given the runtime test?
- **Whether this needs a spec at all**, or can go straight to a plan: the
  fix is one column and one test.

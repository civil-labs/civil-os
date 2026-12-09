# Plan: fix the improvement attribute history trigger

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (#180), from [`intent.md`](intent.md) (#178) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Two PRs, the second branched from `main` after the
  first has merged, never from its branch. The agent never pushes to
  `main`. The owner merges each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`).
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit, as an *Amended in PR N* note. If
  the departure changes the spec, the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks run locally, and their
  output goes in the PR description.
- **The agent never runs Atlas** and never writes in `database/migrations`.
  It changes `database/schema/schema.pg.hcl`, presents the change as the
  `atlas-migrations` skill describes, and the owner runs `mise run db:diff`
  and `db:validate`. The agent then reviews the generated SQL.
- **Synthetic data only.** Tests use the fixtures and rows they insert
  inside rolled-back transactions.
- **Disk.** Before building images or running the integration or e2e
  tests, the agent follows the `docker-disk-space` skill.

## Environment

Docker is reachable from the session, so `mise run test:integration` and
the e2e tests run locally, on `postgis/postgis:18-3.6`.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. If the default stack holds the
ports, the agent asks the owner before stopping it, and checks that
nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `fix/improvement-attribute-history` | `fix: record improvement attribute history` | patch |
| 2 | `docs/archive-improvement-attribute-history` | `docs: archive the improvement attribute history docs` | none |

PR 1 branches after this plan merges.

## Findings from planning

These were checked against `main` (`95bbc53`) and fill in what the spec
leaves to the implementation.

1. **#181 merged first.** The history function hardening (`3fe4c6c`)
   is on `main`, so this fix removes `TestDefinerFunctions`' exception for
   `core.improvement_attributes`
   (`historyProbeExceptions` in `database/migrations_integration_test.go`),
   as both specs agreed. It is the map's only entry. The map and the skip
   in `probeHistoryFunctions` go with it: with no entries they are dead
   code, and the hardening spec says any other table the probe can't
   exercise fails the test, which it then does.
2. **The history functions all live in `core`.** The spec's guard test
   finds each trigger "whose function is `record_<table>_history` in the
   table's schema". That's not quite so: the functions for
   `geo.parcel_geometry` and `geo.improvement_geometry` are
   `core.record_parcel_geometry_history` and
   `core.record_improvement_geometry_history`, while their history tables
   are in `geo`, beside the base tables. The test matches the function by
   name in any schema outside the system schemas, and looks for
   `<table>_history` in the base table's schema. That finds the same 33
   tables as `historyTables` (which requires `core`) and doesn't miss a
   future function put elsewhere. This corrects a wording slip in the
   spec without changing what it decides.
3. **The two missing rows are already inserted once.**
   `probeHistoryFunctions` inserts a `core.system_settings` row and a
   `geo.improvement_geometry` row on the first fixture improvement. Step
   1.1 moves the two inserts into a helper, `seedHistoryTables(t, tx)`,
   that both tests call.
4. **No table refers to `improvement_attributes`**, so its `DELETE`
   succeeds outright (criterion 1). Fixture improvements 1 to 17 have
   quality 1 (`fid('52000000', 1)`); improvement 18's rows have none. The
   criterion 1 test takes improvement 1's current row, so the copied
   `improvement_quality_id` is not `NULL`.
5. **The migration.** In `table "improvement_attributes_history"`
   (`schema.pg.hcl` line 1677), the column goes after
   `improvement_condition_id`. Expected SQL, one statement:
   `ALTER TABLE "core"."improvement_attributes_history" ADD COLUMN "improvement_quality_id" bigint NULL;`
6. **The workaround** is the direct `INSERT INTO
   core.improvement_attributes_history` in `TestDeleteImprovementType`
   (`services/database-writer/improvement_types_integration_test.go`,
   about line 279), with the comment citing finding 9 of the improvement
   type plan.
7. **References to this folder.** `git grep improvement-attribute-history`
   finds the exception's reason string (removed in step 1.2) and
   `docs/history-function-hardening/intent.md` line 9. PR 2 repoints the
   latter.
8. **No grants.** The trigger function is `SECURITY DEFINER`, and the new
   column is read by no one.

## PR 1: the fix (`fix/improvement-attribute-history`)

**1.1 The guard test** (`test: exercise every history trigger`):
- `database/migrations_integration_test.go`: `TestHistoryTriggers`, as
  the spec's [guard test](spec.md#the-guard-test) describes, with the
  catalog query of finding 2. On the fixture database, in one transaction
  rolled back at the end, a savepoint per table:
  - `UPDATE … SET trace_id = trace_id` on one row by `ctid`: must succeed
    and add exactly one history row;
  - `DELETE` that row: must succeed and add one more, or fail with
    `23503`; any other error fails.
  - Every failure is collected and reported, naming the table, the
    statement and the error. The test logs how many tables it checked.
  - Fails if no trigger is found, if a `<table>_history` is missing, or if
    a table has no rows after seeding, naming it.
- `seedHistoryTables` (finding 3), called by both tests.
- The agent runs the test before 1.2 and records its output in this plan
  as an *Amended in PR 1* note and in the PR description (criterion 3).
  Expected: 32 tables pass, `core.improvement_attributes` fails on the
  `UPDATE` with the intent's error.

This commit builds, and its test fails on `core.improvement_attributes`
until 1.2; the PR is merged as one squash commit.

*Amended in PR 1:* the `DELETE` also accepts `23001`. Thirteen foreign
keys are declared `ON DELETE RESTRICT` (on `parcels`, `improvements`,
`parties`, `valuations`, `zoning` and others), and Postgres reports them
as `restrict_violation`, not `23503`. Both are raised by the foreign-key
triggers, which run after `BEFORE` row triggers, so the spec's reasoning
holds for both. Output before the fix (`TestHistoryTriggers` on this
commit):

```
core.improvement_attributes: UPDATE: ERROR: column "improvement_quality_id" of relation "improvement_attributes_history" does not exist (SQLSTATE 42703)
checked 32 of 33 tables with a history trigger
--- FAIL: TestHistoryTriggers
```

**1.2 The column** (`fix: record improvement attribute history`):
- `schema.pg.hcl`: the column of finding 5. The agent presents the change
  and the expected SQL; the owner generates the migration; the agent
  reviews it and runs `scripts/check-migrations-size.sh`.
- `TestImprovementAttributesHistory` (criterion 1), in
  `database/migrations_integration_test.go`: on the fixture database, in
  a rolled-back transaction, update improvement 1's current
  `improvement_attributes` row, check that one history row appears with
  its old `improvement_quality_id`; delete it and check a second.
- Remove `historyProbeExceptions` and its skip (finding 1).

**1.3 The workaround goes** (`test: record the history-only referrer by trigger`):
- `TestDeleteImprovementType`: replace the direct insert (finding 6) with
  two `UPDATE`s of improvement 15's current row, to the temporary type and
  back, as the spec says. The comment says the trigger writes the history
  row (criterion 4).

**Checks:**
- `mise run check`.
- `mise run test:integration`, with `TestHistoryTriggers` reporting 33
  tables and `TestDefinerFunctions` probing 33 of 33.
- The e2e tests in their own compose project (criterion 5).
- The owner's `db:validate` output and the reviewed migration, in the PR
  description.

## PR 2: archive the docs (`docs/archive-improvement-attribute-history`)

Branched from `main` after PR 1 merges and the final verification passes.
One commit, `docs: archive the improvement attribute history docs`:
- `git mv docs/improvement-attribute-history docs/archive/improvement-attribute-history`,
  fixing relative links (the intent and spec cite
  `../archive/improvement-type-writes/plan.md`, which becomes
  `../improvement-type-writes/plan.md`).
- `docs/history-function-hardening/intent.md` points to the archive
  (finding 7). Any other hit from
  `git grep -n 'improvement-attribute-history'` too.

**Checks:** `mise run check`, every rewritten link resolves, and the
`git grep` finds nothing outside the archive.

## Final verification (before reporting the feature done)

Check against `main` after PR 1 merges, and list the evidence in PR 2's
description:
- Acceptance criteria 1 to 5, each mapped to the test or output that
  covers it.
- `mise run test:integration` passes on `main`.

## Owner decisions

None open. Finding 1 removes the exception map rather than leaving it
empty; finding 2 corrects the spec's wording about function schemas.
Neither changes what the spec decides.

## Risks

| Risk | Mitigation |
|---|---|
| The `ALTER TABLE` waits on a long transaction holding a lock on the history table and blocks writers behind it. | The table is only written by the trigger, which has never succeeded; the statement is brief. Operators run migrations in a quiet window as usual. |
| The guard test's `DELETE` on a table with `ON DELETE CASCADE` referrers fires other history triggers. | They write history rows in other tables, which the test doesn't count; it counts only the table under test. The transaction is rolled back. |
| Once updates work, a loader that had worked around the failure behaves differently. | Intended. The release notes say updates and deletes on `core.improvement_attributes` work again. |

## Out of scope for this plan (per spec)

Reading improvement history through the API; improvement write APIs;
pinning the history functions' `search_path` (Atlas can't state it, #181).

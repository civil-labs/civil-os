# Plan: harden the history trigger functions

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md), from [`intent.md`](intent.md) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged, with the fix. |

## Ground rules

- **One PR, opened only when everything is ready** (owner, 2026-12-08).
  The branch `fix/history-function-search-path` stays local, unpushed,
  until the owner has verified the spec and plan locally and the fix is
  implemented and checked. Then it's pushed and opened once, holding the
  intent, spec, plan and fix together.
- Every commit builds (`go build ./...`), and every test passes at every
  commit.
- Any departure from this plan is recorded in this file in the same
  commit, as an *Amended* note. If it would change the spec, the agent
  stops and asks the owner first.
- **The owner runs Atlas.** The agent changes `schema.pg.hcl` only, and
  never writes in `database/migrations`. The owner runs `mise run db:diff`
  and `db:validate`, and no migration is edited by hand. The agent then
  reviews the generated SQL.
- **Synthetic data only.** The guard test creates its own role and schema
  inside a rolled-back transaction.
- **Docker.** Before builds, integration runs and e2e runs, the agent
  follows the `docker-disk-space` skill. The e2e tests and the reproduction
  run in compose project `civil-os-e2e`, never the default stack.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `fix/history-function-search-path` | `fix: stop callers redirecting the history trigger functions` | Go module patch; public API unchanged |

No archive PR: once this merges, the folder moves to `docs/archive/` with
the next archive PR of any feature, or by the owner on request.

## Findings from planning

1. **The bodies are uniform.** In all 33 functions the names to qualify
   occur exactly as `timestamptz := now();` (33), `tstzrange(` (33) and
   `TG_OP = '` (132, four per function). A script can rewrite them,
   asserting those counts, and nothing else in the bodies changes.
2. **No other function is `SECURITY DEFINER`.** The other 8 functions in
   the schema are invokers.
3. **Atlas replaces changed functions with `CREATE OR REPLACE`**
   (migration `20261124181222`), which keeps owners and grants, and drops
   any pin not restated (confirmed, spec Background).
4. **The probe needs a non-superuser role.** The test containers connect
   as a superuser, which can `CREATE ROLE` and `SET ROLE`. The role and
   schema vanish when the transaction rolls back. Roles are cluster-wide,
   but a rolled-back `CREATE ROLE` leaves nothing behind.
5. **`core.improvement_attributes` can't be updated** until #180's fix
   lands. The probe lists it as the one known exception.
6. **A pinned `search_path` costs a little per call.** Postgres saves and
   restores the setting around each call, so each history trigger firing
   pays it. If the pin ships, step 1.5 measures it on a bulk update.
   Qualified names cost nothing extra.

## PR 1 (`fix/history-function-search-path`)

**1.1 Docs** (`docs: intent, spec and plan to harden the history trigger
functions`). The intent is already committed on the branch (`b50bd5d`).
The spec and plan join it once the owner has verified them. The commits
may be squashed into one.

**1.2 The guard test, run against `main`'s schema.** The agent writes
`TestDefinerFunctions` (spec, The guard test) and runs it before changing
the HCL, and saves the output: part 2 should record the migration role. Nothing is committed
in this step. The output goes in the PR description.

**1.3 The HCL change.** A script rewrites the 33 bodies (finding 1),
asserts the counts, and adds the header comment line. The agent reviews
the diff by eye on three functions, including one that writes to `geo`.

**1.4 Try the pin, then the migration** (owner, 2026-12-08: tried in
the fix, not checked beforehand). The agent adds a guessed configuration
attribute to one function (spec, The pin in the HCL), and the owner runs
`db:diff`:
- if Atlas accepts it and the migration shows `SET search_path`, the
  agent adds it to all 33 and the owner generates the migration;
- if not, the agent removes it, the plan records which attribute names
  were tried as an *Amended* note, and the owner generates the migration
  for the qualified bodies alone. No `ALTER FUNCTION` is added by hand.

*Amended in step 1.4:* Atlas rejected the trial. A `config { search_path
= "pg_catalog, pg_temp" }` block in a `function` failed `db:diff` with
`unknown block type config in block of type function`. The pin doesn't
ship, `historySearchPathPinned` stays `false`, and the fix is the
qualified bodies alone, as the spec allows.

The agent reviews the migration: 33 `CREATE OR REPLACE FUNCTION`
statements (each with `SET search_path` if the pin is in), and no table
changes. It runs `scripts/check-migrations-size.sh`.

**1.5 The fix commit** (`fix: stop callers redirecting the history
trigger functions`): the HCL, the migration and `atlas.sum`,
`TestDefinerFunctions`, and the `CLAUDE.md` known mistake. Before
committing:
- `TestDefinerFunctions` passes, both parts and every run.
- If the pin is in, the per-call cost (finding 6): on a throwaway database, time
  `UPDATE core.parcel_attributes SET trace_id = trace_id` over 100,000
  synthetic rows, with the pin and with it reset. The numbers go in the
  PR description. If the pin costs more than 10% the agent stops and asks
  the owner.

**Checks before pushing:**
- `mise run check`, `mise run test:integration` and the e2e smoke tests,
  in `civil-os-e2e`;
- the 2026-12-08 reproduction, rerun on a `civil-os-e2e` database with the
  fix, records nothing as the function owner (spec, criterion 4);
- `scripts/check-migrations-size.sh`;
- the generated-code freshness check (nothing should change);
- `git grep` finds no unqualified `now()` or `tstzrange(` in the history
  functions.

Then the agent pushes the branch and opens the PR. The description carries
the step 1.2 output, the timing, the checks, the release notes text from
the spec, and the merge-order note about #180.

## Owner decisions

1. **Whether the pin ships** depends only on what Atlas accepts in step
   1.4 (owner, 2026-12-08). The owner runs `db:diff` there.
2. **The release notes wording**, especially how much to say about the
   hole. The spec's draft describes the fix and the operator check, not the
   reproduction.
3. **Timing.** The PR is the first public mention. Deployments upgrade
   after the release; the owner may want the release cut as soon as it
   merges.

## Risks

| Risk | Mitigation |
|---|---|
| The HCL can't state the pin, so qualification is the only layer, and a later edit adds an unqualified name. | The guard test's probe runs every history function against shadow functions and fails on any redirect. The `CLAUDE.md` entry says how to write them. |
| The script misses an occurrence or changes behaviour. | It asserts exact counts. `TestDefinerFunctions` runs the unpinned bodies against shadow functions, and #180's test and the e2e tests check that history is still recorded. |
| #180 and this PR conflict. | They touch different parts of the HCL. Whichever merges second rebases, and removes the probe's `improvement_attributes` exception if this one is second. |
| The pin, if it ships, slows bulk updates. | Measured in step 1.5, with a stop at 10%. |
| The PR discloses the hole before deployments upgrade. | Owner decision 3. The release notes give operators a query to check exposure. |

## Out of scope for this plan (per spec)

A least-privilege owner role; deployments' grants; simplifying the
functions' control flow; invoker functions.

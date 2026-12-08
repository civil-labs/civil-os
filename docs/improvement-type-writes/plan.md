# Plan: improvement type write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (#174), from [`intent.md`](intent.md) (#163) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Two PRs, the second branched from `main` after the
  first has merged, never from its branch. The agent never pushes to
  `main`. The owner merges each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`).
- **A proto change and its handlers are one commit** (`CLAUDE.md`): the
  commit that changes a proto regenerates the code and changes the reader,
  writer and gateway handlers, with real code, and their unit and handler
  tests.
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit, as an *Amended in PR N* note. If
  the departure changes the spec, the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks run locally, and their
  output goes in the PR description.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`.
- **The agent never runs Atlas** and never writes in `database/migrations`.
  It changes `database/schema/schema.pg.hcl`, presents the change as the
  `atlas-migrations` skill describes, and the owner runs `mise run db:diff`
  and `db:validate`. The agent then reviews the generated SQL.
- **Synthetic data only.** Tests use the fixture types Single family
  dwelling and Retail building, the fixture improvements, and rows they
  create.
- **Every write runs in one transaction** that sets `trace_id` on every row
  it inserts or updates.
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
| 1 | `feat/improvement-type-writes` | `feat: add improvement type write APIs` | public-api minor and Go module |
| 2 | `docs/archive-improvement-type-writes` | `docs: archive the improvement type writes docs` | none |

One implementation PR and one release ([spec, owner
decision](spec.md#owner-decisions) 2): `core.normalize_name` has been in
every release since v0.10.0, so a deployment runs the clash query on its
current release before upgrading. PR 1 branches after this plan merges. The
land use writes it builds on (#171) are already on `main`.

## Findings from planning

These were checked against the code and fill in what the spec leaves to
the implementation.

1. **The shared code is in one file.** `services/database-writer/land_uses.go`
   holds:
   - the generic parts: `lookupTable` (with `checkNameFree`, `lock`,
     `checkEtag`, `create`, `correct`, `delete`), `lookupFields`,
     `checkPaths`, `checkFields`, `checkLen`, `masked`, `trimName`,
     `columns` and the `typeID` it calls, `setNames`, `checkLegacyID` and
     the length constants;
   - the land use parts: `LandUseServer` and its `write` helper, the
     `landUses` and `landUseTypes` tables, `readLandUse`,
     `readLandUseType`, the two `…Fields` converters and the six handlers.

   Step 1.1 moves the generic parts to `lookup_tables.go` unchanged, except
   that the length constants lose their `LandUse` prefix
   (`maxLandUseNameLen` becomes `maxNameLen`, and so on). The type-ID
   handling in `columns` stays keyed on the `land_use_type_id` path, which
   improvement types never name.
2. **The constraint mapping is a switch.** `landUseConstraintError` in
   `errors.go` switches over four unique indexes and two foreign keys. Step
   1.1 replaces it with a table of rules (SQLSTATE, table, constraint →
   Connect code and message) and one `lookupConstraintError`, and step 1.4
   adds the improvement type rows. Unique violations still match by
   constraint name alone, since index names are unique per schema. Foreign
   keys also match the table, since `fk_*` names repeat across tables.
3. **The writer's `write` helper moves with the server code.** Each server
   keeps a `write` method, since `inTx` takes the server's pool and logger.
   A shared generic function over `lookupTable` would save a few lines and
   is optional.
4. **Etag kind 8.** `internal/etag` has kinds 1 to 7. `KindImprovementType`
   is 8. `etag_test.go` uses kind 8 as its unknown-kind probe
   (`"kind 8": withKind(8)`), so that probe moves to 9, and `allKinds` gains
   the new kind, as happened for land uses.
5. **The read needs one column.** `GetImprovementTypes` in
   `services/database-reader/improvements.go` selects `public_id`, `code`,
   `name` and `description`. It gains `system_updated_at`, encoded as the
   etag. No other read returns an `ImprovementType`.
6. **The gateway's `ImprovementServer` has only a reader client.** PR 1
   gives it a writer client, set in `main.go` when `DBWriterHost` is, as
   `LandUseServer` has. `mapImprovementTypes` copies `Etag`; the mapper
   test `checkMapMapper` fails if it doesn't.
7. **The gateway's tests cover new RPCs automatically.** `TestPublicRPCs`
   requires a handler and mirrored mesh messages for every public method,
   and `TestMeshServiceNames` accepts `ImprovementsWriteService`. Every
   existing `ImprovementsService` RPC is `NO_SIDE_EFFECTS`, so a
   `TestImprovementWritesListed` like the land use one can tell the three
   writes from the reads.
8. **The referrer queries.** For the type's `improvement_type_id`:
   - **improvement:** `SELECT public_id FROM core.improvements WHERE
     improvement_id IN (SELECT DISTINCT improvement_id FROM
     core.improvement_attributes WHERE improvement_type_id = $1)`, using
     `idx_improvement_attributes_improvement_type_id`, voided improvements
     included;
   - **old version of improvement:** each improvement probed with `EXISTS`
     on `improvement_attributes_history` through
     `idx_improvement_attributes_history_improvement_id`, stopping at the
     limit, as for land uses.
9. **A history-only referrer can be set up by SQL.** No improvement write
   API exists yet, but `record_improvement_attributes_history` fires on
   `UPDATE`. Updating a fixture improvement's current row to a new type,
   then back, leaves the new type only in a history row (criterion 5).

   *Amended in PR 1:* the trigger can't run. Since the initial migration,
   `core.record_improvement_attributes_history` copies
   `OLD.improvement_quality_id` into `improvement_attributes_history`,
   which has no such column, so every `UPDATE` or `DELETE` on
   `improvement_attributes` fails. Fixing that is a schema change outside
   this feature. The test inserts the history row directly instead, which
   still exercises the delete check.
10. **The fixtures fit.** "Single family dwelling" and "Retail building"
    normalize apart, so `TestFixturesLoad` passes with the new index.
    Improvements on fixture parcels 1 to 12 have Single family dwelling;
    the rest have Retail building. `internal/testutil` has
    `ImprovementTypePrefix` and `ImprovementID`.
11. **Authorization needs no change.** The default policy opens the new
    methods to any authenticated caller, as the spec decides.
12. **Grants.** The writer's role needs `INSERT`, `UPDATE` and `DELETE` on
    `core.improvement_types`, and `SELECT` on `core.improvements`,
    `core.improvement_attributes` and `core.improvement_attributes_history`.
    PR 1's description lists them.

## PR 1: the writes (`feat/improvement-type-writes`)

**1.1 Shared writer code** (`refactor: share the writer's lookup table code`):
- Move the generic parts (finding 1) from `land_uses.go` to
  `lookup_tables.go`, and their unit tests from `land_uses_test.go` to
  `lookup_tables_test.go`.
- Replace `landUseConstraintError` with the rule table and
  `lookupConstraintError` (finding 2). `TestLandUseConstraintError` becomes
  `TestLookupConstraintError`, with the same cases.
- No behaviour change. The land use integration and gateway tests pass
  unchanged (criterion 7).

**1.2 Unique normalized names** (`feat: unique normalized improvement type names`):
- `schema.pg.hcl`: in `improvement_types`, replace `idx_improvement_types_name`
  with `idx_improvement_types_name_unique` on `core.normalize_name(name)`.
- The agent presents the change and the expected SQL (one `DROP INDEX`, one
  `CREATE UNIQUE INDEX`), the owner generates the migration, and the agent
  reviews it and runs `scripts/check-migrations-size.sh`.
- `TestNormalizeName` gains criterion 8: inserting an improvement type named
  `"RETAIL BUILDING"` by SQL fails on `idx_improvement_types_name_unique`.

**1.3 Etags** (`feat: improvement type etags`), one commit:
- `internal/etag`: `KindImprovementType` (finding 4).
- Public and mesh protos: `ImprovementType.etag = 5`. `mise run generate`.
- Reader: `GetImprovementTypes` sets the etag (finding 5).
- Gateway: `mapImprovementTypes` copies it.
- Tests: a reader integration test that every `ImprovementType` carries an
  etag decoding to its row's `system_updated_at` (criterion 9); the etag
  unit tests.

**1.4 The writes** (`feat: improvement type writes`), one commit:
- Public protos: the three RPCs, `ImprovementTypeFields` and the request and
  response messages from the spec, with protovalidate rules, and the
  `field_mask.proto` import. Mesh: `ImprovementsWriteService` with the same
  messages, no rules. `mise run generate`.
- Writer: `improvement_types.go` with the `improvementTypes` table
  (finding 8), `readImprovementType`, and an `ImprovementServer` with the
  three handlers, registered in `newHandler`. The improvement type rows in
  the constraint rule table.
- Gateway: the three handlers through `forwardWrite`, and the writer client
  (finding 6).
- Tests: writer unit tests for the new rule rows; gateway tests for
  validation, `Unavailable` without a writer, `traceparent`, and the
  writes list (criterion 10).

**1.5 Writer integration tests** (`test: improvement type writes`), in
`services/database-writer/improvement_types_integration_test.go`: criteria
1 to 6, each checking the rows written and their `trace_id`. Criterion 5's
history-only case follows finding 9, as amended.

**1.6 e2e and docs** (`docs: improvement type writes`):
- `test/e2e/smoke_test.go`: criterion 11. Create a type, correct it, read
  it back, and delete it, deleting any leftover from a failed run first.
- `api/proto/public/README.md`: the three writes in the `ImprovementsService`
  row, and improvement types in the reference data bullet, pointing at the
  land use bullet for how names are normalized.
- `docs/architecture.md`: the writer serves `ImprovementsWriteService`.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` against `main` and against the last `public-api-v*` tag.
- `mise run test:integration`, including the migration tests.
- The e2e tests in their own compose project.
- `npm pack --dry-run` of `sdk/js` exports `ImprovementTypeFields` and the
  write messages.
- The owner's `db:validate` output, the clash query and the grants
  (finding 12), in the PR description.

## PR 2: archive the docs (`docs/archive-improvement-type-writes`)

Branched from `main` after PR 1 merges and the final verification passes.
One commit, `docs: archive the improvement type writes docs`:
- `git mv docs/improvement-type-writes docs/archive/improvement-type-writes`,
  fixing relative links.
- Every citation of `docs/improvement-type-writes/` elsewhere points to the
  archive, found with `git grep -n 'improvement-type-writes'`, including
  code comments and the affordance type and reverse lookup intents.
- `mise run generate` if a proto comment changed.

**Checks:** `mise run check`, `buf format`, generated-code freshness,
`go vet -tags integration,e2e,perf ./...`, every rewritten link resolves,
and the `git grep` finds nothing outside the archive.

## Final verification (before reporting the feature done)

Check against `main` after PR 1 merges, and list the evidence in PR 2's
description:
- Acceptance criteria 1 to 11, each mapped to the test that covers it.
- `openapi.yaml` has the three new paths.
- `npm pack ./sdk/js` exports the new messages.
- `buf breaking` against the last release passes without `!`.

## Owner decisions

None open. The spec's four decisions (2026-12-08) settle the
implementation: normalization as land uses, one release, no history index,
and shared writer code.

## Risks

| Risk | Mitigation |
|---|---|
| A deployment has type names that already normalize alike, and the migration fails. | Operators run the clash query on their current release (v0.10.0 or later) and rename first. PR 1's description and the release notes carry it. |
| Moving the shared code changes land use behaviour. | Step 1.1 is its own commit with no behaviour change, and the land use integration, gateway and e2e tests pass unchanged. |
| Loaders that insert type names differing only in case now fail. | Intended. The release notes say so. |
| A successful `DeleteImprovementType` probes every improvement's history. | Accepted by the owner. Deletes are rare. |
| A writer role without the new grants fails writes with `Internal`. | PR 1 lists them; the writer logs the SQLSTATE. |

## Out of scope for this plan (per spec)

Writes to improvements, improvement conditions, improvement qualities and
affordance types; merging types; history, voiding and undeleting; unique
codes; returning `legacy_id`, pagination and single-item reads; reverse
lookups; batch writes; a restrictive default policy.

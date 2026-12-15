# Plan: neighborhood write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `fe9ceb3`, #217), from [`intent.md`](intent.md) (#191, amended in #214) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-15 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in five PRs (PR 1–PR 5 below). Each
  is branched from `main` **after the previous one has merged**, never from
  another PR's branch. The agent never pushes to `main`. The owner merges
  each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`) and passes `mise run check`. A proto
  change, its regenerated code and every handler it needs are one commit.
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit. If the departure changes the
  spec, the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks are run locally, and
  their output goes in the PR description before the PR is reported as
  done.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`.
- **The schema changes in HCL only.** The agent edits
  `database/schema/schema.pg.hcl`, and the owner reviews it and generates
  the migration, following `.claude/skills/atlas-migrations/SKILL.md`. The
  agent never runs Atlas or writes in `database/migrations`.
- **Synthetic data only.** Tests use the fixture names and names they make
  up in the same style.
- **Every query treats voided parcels as absent**, except the referrer
  check on a neighborhood delete, which the spec says counts them.
- **Every assignment write runs in one transaction** that first locks the
  parcel's identity row with `SELECT … FOR UPDATE` (`lockParcel`), and sets
  `trace_id` on every row it inserts or updates.

## Environment

Docker is reachable from the session, so `mise run test:integration` and
the e2e tests run locally.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. The default compose project holds
data the owner keeps, so it is never taken down. If it is running, it holds
the ports, and the agent asks the owner before stopping it. Before running
the e2e tests, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/legal-only-neighborhoods` | `feat!: legal-only neighborhoods, each in one definition` | breaking: public-api, Go module, migration |
| 2 | `feat/neighborhood-definition-writes` | `feat: create, correct and delete neighborhoods and definitions` | public-api minor and Go module |
| 3 | `feat/create-correct-change-parcel-neighborhoods` | `feat: create, correct, change and delete parcel neighborhoods` | public-api minor and Go module |
| 4 | `feat/retire-parcel-neighborhoods-boundaries` | `feat: retire parcel neighborhoods and correct their boundaries` | public-api minor and Go module |
| 5 | `docs/archive-neighborhood-writes` | `docs: archive the neighborhood writes docs` | none |

PR 1 is the schema and the read side: the table rename, legal-only
assignments, the definition link, the new fixtures, the etag kinds, the
changed reads and the new `GetParcelNeighborhoodsByParcelId`. Everything a
write returns exists and is tested before any write does. It is the only
breaking PR. PR 2 adds `NeighborhoodsWriteService` with the six system-time
writes. PR 3 adds the four assignment writes that never move a bound, and
PR 4 the three that do. PR 5 moves the docs to the archive.

**Deploying PR 1's release.** Its migration fails on a database that still
has neighborhoods, so a deployment runs the spec's pre-migration script
first, then migrates, then reloads its neighborhoods. A reader or writer
from an earlier release can't run against the migrated database: their
queries name the old table and `is_legal`. The release notes say so, and
carry both scripts.

## Owner decisions

None open. The spec merged on 2026-12-15 as written, so its *proposed*
choices are taken as accepted:

- no field mask on assignment writes;
- `CreateParcelNeighborhood` names only the neighborhood;
- creating where rows exist is `AlreadyExists`;
- existing rows outside a parcel's life aren't checked until a write adds
  time around them;
- assignment writes lock the parcel `FOR UPDATE` and the neighborhood
  `FOR KEY SHARE`.

The owner also decided, after the spec, that `VoidParcel` stays as it is:
a parcel's assignments are hidden with it and never block voiding.

The owner reviews the HCL change in PR 1 and generates the migration
(step 1.2).

## Findings from planning

These were checked against the code on `main` at `fe9ceb3`.

1. **What names the old table or `is_legal`.** PR 1 changes every one:

   | Where | What |
   |---|---|
   | `database/schema/schema.pg.hcl` | the tables, their constraints and indexes, `record_parcel_neighborhood_definitions_history` and its trigger, `history_immutable`, and `idx_neighborhood_definitions_id_is_legal` |
   | `database/fixtures/synthetic.sql` | the definitions' and assignments' inserts |
   | `services/database-reader/neighborhoods.go` | `is_legal` in `GetNeighborhoodDefinitions`; the `used` subquery behind `neighborhood_definition_ids` and its filter |
   | `internal/parcelrow/parcelrow.go` | the neighborhood join, with its `legal_valid_range IS NULL` branch |
   | `services/database-writer/parcel_cascade.go` | the `parcelChildren` entry: table, row ID, `is_legal` filter and label |
   | `internal/testutil/fixtures.go` | the neighborhood constants |
   | Tests | `neighborhoods_integration_test.go` and `integration_test.go` (reader), `parcels_lifecycle_integration_test.go` (writer, line 110 names the table), `handlers_test.go` (gateway), `test/e2e/smoke_test.go` (`GetIsLegal`, the non-legal definition) |

   The migration tests that walk the history tables
   (`TestHistoryTriggers`, `TestDefinerFunctions`, `seedHistoryTables`)
   find tables through the catalog, so they follow the rename without
   changes.
2. **The release before the proto change is still correct.** Once every
   definition is legal and every neighborhood has one definition, the old
   messages can be filled truthfully: `is_legal` is always true, and
   `neighborhood_definition_ids` is a list of one. So step 1.2 changes the
   schema and the SQL behind the old messages, and step 1.3 changes the
   messages. Neither is a stub.
3. **The migration is two files, and drops the old tables.** Atlas
   generated the table rename as a drop and a create, with no rename
   prompt. The owner accepted losing every assignment and its history on
   2026-12-15 (spec, Schema). Generated in one pass, Atlas dropped
   `neighborhood_definitions.is_legal` before the old assignment table
   whose composite key uses it, and `db:validate` failed. So:
   - **Pass A** is `main`'s schema without the old assignment tables,
     their trigger and function: three `DROP` statements.
   - **Pass B** is the full HCL.

   Both are committed with the HCL in step 1.2.
4. **Testing the pre-migration script** (spec criterion 13) uses the
   existing `migrated(t, marker)` helper in
   `database/countries_areas_integration_test.go`, which applies every
   migration before the one containing `marker` and returns the rest. The
   test seeds old-shape rows by SQL (the fixtures are already in the new
   shape), as `TestAreaCountryMigrationBlocks` does. The marker is a
   string only the new migration contains, picked once it's generated.
5. **The timeline code keys rows by one column.** `timeline.load` is the
   only method that reads `owner`. Step 3.1 adds a `scope` column and
   `scopeID` value to `timeline`, and a method
   `(tl timeline) in(scopeID int64) timeline` that returns a copy with the
   ID set. `load` adds `AND <scope> = $2` when `scope` is set. Existing
   timelines leave it empty, so no caller changes. The parcel neighborhood
   timeline is `parcelNeighborhoods.in(definitionID)`, with `owner:
   "parcel_id"`.
6. **The lookup-table code fits definitions, nearly fits neighborhoods.**
   `lookupTable` (`lookup_tables.go`) does create, correct and delete with
   `core.trim_space` names, `normalize_name` uniqueness, etags and
   referrer groups. Definitions use it as is. Neighborhoods need their
   uniqueness scoped to a definition. Step 2.1 adds an optional `scope`
   column to `lookupTable`: `checkNameFree` then compares only rows with
   the same scope value, `create` inserts it, and `lock` returns it, so
   `correct` checks within the row's own definition. Land uses and the
   types leave it empty.
7. **The neighborhood referrer check is indexed.** The spec says a delete
   scans the assignment history twin, but it has an index on
   `neighborhood_id`
   (`idx_parcel_neighborhood_definitions_history_neighborhood_id`, renamed
   in PR 1). The current table has one too. So the check is two index
   lookups. Definitions' referrer group is `core.neighborhoods` by
   `neighborhood_definition_id`, indexed in PR 1.
8. **The parcel's life.** Assignment writes that add time check it as
   `CorrectParcelGeometry` does: `parcelAttributes.load` and `uncovered`.
9. **Etag kinds.** The last kind is `KindPartyAttributes = 10`. PR 1 adds
   `KindNeighborhood = 11`, `KindNeighborhoodDefinition = 12` and
   `KindParcelNeighborhood = 13`.
10. **The gateway's `NeighborhoodServer`** has no writer client. PR 2 adds
    one, wired in `main.go` when `DBWriterHost` is set, as for parties.
11. **Writer grants.** Compose runs the writer as `postgres`. Elsewhere its
    role needs `INSERT`, `UPDATE` and `DELETE` on `core.neighborhoods`,
    `core.neighborhood_definitions` and `core.parcel_neighborhoods`, and
    `SELECT` on `core.parcel_neighborhoods_history`. The migration drops
    and recreates the assignment tables, so their grants go with them
    (spec, Mesh, reader, writer and gateway): PR 1's description lists
    what the reader and the cascade need again. PRs 2 and 3 list what each
    needs in their descriptions, and the owner applies them. Nothing here touches the deployment repos.

## PR 1: legal-only neighborhoods (`feat/legal-only-neighborhoods`)

**1.1 Etag kinds** (`feat: etag kinds for neighborhoods and their assignments`):
the three kinds of finding 9 in `internal/etag`, with round-trip and
wrong-kind cases in its tests.

**1.2 Schema, fixtures and queries** (`feat!: legal-only neighborhoods, each in one definition`),
one commit, protos unchanged (finding 2):

- HCL, as the spec's Schema section says, with the new names everywhere.
- `mise run check`. Then the agent stops and gives the owner the HCL to
  review, with finding 3's expectations. Once the owner approves, they run
  `mise run db:diff` and `mise run db:validate`, and the agent reviews the
  generated migration against finding 3 before committing it with the HCL.
- Fixtures, as the spec's Fixtures section says: definition 2 becomes
  'Fixture wards'; Fixture Ward A (3, formerly Fixture Market Area); a new
  North Fixture (5) in definition 2; Unused Fixture (4) in definition 1;
  every assignment with a range. The header comment of `synthetic.sql`
  describes them.
- `internal/testutil/fixtures.go`: `DistrictDefinition = 1`,
  `WardDefinition = 2`, `NorthNeighborhood`, `SouthNeighborhood`,
  `WardANeighborhood = 3`, `UnusedNeighborhood`, `WardNorthNeighborhood =
  5`, `NeighborhoodHistoryParcel = 10`, `DatedWardParcel = 6` and
  `WardNorthParcel = 7`, replacing the non-legal names.
- Reader: `GetNeighborhoodDefinitions` returns `is_legal = true` for every
  row. `GetNeighborhoods` fills `neighborhood_definition_ids` with the one
  definition, and filters on `n.neighborhood_definition_id`, so it returns
  the definition's neighborhoods, used or not.
- `internal/parcelrow`: the join names `core.parcel_neighborhoods` and
  drops the `IS NULL` branch.
- Cascade: the entry names the new table and ID column, loses its filter,
  and labels a row `'neighborhood assignment under definition ' ||
  j.public_id`.
- The tests of finding 1 move to the new fixtures and names.
  `TestFixturesLoad` passes. The cascade test helper drops its non-legal
  filter, and orders rows by both bounds so two rows with the same start
  compare stably.

**1.3 Protos and the new read** (`feat!: neighborhood messages without is_legal, and parcel neighborhood reads`),
one commit:

- Public and mesh `NeighborhoodDefinition` and `Neighborhood` as the spec's
  Messages section says, with field numbers reused. `ParcelNeighborhood`,
  `GetParcelNeighborhoodsByParcelIdRequest`/`Response`, and the RPC on
  `NeighborhoodsService` and `NeighborhoodsReadService`. Validation as the
  spec says. Field and RPC comments say every definition is dated and a
  neighborhood belongs to one definition. The parcel messages' comments on
  `neighborhood_id` and `neighborhood_definition_id` drop "for a legal
  definition".
- `mise run generate`.
- Reader: etags (`EncodeVersion` from `system_updated_at`) on both reads,
  and `GetParcelNeighborhoodsByParcelId`: one query over
  `core.parcel_neighborhoods` joined to non-voided parcels, the
  definitions and the neighborhoods, with
  `legal_valid_range @> $legal_as_of`, an optional definition filter,
  ordered by parcel then definition public ID. Etags `Encode` the row's
  lower bound and `system_updated_at`.
- Gateway: the mappers and the new handler. `TestPublicRPCs` covers the
  new RPC and fields by reflection.

**1.4 Tests** (`test: legal-only neighborhood reads and migration`):

- Reader, spec criterion 14.
- Migration, spec criterion 13, in a new
  `database/neighborhoods_migration_integration_test.go`:
  - **The new schema:** each refused insert of the criterion fails with
    its SQLSTATE, and North Fixture in a new definition succeeds.
  - **The old schema** (finding 4), stopped before pass A: seed two
    definitions, one non-legal; three neighborhoods, one used by both
    definitions; legal and non-legal assignments; and a non-legal
    definition history row, by updating the definition. Then:
    - without the script, pass A applies and pass B fails on the `ADD
      COLUMN`, leaving no part of itself behind;
    - on a fresh copy, after the spec's pre-migration script, both apply,
      and no non-legal definition or definition history row is left;
    - with a second definition whose name normalizes alike, the spec's
      clash query lists it, pass B fails with `23505`, and applies after
      a rename.

    The spec's script deletes from a history table, which
    `history_immutable` refuses, so it turns that trigger off for the one
    delete. The test checks it's back on afterwards.
- The cascade case of spec criterion 11 is in step 1.2:
  `TestRetireParcel` retires parcel 2, which has a row under each
  definition, and checks both are trimmed.

**1.5 e2e and docs** (`docs: legal-only neighborhoods`):

- `test/e2e/smoke_test.go`: the neighborhood case reads both definitions
  without `is_legal`, checks each neighborhood's definition, and reads
  parcel 3 under definition 2 through `GetParcelNeighborhoodsByParcelId`.
- `api/proto/public/README.md`: the services table row, and the
  neighborhoods walk-through, as the spec's Documentation section says.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` flags only the fields the spec's Release section names.
- `mise run test:integration`, including the migration tests.
- e2e in its own compose project (see [Environment](#environment)).

**PR description:** a `BEGIN_COMMIT_OVERRIDE` block with the `feat!`
commit and its `BREAKING CHANGE:` footer, since squash merges drop
footers; the spec's pre-migration script and clash query; and the
deployment note of the [overview](#pr-overview).

## PR 2: neighborhoods and definitions (`feat/neighborhood-definition-writes`)

**2.1 Scoped lookup tables** (`refactor: lookup tables with names unique within a scope`).
No behaviour change for existing tables. `lookupTable` gains `scope`
(finding 6). Unit tests cover the SQL each method builds with and without a
scope. The land use, improvement type and affordance type integration
tests pass unchanged.

**2.2 Protos, writer and gateway** (`feat: create, correct and delete neighborhoods and definitions`),
one commit:

- Public: `NeighborhoodFields`, `NeighborhoodDefinitionFields`, and the six
  requests, responses and RPCs, as the spec says.
- Mesh: a new `NeighborhoodsWriteService` with the six RPCs.
- `mise run generate`.
- Writer, a new `neighborhoods.go`:
  - `NeighborhoodServer`, registered in `newHandler`.
  - `neighborhoodDefinitions`, a `lookupTable` with noun "neighborhood
    definition", kind `KindNeighborhoodDefinition`, and one referrer group:
    its neighborhoods.
  - `neighborhoods`, a `lookupTable` with noun "neighborhood", kind
    `KindNeighborhood`, `scope: "neighborhood_definition_id"`, and two
    referrer groups: current and history assignment rows, each naming the
    parcel.
  - `CreateNeighborhood` resolves the definition by public ID first: an
    unknown one is `InvalidArgument`.
  - `readNeighborhood` and `readNeighborhoodDefinition`, which return the
    messages with their etags.
  - Unique violations on the two name indexes and the two `legacy_id`
    indexes map to `AlreadyExists`, and `RESTRICT` violations to
    `FailedPrecondition`, as for land uses.
- Gateway: the writer client (finding 10), the six handlers through
  `forwardWrite`, `neighborhoodWrites`, and the listed, traceparent and
  no-writer tests, as for parties.

**2.3 Integration tests** (`test: create, correct and delete neighborhoods and definitions`),
in `services/database-writer/neighborhoods_integration_test.go`. Spec
criteria 1 to 4, with history rows and `trace_id` checked.

**2.4 e2e and docs** (`docs: neighborhood and definition writes`):

- The smoke test creates, corrects and deletes a definition, and a
  neighborhood in it (half of criterion 16).
- `api/proto/public/README.md`: the six RPCs, and the "Writes" entry for
  neighborhoods and definitions.
- `docs/architecture.md`: the writer's neighborhood writes.

**Checks:** as PR 1, with `buf breaking` passing, and the grants of finding
11 for these RPCs in the PR description.

## PR 3: create, correct, change and delete assignments (`feat/create-correct-change-parcel-neighborhoods`)

**3.1 Scoped timelines** (`refactor: timelines scoped by a second column`).
No behaviour change. `timeline` gains `scope`, `scopeID` and `in`
(finding 5), with a unit test of the query `load` builds. The address,
parcel and party integration tests pass unchanged.

**3.2 Protos, writer and gateway** (`feat: create, correct, change and delete parcel neighborhoods`),
one commit:

- Public and mesh: `ParcelNeighborhood` exists from PR 1. `Keep`, declared
  now so PR 4 adds no enum. The four requests, responses and RPCs on
  `NeighborhoodsService` and `NeighborhoodsWriteService`.
- `mise run generate`.
- Writer, a new `parcel_neighborhoods.go`:
  - `parcelNeighborhoods = timeline{table: "core.parcel_neighborhoods",
    rowID: "parcel_neighborhood_id", owner: "parcel_id", scope:
    "neighborhood_definition_id", kind: KindParcelNeighborhood}`.
  - A shared prologue: `lockParcel`; the definition by public ID
    (`NotFound`); the neighborhood by public ID under `FOR KEY SHARE`
    (`InvalidArgument` when unknown, or when it belongs to another
    definition, naming that definition).
  - **Create:** the neighborhood fixes the definition. A timeline with rows
    is `AlreadyExists`. The parcel's life must cover `[effective_from, ∞)`
    (finding 8). Insert one row.
  - **Correct** and **Change:** as `CorrectAddress` and `ChangeAddress`,
    on the scoped timeline. A reopening change checks the parcel's life
    over the new row.
  - **Delete:** the etag's kind is checked and its row ignored. Every row
    of the timeline is deleted in one statement. No rows is `NotFound`.
  - `readParcelNeighborhood` at a time inside the written row, as the spec
    says.
- Gateway: the four handlers, and `neighborhoodWrites` grows to ten.

**3.3 Integration tests** (`test: create, correct, change and delete parcel neighborhoods`),
in `parcel_neighborhoods_integration_test.go`. Spec criteria 5, 6, 7 and
10, the etag cases of 12, and the first half of 11 (`RetireParcel` of
parcel 21 ends the criterion 5 row).

**3.4 e2e and docs** (`docs: create, correct, change and delete parcel neighborhoods`):

- The smoke test assigns parcel 3 to the first of a definition's two
  neighborhoods with `CreateParcelNeighborhood`, moves it to the second a
  year later with `ChangeParcelNeighborhood`, reads both versions back
  (the other half of criterion 16), and deletes the timeline. A
  neighborhood an assignment ever referred to can't be deleted, since
  history keeps the reference (spec, Delete), so the definition and its
  neighborhoods are found by name, created only when missing, and kept
  for the next run against the same stack.
- `api/proto/public/README.md`: the four RPCs, and the "Writes" entry for
  assignments.

**Checks:** as PR 2, and the grants of finding 11 in the PR description.

## PR 4: retire and boundaries (`feat/retire-parcel-neighborhoods-boundaries`)

**4.1 Protos, writer and gateway** (`feat: retire parcel neighborhoods and correct their boundaries`),
one commit:

- Public and mesh: `RetireParcelNeighborhoodRequest`/`Response`,
  `MoveParcelNeighborhoodBoundaryRequest`/`Response`,
  `RemoveParcelNeighborhoodBoundaryRequest`/`Response`, and the three
  RPCs. `mise run generate`.
- Writer:
  - **Retire:** `RetireAddress` steps 1–3 and 5 on the scoped timeline.
  - **Move:** as `MoveAddressBoundary`. When a row gains time, the
    parcel's life must cover the gain. Moving the first start earlier
    counts.
  - **Remove:** as `RemoveAddressBoundary`, with the life check on the time
    the kept row gains.
- Gateway: the three handlers, and `neighborhoodWrites` grows to
  thirteen.

**4.2 Integration tests** (`test: retire parcel neighborhoods and correct their boundaries`).
Spec criteria 8 and 9, and the rest of 12. Criterion 7's reopening case,
if 3.3 set it up by SQL, switches to `RetireParcelNeighborhood`.

**4.3 Docs** (`docs: retire parcel neighborhoods and correct their boundaries`):
`api/proto/public/README.md`, the three RPCs.

**Checks:** as PR 2.

## PR 5: archive (`docs/archive-neighborhood-writes`)

`docs: archive the neighborhood writes docs`, after PR 4 merges:
`docs/neighborhood-writes/` moves to `docs/archive/neighborhood-writes/`.
Relative links inside the three files are updated (`../archive/…` becomes
`../…`, and links to live docs gain a `../`). So are links to them from
elsewhere, such as `docs/neighborhood-polygon-assignment/intent.md` and
`docs/modeling-runs/intent.md`. A `grep -rn "neighborhood-writes/" docs
CLAUDE.md` before and after confirms no link is left dangling.

## Acceptance criteria map

| Spec criterion | Where |
|---|---|
| 1 Create a neighborhood | 2.3 |
| 2 Correct a neighborhood | 2.3 |
| 3 Delete a neighborhood | 2.3 |
| 4 Definitions | 2.3 |
| 5 Create an assignment | 3.3 |
| 6 Correct an assignment | 3.3 |
| 7 Change an assignment | 3.3 (reopening via `RetireParcelNeighborhood` in 4.2) |
| 8 Retire and reopen | 4.2 |
| 9 Boundaries | 4.2 |
| 10 Delete an assignment | 3.3 |
| 11 The parcel cascade | 1.4 (parcel 7), 3.3 (parcel 21) |
| 12 Etags | 3.3, 4.2 |
| 13 Migration tests | 1.4 |
| 14 Reader | 1.4 |
| 15 Gateway | 1.3, 2.2, 3.2, 4.1 |
| 16 e2e | 2.4, 3.4 |

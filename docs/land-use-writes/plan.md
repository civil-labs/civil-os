# Plan: land use and land use type write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `62a9558`, #165), from [`intent.md`](intent.md) (#162) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Three PRs, each branched from `main` after the one
  before it has merged, never from its branch. The agent never pushes to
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
- **Synthetic data only.** Tests use the fixture types Residential,
  Commercial and Vacant, the land uses Single family, Retail and Vacant lot,
  and rows they create.
- **Every write runs in one transaction** that sets `trace_id` on every row
  it inserts or updates.

## Environment

Docker is reachable from the session, so `mise run test:integration` and
the e2e tests run locally. Compose and `testutil.PostgresImage` both use
`postgis/postgis:18-3.6`, so `casefold` and `pg_unicode_fast` exist
everywhere the tests run.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. If the default stack holds the
ports, the agent asks the owner before stopping it, and checks that
nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/land-use-etags` | `feat: land use etags and name normalization functions` | public-api minor and Go module |
| 2 | `feat/land-use-writes` | `feat: add land use write APIs` | public-api minor and Go module |
| 3 | `docs/archive-land-use-writes` | `docs: archive the land use writes docs` | none |

PR 1 adds the two SQL functions, in their own migration, and the etags on
the reads. PR 2 swaps the unique indexes, in a second migration, and adds
the six writes. Splitting the migrations across PRs lets a deployment run
the spec's clash query on a release that has the functions but not the
indexes ([owner decision](#owner-decisions) 1). PR 3 archives the docs.

## Findings from planning

These were checked against the code and fill in what the spec leaves to
the implementation.

1. **The two migrations are two PRs, not two passes in one PR.** The
   `atlas-migrations` skill would first try a table-level `depends_on` to
   put the functions before the indexes in one migration. The spec instead
   needs the functions to exist before the indexes do, so that an operator
   can run the clash query between them. Two migrations in one release
   would be applied together. So the functions ship in PR 1 and the index
   swap in PR 2, and the owner cuts a release between them (decision 1).
2. **The etag package already has the form these rows need.**
   `internal/etag` has `EncodeVersion(kind, version)` and
   `DecodeVersion(kind, token)` for rows without legal time, used by
   countries. PR 1 adds `KindLandUse` (6) and `KindLandUseType` (7). A token
   of another kind is already `InvalidArgument`.
3. **The reads need only a column.** `services/database-reader/land_uses.go`
   selects from `land_uses` with a `LEFT JOIN` to `land_use_types`, and
   from `land_use_types`. Each query gains `system_updated_at`, encoded as
   the etag. No other read returns a `LandUse`.
4. **The gateway's `LandUseServer` has only a reader client.** PR 2 gives it
   the writer client and the enabled flag that the parcel and address
   servers have, and uses `forwardWrite`, so a gateway without a writer
   returns `Unavailable` and forwards `traceparent` like the other writes.
5. **The gateway's tests cover new RPCs automatically.** `TestPublicRPCs`
   walks every public method and requires a handler and mirrored mesh
   messages. `TestMeshServiceNames` accepts `LandUsesWriteService` by the
   naming rule. The table-driven write tests gain a land use table.
6. **The writer needs a new server.** `newHandler` in
   `services/database-writer/main.go` registers the parcel and address
   servers. PR 2 adds `LandUseServer` in `land_uses.go`, using `inTx` from
   `addresses.go`, `rowReferrers` and `maxReferrers` from `countries.go`,
   and the error mapping in `errors.go`.
7. **The mesh has no protovalidate.** The writer checks UUIDs, lengths,
   non-empty set fields and the mask itself, as the country writes do.
8. **Trimming and its length check share one definition.** The writer
   trims a name with `SELECT core.trim_space($1)` in the transaction, so
   the trim is exactly the one `normalize_name` uses, then checks the
   trimmed name is 1 to 200 characters (runes, not bytes). A name that
   trims to `""` is `InvalidArgument` before anything is written.
9. **`AlreadyExists` names the clashing row by a check, not by the error.**
   After a unique violation the transaction is aborted and can't look the
   holder up. So the writer first selects the row whose
   `core.normalize_name(name)` matches, excluding the row being corrected,
   and fails with its `id` and name. That query uses the new index. The
   unique violation on `idx_land_uses_name_unique` stays as the backstop for
   a concurrent insert, mapped to `AlreadyExists` without a name. Postgres
   reports a unique index's name as the violation's constraint name; PR 2's
   tests check it.
10. **Every write locks its row first.** Correct and delete take the row
    `FOR UPDATE` whether or not an etag is sent, as the country writes do,
    so the name check and the write see the same row.
11. **The reference checks.** For a land use:
    - parcel attribute rows, through `idx_parcel_attributes_land_use_id`;
    - parcel attribute history rows, probed per parcel through
      `idx_parcel_attributes_history_parcel_id`, as `addressReferrers` does,
      stopping at 11. When nothing refers to the land use, this reads every
      parcel, as the owner accepted (spec, decision 1).

    For a type: land uses with that `land_use_type_id`, which has no index.
    The table is small.
12. **A type must exist.** `land_use_type_id` is looked up by `public_id`;
    an unknown one is `InvalidArgument`, as `lookupID` does for parcels'
    `land_use_id`. The `RESTRICT` foreign key covers a type deleted
    concurrently: its violation maps to `FailedPrecondition`.
13. **The fixtures fit.** Their land use and type names are distinct after
    normalization, so `TestFixturesLoad` passes with the new indexes.
    `internal/testutil` has `LandUsePrefix` and `LandUseTypePrefix` for
    their IDs.
14. **Authorization needs no change.** `admin_services` is empty by
    default, so the new methods are open to any authenticated caller, as
    the spec decides.
15. **Grants.** The writer's role needs `INSERT`, `UPDATE` and `DELETE` on
    `land_uses` and `land_use_types`, and `SELECT` on `parcel_attributes`
    and `parcel_attributes_history`. PR 2's description lists them.

## PR 1: functions and etags (`feat/land-use-etags`)

**1.1 Name functions** (`feat: core.trim_space and core.normalize_name`):
- `schema.pg.hcl`: the two functions from the spec, next to
  `core.search_normalize`. No table changes.
- The agent presents the change and the expected SQL (two `CREATE
  FUNCTION` statements), the owner generates the migration, and the agent
  reviews it and runs `scripts/check-migrations-size.sh`.
- `database/migrations_integration_test.go` gains `TestNormalizeName`, with
  the function half of acceptance criterion 10: one result for
  `"  Retail\t"` and `"RETAIL"`, for `"STRAßE"` and `"strasse"`, and for
  `"Café"` composed and decomposed; different results for `"Café"` and
  `"Cafe"` and for `"Single family"` and `"Single  family"`;
  `core.trim_space` trims a no-break space; whitespace only gives `""`.

**1.2 Etags** (`feat: land use etags`), one commit:
- `internal/etag`: `KindLandUse` and `KindLandUseType`.
- Public and mesh protos: `LandUse.etag = 7`, `LandUseType.etag = 5`.
  `mise run generate`.
- Reader: both queries select `system_updated_at` and set the etag.
- Gateway: `mapLandUses` and the type mapping copy it.
- Tests: reader integration tests that every `LandUse` and `LandUseType`
  carries an etag decoding to its row's `system_updated_at` (criterion 11),
  and an etag unit test for the new kinds.

**1.3 Docs** (`docs: land use etags`): `api/proto/public/README.md` notes the
etags in the `LandUsesService` row.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` against `main` passes.
- `mise run test:integration`, including the migration tests.
- The owner's `db:validate` output, in the PR description.

## PR 2: the writes (`feat/land-use-writes`)

**2.1 Unique normalized names** (`feat: unique normalized land use names`):
- `schema.pg.hcl`: in `land_uses` and `land_use_types`, replace
  `idx_*_name` with `idx_land_uses_name_unique` and
  `idx_land_use_types_name_unique` on `core.normalize_name(name)`.
- The owner generates the migration. The agent checks it drops the old
  indexes and creates the new ones, and that the functions it calls are
  already in an earlier migration.
- `TestNormalizeName` gains the index half of criterion 10: inserting a land
  use named `"RETAIL"` by SQL fails on `idx_land_uses_name_unique`.

**2.2 The writes** (`feat: land use writes`), one commit:
- Public protos: the six RPCs, `LandUseFields`, `LandUseTypeFields` and the
  request and response messages from the spec, with protovalidate rules.
  Mesh: `LandUsesWriteService` with the same messages, no rules.
  `mise run generate`.
- Writer: `land_uses.go` with `LandUseServer` (findings 6 to 12),
  registered in `newHandler`. Error mapping by constraint name in
  `errors.go`.
- Gateway: the six handlers (finding 4), and the writer client wired in
  `main.go`.
- Tests: writer unit tests for mask and field validation; gateway handler
  tests for mapping, `Unavailable` without a writer, and `traceparent`
  (criterion 12).

**2.3 Writer integration tests** (`test: land use writes`), in
`services/database-writer/land_uses_integration_test.go`: criteria 1 to 9,
each checking the rows written and their `trace_id`. Criterion 6's
history-only case gives a new land use to a fixture parcel with
`CorrectParcel`, corrects it away again, and expects the delete to name
that parcel.

**2.4 e2e and docs** (`docs: land use writes`):
- `test/e2e/smoke_test.go`: criterion 13. Create a type and a land use
  under it, correct both, read them back, delete the land use, then the
  type.
- `api/proto/public/README.md`: the six writes in the services table, land
  uses in the "Reference data has only system-time writes" bullet, and how
  names are normalized and trimmed.
- `docs/architecture.md`: the writer also writes land uses.
- The release notes' clash query: in the PR description, for the release
  PR to carry (spec, Release).

**Checks:** as PR 1, plus:
- `npm pack ./sdk/js` exports `LandUseFields`, `LandUseTypeFields` and the
  write messages.
- The e2e tests in their own compose project.
- The grants of finding 15, in the PR description.

## PR 3: archive the docs (`docs/archive-land-use-writes`)

Branched from `main` after PR 2 merges and the final verification passes.
One commit, `docs: archive the land use writes docs`:
- `git mv docs/land-use-writes docs/archive/land-use-writes`, fixing
  relative links (each `../` gains a level, and links into `archive/` lose
  it).
- Every citation of `docs/land-use-writes/` elsewhere points to the archive,
  found with `git grep -n 'land-use-writes'`. That includes code comments
  and the improvement type and affordance type intents.
- `mise run generate` if a proto comment changed.

**Checks:** `mise run check`, `buf format`, generated-code freshness,
`go vet -tags integration,e2e,perf ./...`, every rewritten link resolves,
and the `git grep` finds nothing outside the archive.

## Final verification (before reporting the feature done)

Check against `main` after PR 2 merges, and list the evidence in PR 3's
description:
- Acceptance criteria 1 to 13, each mapped to the test that covers it.
- `openapi.yaml` has the six new paths.
- `npm pack ./sdk/js` exports the new messages.
- `buf breaking` against the last release passes without `!`.

## Owner decisions

1. **A release between PR 1 and PR 2.** The spec's clash query needs
   `core.normalize_name` in the database before the indexes are swapped.
   If PR 1 and PR 2 ship in one release, both migrations apply together and
   a clash only shows up as a failed migration. The plan asks the owner to
   cut a release after PR 1, so deployments can run the query on it before
   upgrading. The alternative is to accept failed-migration discovery and
   give operators the query with the inline expression instead.

## Risks

| Risk | Mitigation |
|---|---|
| A deployment has names that already normalize alike, and PR 2's migration fails. | The release after PR 1 has the functions; operators run the clash query and rename first. PR 2's description and the release notes carry it. |
| A deployment still runs Postgres 17 or older, and PR 1's migration fails. | The spec requires 18. PR 1's description says so, for the deployment repos to check before upgrading. |
| Loaders that insert names differing only in case now fail. | Intended. The release notes say so. |
| `casefold`'s Unicode tables change in a Postgres major upgrade. | The two indexes are tiny; the owner reindexes after a major upgrade (spec, Normalized names). |
| A successful `DeleteLandUse` scans every parcel's history. | Accepted by the owner. Deletes are rare. |
| A writer role without the new grants fails writes with `Internal`. | PR 2 lists them; the writer logs the SQLSTATE. |

## Out of scope for this plan (per spec)

Writes to improvement types and affordance types; merging land uses;
history, voiding and undeleting; unique codes; returning `legacy_id`,
pagination and single-item reads; batch writes; a restrictive default
policy; request IDs.

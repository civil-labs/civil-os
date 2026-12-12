# Plan: affordance type write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (#190), from [`intent.md`](intent.md) (#164, amended in #189) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Two PRs, the second branched from `main` after the
  first has merged, never from its branch. The agent never pushes to
  `main`. The owner merges each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`).
- **A proto change and its handlers are one commit** (`CLAUDE.md`): the
  commit that adds the protos regenerates the code and adds the reader,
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
  and `db:validate`. The agent then reviews the generated SQL. Nothing is
  added to the generated migration by hand (spec, Ordering).
- **Synthetic data only.** Tests use the fixture types Base zoning and
  Overlay, the fixture parcels and affordances, and rows they create.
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
| 1 | `feat/affordance-type-writes` | `feat: add affordance type write APIs` | public-api minor and Go module |
| 2 | `docs/archive-affordance-type-writes` | `docs: archive the affordance type writes docs` | none |

One implementation PR and one release (spec, Decisions): `core.normalize_name`
has been in every release since v0.10.0, so a deployment runs the clash
query on its current release before upgrading. PR 1 branches after this
plan merges.

## Owner decisions

None open. The spec merged on 2026-12-12 with its five decisions as
written, so decisions 1, 2 and 5 (the new columns, triggers with an
advisory lock, no index on the type) are taken as accepted, alongside 3
and 4 (no backfill, no identity guard), which the owner had already
decided.

## Findings from planning

These were checked against the code and fill in what the spec leaves to
the implementation.

1. **The reader has one server type.** Every reader RPC is a method on
   `APIServer` (`services/database-reader/main.go` registers each mesh
   service with the same `srv`). `GetAffordanceTypes` goes in a new
   `affordances.go` as an `APIServer` method, registered with
   `NewAffordancesReadServiceHandler(srv)` and added to the health
   checker's list. The spec's "`AffordanceServer` in the reader" names the
   file, not a new type; this is an implementation detail, not a spec
   change.
2. **The gateway wires each service by hand.** `services/gateway/main.go`
   builds a mesh read client per service, a server struct, and the
   handler, wrapped in `CORSMiddleware(auth(…))`, as for `LandUseServer`.
   The new `AffordanceServer` (in `services/gateway/affordances.go`) has a
   `dbReaderClient` and, when `DBWriterHost` is set, a `dbWriterClient`.
   Its mappers copy every field; `checkMapMapper` in `mappers_test.go`
   fails if one is missed.
3. **`publicServices` is a hand list.** `TestPublicRPCs` iterates
   `publicServices` in `handlers_test.go`, so the new
   `affordancesv1connect.AffordancesServiceName` is added there, or the
   four RPCs go untested. `TestMeshServiceNames` discovers services from
   the registry and accepts both mesh names by the naming rule. A
   `TestAffordanceWritesListed`, like the improvement one, separates the
   three writes from the `NO_SIDE_EFFECTS` read.
4. **The SDK index is generated.** `sdk/js/scripts/gen-index.mjs` writes
   `index.js` and `index.d.ts` from the generated `*_pb.js` files, so the
   new package is exported by `mise run generate`. Its message names don't
   clash with other packages' (`export *` would silently drop a clash).
5. **Etag kind 9.** `internal/etag` has kinds 1 to 8. `KindAffordanceType`
   is 9. `etag_test.go` uses `"kind 9": withKind(9)` as its unknown-kind
   probe, so that probe moves to 10, and `allKinds` gains the new kind.
6. **Error mapping order.** Each server's `write` helper applies
   `lookupConstraintError` to the handler's error before `inTx` falls back
   to `constraintError`, which maps *any* check violation to
   `InvalidArgument`. So the rule for `chk_affordance_type_requires_zoning`
   (23514, table `affordance_types`) must be in `lookupConstraintRules` to
   come out as `FailedPrecondition`. `RAISE … USING TABLE = …` sets the
   error's `TableName`, which the rule matches. An unmapped
   `chk_affordance_requires_zoning` falls through to `InvalidArgument`,
   which is right for a future affordance write.
7. **The shared writer code needs a boolean and a hook.**
   `lookup_tables.go`:
   - `lookupFields` gains `requiresZoning *bool`;
   - `masked` refuses a masked, unset `requires_zoning` with
     `InvalidArgument` ("requires_zoning can't be cleared"), and copies it
     when masked;
   - `columns`, `setNames` and the column lists in `create` and `correct`
     include `requires_zoning`;
   - `lookupTable` gains `beforeCorrect func(ctx, tx, id int64, cols
     map[string]any) error`, called in `correct` after the lock and etag
     check and before the `UPDATE`. Nil for every other table.

   Land uses and improvement types never set the field or the path, so
   their behaviour is unchanged.
8. **The `requires_zoning` check.** The affordance types'
   `beforeCorrect`, when `cols["requires_zoning"]` is true:
   1. reads the row's current `requires_zoning`; if already true, returns;
   2. takes `pg_catalog.pg_advisory_xact_lock(41, $1::int)`, the same lock
      the trigger takes (finding 9);
   3. lists parcels with a zoning-less affordance of the type through
      `rowReferrers`, one group: `SELECT p.public_id::text FROM
      core.parcels p WHERE p.parcel_id IN (SELECT DISTINCT parcel_id FROM
      core.parcel_affordances WHERE affordance_type_id = $1 AND zoning_id
      IS NULL) LIMIT $2`, giving `FailedPrecondition` naming up to 10.

   Taking the advisory lock twice in one transaction (writer, then
   trigger) is allowed; it is held until commit.
9. **The advisory lock class is 41**, the fixtures' affordance type
   prefix, chosen only to be recognizable. It is a constant in
   `affordance_types.go` and a literal in both HCL functions, each with a
   comment naming the other places. Nothing else in civil-os takes
   advisory locks.
10. **The delete's referrer queries.** For the type's internal ID:
    - **parcel affordance:** `SELECT p.public_id::text FROM core.parcels p
      WHERE p.parcel_id IN (SELECT DISTINCT parcel_id FROM
      core.parcel_affordances WHERE affordance_type_id = $1) LIMIT $2`,
      voided parcels included, a scan of `parcel_affordances` (spec,
      decision 5);
    - **old version of parcel affordance:** each parcel probed with
      `EXISTS (SELECT 1 FROM core.parcel_affordances_history h WHERE
      h.parcel_id = p.parcel_id AND h.affordance_type_id = $1)` through
      `idx_parcel_affordances_history_parcel_id`, stopping at the limit.
11. **The HCL uses no new syntax.** `plpgsql` trigger functions
    (`touch_system_updated_at`), `before { insert = true … }` triggers and
    expression indexes (`idx_land_uses_name_unique`) all exist in the
    file. The trigger on `parcel_affordances` fires on every update; its
    function returns early unless `TG_OP = 'INSERT'` or `zoning_id` or
    `affordance_type_id` is `DISTINCT FROM` its old value. The type trigger
    returns early unless `NEW.requires_zoning AND NOT
    OLD.requires_zoning`. Both bodies qualify every name
    (`pg_catalog.pg_advisory_xact_lock_shared`, `core.affordance_types`,
    `OPERATOR(pg_catalog.=)` where an operator compares), as the history
    functions do, though they aren't definers. `RAISE EXCEPTION … USING
    ERRCODE = 'check_violation', CONSTRAINT = …, TABLE = …, SCHEMA =
    'core'`.
12. **Expected migration**, in Atlas's order: `ALTER TABLE
    core.affordance_types ADD COLUMN legacy_id …, ADD COLUMN code …, ADD
    COLUMN description …, ADD COLUMN requires_zoning boolean NOT NULL
    DEFAULT false`; `CREATE UNIQUE INDEX idx_affordance_types_legacy_id`;
    `CREATE UNIQUE INDEX idx_affordance_types_name_unique`; `ALTER TABLE
    core.parcel_affordances DROP CONSTRAINT chk_require_origin`; two
    `CREATE FUNCTION`; two `CREATE TRIGGER`. No `UPDATE`. Atlas may order
    the column additions and indexes differently; any order is valid in
    one transaction.
13. **Two BEFORE UPDATE triggers on `parcel_affordances`.** Postgres fires
    them by name: `check_parcel_affordances_requires_zoning` before
    `record_parcel_affordances_history`, so a refused update writes no
    history row (and the transaction rolls back anyway).
    `TestHistoryTriggers` discovers history triggers by function name, so
    the new trigger doesn't confuse it, and `TestDefinerFunctions` sees no
    new definer.
14. **The fixtures.** `synthetic.sql` inserts Base zoning with
    `requires_zoning = true` and drops the "type 1" comment. Parcels 1 to
    20 have Base zoning affordances with zonings; Overlay has none.
    "Base zoning" and "Overlay" normalize apart, so `TestFixturesLoad`
    passes with the new index. The fixtures name the new column, so they
    change in the same commit as the schema. `internal/testutil` already
    has `AffordanceTypePrefix`.
15. **A history-only referrer can be set up by SQL.**
    `record_parcel_affordances_history` works (all 33 history triggers are
    exercised by `TestHistoryTriggers` since #183). Updating a fixture
    affordance to a new type, then back, leaves the new type only in a
    history row (criterion 6).
16. **The concurrency test** (criterion 11) uses two connections from the
    fixture database's pool: A inserts a zoning-less Overlay affordance and
    holds the transaction open; B, in a goroutine, sets Overlay's
    `requires_zoning` to true. The test checks that B is still waiting
    after A's insert (B blocked on the advisory lock, seen in `pg_locks`
    with `locktype = 'advisory'` and `NOT granted`), commits A, and
    expects B to fail with `chk_affordance_type_requires_zoning`.
17. **Authorization needs no change.** The default policy opens the new
    methods to any authenticated caller, as the spec decides.
18. **Grants.** The writer's role needs `INSERT`, `UPDATE` and `DELETE` on
    `core.affordance_types`, and `SELECT` on `core.parcels`,
    `core.parcel_affordances` and `core.parcel_affordances_history`. The
    reader's role needs `SELECT` on `core.affordance_types`. Loader roles
    that write zoning-less affordances need `SELECT` on
    `core.affordance_types`. PR 1's description lists them.

## PR 1: the writes (`feat/affordance-type-writes`)

**1.1 Schema** (`feat: affordance type keys and zoning marker`):
- `schema.pg.hcl`, per the spec's Schema change: the four columns and two
  indexes on `affordance_types`; drop `chk_require_origin`; the two
  functions (findings 9, 11) and triggers.
- `database/fixtures/synthetic.sql` (finding 14).
- The agent presents the change and the expected SQL (finding 12); the
  owner generates the migration; the agent reviews it and runs
  `scripts/check-migrations-size.sh`.
- Migration tests in `database/migrations_integration_test.go`, a new
  `TestAffordanceRequiresZoning` for criteria 9 to 11 (finding 16), and
  `TestNormalizeName` gains criterion 12. Criterion 13 is the existing
  `TestDefinerFunctions`, which must still pass.

**1.2 Shared writer code** (`refactor: a boolean field and correct hook for lookup tables`):
- `lookup_tables.go` (finding 7), with unit tests in
  `lookup_tables_test.go` for `masked` and `setNames` with
  `requires_zoning`.
- No behaviour change: the land use and improvement type integration tests
  pass unchanged (criterion 8).

**1.3 The service** (`feat: affordance type read and write APIs`), one
commit:
- `api/proto/public/civil/public/affordances/v1/affordances.proto` with the
  service and messages from the spec and protovalidate rules, and
  `api/proto/mesh/civil/mesh/affordances/v1/affordances.proto` with
  `AffordancesReadService` and `AffordancesWriteService`, no rules.
  `mise run generate`.
- `internal/etag`: `KindAffordanceType` (finding 5).
- Reader: `affordances.go` (finding 1).
- Writer: `affordance_types.go` with the `affordanceTypes` table (findings
  8 to 10), `readAffordanceType`, and an `AffordanceServer` with the three
  handlers, registered in `newHandler` and the health checker. The four
  rule rows in `lookupConstraintRules` (finding 6).
- Gateway: `affordances.go` and the wiring (finding 2), `publicServices`
  and `TestAffordanceWritesListed` (finding 3).
- Tests: etag unit tests; writer unit tests for the new rule rows;
  gateway tests for mapping, validation, `Unavailable` without a writer,
  and `traceparent` (criterion 15).

**1.4 Integration tests** (`test: affordance type reads and writes`):
- `services/database-writer/affordance_types_integration_test.go`:
  criteria 1 to 7, each checking the rows written and their `trace_id`.
  Criterion 4 inserts a zoning-less Overlay affordance by SQL; criterion 6
  follows finding 15.
- `services/database-reader/affordance_type_etag_integration_test.go`:
  criterion 14.

**1.5 e2e and docs** (`docs: affordance type writes`):
- `test/e2e/smoke_test.go`: criterion 16. List, create, correct, read
  back and delete a type, deleting any leftover from a failed run first.
- `api/proto/public/README.md`: a row for `civil.public.affordances.v1`
  `AffordancesService`, and affordance types in the reference data bullet,
  noting `requires_zoning` and pointing at the land use bullet for how
  names are normalized.
- `docs/architecture.md`: the reader serves `AffordancesReadService` and
  the writer `AffordancesWriteService`.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` against `main` and against the last `public-api-v*` tag.
- `mise run test:integration`, including the migration tests.
- The e2e tests in their own compose project.
- `npm pack --dry-run` of `sdk/js` exports `AffordanceType`,
  `AffordanceTypeFields` and the write messages.
- The owner's `db:validate` output, the clash query, the release-note
  lines from the spec's Release section, and the grants (finding 18), in
  the PR description.

## PR 2: archive the docs (`docs/archive-affordance-type-writes`)

Branched from `main` after PR 1 merges and the final verification passes.
One commit, `docs: archive the affordance type writes docs`:
- `git mv docs/affordance-type-writes docs/archive/affordance-type-writes`,
  fixing relative links.
- Every citation of `docs/affordance-type-writes/` elsewhere points to the
  archive, found with `git grep -n 'affordance-type-writes'`, including
  code comments in the writer, the HCL and the tests.
- `mise run generate` if a proto comment changed.

**Checks:** `mise run check`, `buf format`, generated-code freshness,
`go vet -tags integration,e2e,perf ./...`, every rewritten link resolves,
and the `git grep` finds nothing outside the archive.

## Final verification (before reporting the feature done)

Check against `main` after PR 1 merges, and list the evidence in PR 2's
description:
- Acceptance criteria 1 to 16, each mapped to the test that covers it.
- `openapi.yaml` has the four new paths.
- `npm pack ./sdk/js` exports the new messages.
- `buf breaking` against the last release passes without `!`.

## Risks

| Risk | Mitigation |
|---|---|
| A deployment has type names that already normalize alike, and the migration fails. | Operators run the clash query on their current release and rename first. PR 1's description and the release notes carry it. |
| A deployment's base zoning affordances lose the check until its type is marked. | Accepted: no live deployment has affordances (spec, No backfill). The release notes tell loaders to set `requires_zoning`. |
| A loader that inserts types at explicit IDs breaks the next create. | Out of civil-os's hands (spec, decision 4). Loaders that insert that way move the identity themselves. |
| A loader role without `SELECT` on `affordance_types` can't write zoning-less affordances. | The trigger runs as the caller. The release notes and PR 1 list the grant. |
| The two triggers miss a race under `REPEATABLE READ` or `SERIALIZABLE`. | Out of scope by the spec; the function comments say so. The writer uses `READ COMMITTED`, Postgres's default. |
| Changing the shared code changes land use or improvement type behaviour. | Step 1.2 is its own commit, and their integration, gateway and e2e tests pass unchanged. |
| A successful `DeleteAffordanceType` scans `parcel_affordances`. | Accepted (spec, decision 5). Deletes are rare. |

## Out of scope for this plan (per spec)

Reads and writes of parcel affordances; affordance types in parcel reads;
merging types or repointing affordances; history, voiding and undeleting
types; unique codes; moving the identity after explicit-ID inserts;
guarding `requires_zoning` under stronger isolation; a restrictive default
policy.

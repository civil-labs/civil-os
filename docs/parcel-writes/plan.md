# Plan: parcel write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `097d2aa`, #153). The spec was written without an intent. |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-07 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in five PRs (PR 1–PR 5 below). Each
  is branched from `main` **after the previous one has merged**, never from
  another PR's branch. The agent never pushes to `main`. The owner merges each
  PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`).
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit. If the departure changes the spec,
  the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks are run locally, and their
  output goes in the PR description before the PR is reported as done.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`, and the regenerated `api/gen/go`, `internal/gen/go`
  and SDK output are committed with the `.proto` change.
- **Synthetic data only.**
- **No Atlas, no migration.** Every check uses existing columns and indexes
  (checked again while planning, in `database/schema/schema.pg.hcl`; see
  finding 8).
- **Every query treats voided records as absent**: the parcel itself
  (`NOT p.is_voided`), and the addresses it refers to.
- **Every write runs in one transaction** that first locks the parcel's
  identity row with `SELECT … FOR UPDATE`, and sets `trace_id` on every row
  it inserts or updates.
- **Rows that lose legal time are written first.** Every write that moves a
  boundary shrinks or deletes before it grows or inserts, on both timelines
  and in the cascade, so no exclusion constraint sees an overlap
  mid-transaction.
- **A write updates each row at most once.** The history triggers record
  `[system_updated_at, now())`, which is empty for a second update in the
  same transaction.

## Environment

Docker is reachable from the session (server 29.4.1 on 2026-12-07), so
`mise run test:integration` and the e2e tests run locally.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. If the default stack is running
then, it holds the ports, and the agent asks the owner before stopping it.
Before running them, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/parcel-read-bounds-etags` | `feat: parcel bounds, etags and geometry reads` | public-api minor and Go module |
| 2 | `feat/create-correct-parcel` | `feat!: create and correct parcels, replacing UpdateParcel` | public-api **major** and Go module |
| 3 | `feat/change-retire-void-parcel` | `feat: change, retire and void parcels` | public-api minor and Go module |
| 4 | `feat/parcel-boundary-corrections` | `feat: move and remove parcel boundaries` | public-api minor and Go module |
| 5 | `docs/archive-parcel-writes` | `docs: archive the parcel writes docs` | none |

PR 1 is read-only: the two etag kinds, `ParcelDetails`' bounds and etag,
parcels without geometry becoming readable, and
`GetParcelGeometriesByParcelId`. Everything a write sends back exists, and is
tested, before any write does. PR 2 moves the address writer's timeline code
into a form both records use, adds geometry validation and the land area
computation, the three RPCs that never move a boundary (`CreateParcel`,
`CorrectParcel`, `CorrectParcelGeometry`), and removes `UpdateParcel`. It is
the one breaking PR, so the spec's `feat!` lands where the break does. PR 3
adds the legal-time writes, the cascade and void. PR 4 adds the boundary
corrections on both timelines, which reuse PR 3's cascade. PR 5 moves the
feature's docs to the archive once the code has merged, as #148 and #152
did for the country and administrative area writes.

PR 1, PR 3 and PR 4 are additive. A release cut after PR 2 is the breaking
release the spec describes; one cut between the others is harmless.

## Findings from planning

These were checked against the code. (1)–(8) fill in what the spec leaves
to the plan or confirm what it assumes. (9) narrows a rule, which the owner
decided, and (10) corrects the spec's wording (see
[Owner decisions](#owner-decisions)).

1. **The parcel reads that hide parcels without geometry.** The spec names
   four; the full list, with the decision for each:

   | Read | Where | Decision |
   |---|---|---|
   | `GetParcelsWithImprovementSummaryByParcelId` | `parcels.go`, `getParcelsWithImprovementSummary` | `LEFT JOIN`; `feature_id` scanned as `*int64` instead of `COALESCE(pg.feature_id, 0)` |
   | `GetParcelsWithImprovementSummaryByFeatureId` | the same function | Unchanged in effect: the filter on `pg.feature_id` keeps only parcels with a shape |
   | `GetParcelsByAddressId` | `addresses.go` | `LEFT JOIN` |
   | `SearchParcelsAddresses` | `parcel_search.go` | `LEFT JOIN` |
   | `GetParcelsByPartyId` | `parties.go`, through `visibleParcelJoinsSQL` | `LEFT JOIN` |
   | `GetImprovementsById` (parcel links and visibility) and `GetImprovementsByAddressId` | `improvements.go`, `addresses.go`, through `visibleParcelJoinsSQL` | `LEFT JOIN`. An improvement on a parcel without geometry becomes visible with its parcel, which follows from the parcel being visible |
   | `GetParcelExtentsWGS84ByParcelId` | `parcels.go`, through `visibleParcelJoinsSQL` | Keeps an inner join of its own: an extent needs a shape |
   | The 13 `…ByFeatureId` lookups and `GetParcelIdsByFeatureId` | `parcels.go` | Unchanged: they start from a geometry row |
   | Stats, estimated extent | `parcels.go` | Unchanged |
   | Comparables | `parcels.go` | Unchanged. They already `LEFT JOIN` with `COALESCE(…, 0)`, and their `feature_id` isn't `optional` |
   | Transfers | `transfers.go` | Unchanged. Parcel entries already `LEFT JOIN`; the by-feature filter needs a shape |

   `visibleParcelJoinsSQL` is shared by five of these, so it becomes a
   `LEFT JOIN` and the extents query adds its own inner join. The public
   comments on `GetParcelsByAddressId` and `GetParcelsByPartyId` ("parcels
   with no geometry then are left out") change with them. The archived read
   specs that state the old visibility rule
   (`address-party-read-api`, `improvement-read-api`) aren't edited; the
   proto comments and `api/proto/public/README.md` carry the new rule.
2. **`ParcelDetails` is built inside one large query** with the improvement
   summary, so `internal/parcelrow` can't be a `Columns`/`Joins`/`Scan` trio
   as simple as `addressrow`. It takes the `ParcelDetails` half:
   - `DetailsColumns` and `DetailsJoins`, SQL over `p`, `pa` and a
     `matched_parcels` CTE, with the legal time as `$1`, the valuation as
     `$2` and the neighborhood definition as `$3`, exactly as the reader's
     query uses them today;
   - `type Details` with `Dest() []any` and `Build() *parcelsv1.ParcelDetails`,
     so the reader appends the improvement summary's destinations after it;
   - `GeometryColumns` and `ScanGeometry` for `ParcelGeometry`.

   The writer reads a written row with `matched_parcels` holding one parcel,
   `$1` inside the row (finding 6), and `$2` and `$3` null.
3. **Geometry validation runs before the write's transaction.** A malformed
   GeoJSON or WKT string raises a PostGIS error (`XX000`) that would abort
   the transaction and isn't a constraint error. The writer validates both
   shapes in one query on the pool first, mapping a parse error to
   `InvalidArgument`, and the write then inserts the already-validated
   input. The checks: `ST_GeometryType` is `ST_Polygon` or
   `ST_MultiPolygon`; not `ST_IsEmpty`; `ST_IsValid` (else
   `ST_IsValidReason` in the message); two dimensions (`ST_NDims = 2`),
   since the columns are 2D and forcing 2D would be a repair; for
   `web_geometry`, `ST_SRID` 4326 (a GeoJSON `crs` member naming another one
   is rejected) and the bounding box inside ±180 / ±90; for
   `legal_geometry`, `local_srid` in `spatial_ref_sys`. The spec's "the same
   rules" for the legal shape is read as type, emptiness, validity and
   dimensions: the WGS 84 bounds don't apply to a local SRID.
4. **Feature IDs.** `feature_id` defaults to
   `geo.generate_secure_mvt_id()`. A new shape omits it; a reused one is
   inserted explicitly. `no_overlapping_feature_id` allows adjacent `[)`
   rows with one ID, so a split that shrinks first and inserts second, and a
   reopening after a gap, both pass.
5. **The address lock.** The reference check reads the address's rows
   without the address writer's lock, so a `RetireAddress` could pass its
   referrer check while a parcel write that refers to the address commits.
   The parcel writer takes `FOR KEY SHARE` on the address's identity row,
   which conflicts with the address writer's `FOR UPDATE`, as
   `applyFields` does for administrative areas. Lock order is always parcel
   then address; the address writer never locks a parcel, so there's no
   cycle.
6. **Unbounded rows.** As for addresses, a row's `legal_valid_from` may be
   unbounded below. `ParcelDetails.legal_valid_from` and
   `ParcelGeometry.legal_valid_from` are `optional` already in the spec; the
   etag encodes "unbounded"; the shared timeline code (2.1) handles nil
   bounds; and the cascade's classifier (3.1) treats a child row unbounded
   below as reaching before any U.
7. **Writer grants.** Compose runs the writer as `postgres`. Elsewhere its
   role needs, beyond what `UpdateParcel` and the address writes use:
   `INSERT` and `UPDATE` on `core.parcels`; `INSERT` and `DELETE` on
   `core.parcel_attributes`; `INSERT`, `UPDATE` and `DELETE` on
   `geo.parcel_geometry`, and `USAGE` on schema `geo`; `UPDATE` on
   `core.parcel_parties`, `core.parcel_affordances`,
   `core.parcel_neighborhood_definitions`, `core.parcel_improvements` and
   `core.parcel_valuations`; `SELECT` on
   `core.real_property_transfer_party_parcels`,
   `core.real_property_transfers` and `spatial_ref_sys`; and `EXECUTE` on
   `geo.generate_secure_mvt_id()` and `extensions.gen_random_bytes`, the
   feature ID default, where `PUBLIC`'s default grant was revoked. The history
   triggers are `SECURITY DEFINER`. PRs 2–4 list the grants each needs in
   their descriptions, and the owner applies them; nothing here touches the
   deployment repos.
8. **Indexes.** Every lookup the writes make is indexed: `parcel_id` on all
   seven child and timeline tables (`idx_parcel_*_parcel_id`,
   `idx_rpt_party_parcels_parcel_id`), `idx_parcels_public_id`,
   `idx_parcels_legacy_id` (unique, voided or not, for `AlreadyExists`),
   and `idx_address_attributes_address_id` for the reference check.
9. **The reference check would block edits to legacy rows.** The spec runs
   it "on every row whose values or range the write changes". Writer-made
   rows can't break it, since `RetireAddress` refuses while a parcel refers
   to the address. Rows loaded before this spec can: a parcel row whose
   address was retired earlier by SQL could then never have its frontage
   corrected, or its range shortened, until the address is fixed. The plan
   runs the check where the write could break the rule: on a row whose
   `address_id` the write sets, over its whole range; and on a row that
   gains legal time, over the time it gains. That is the same principle the
   spec already applies to geometry ("rows stored before this spec aren't
   checked until a write touches them"), and it never lets a write create a
   reference to a time the address doesn't exist.
10. **A misleading bullet in the spec.** Under "Geometry writes", the first
    difference listed is that `ChangeParcelGeometry` copies unmasked
    fields, but `ChangeAddress` does too. The difference is that a reopening
    change must name `web_geometry`, and how it picks a `feature_id`. This
    PR rewords the bullet; no rule changes.

## PR 1: bounds, etags and geometry reads (`feat/parcel-read-bounds-etags`)

**1.1 Etag kinds** (`feat: etag kinds for parcel attributes and geometry`):
`KindParcelAttributes = 4` and `KindParcelGeometry = 5` in
`internal/etag`, and round-trip and wrong-kind cases in its tests.

**1.2 Protos** (`feat: parcel bounds and etags, and GetParcelGeometriesByParcelId`),
one commit. *Amended in PR 1:* committed with 1.3, under 1.3's message,
since the reader and the gateway don't build without the new RPC's
handlers:

- Public and mesh `ParcelDetails` gain `string etag = 17`,
  `optional google.protobuf.Timestamp legal_valid_from = 18` and
  `legal_valid_to = 19`, documented as on `Address`.
- `ParcelGeometry`, `GetParcelGeometriesByParcelIdRequest`/`Response` and
  `rpc GetParcelGeometriesByParcelId` (`NO_SIDE_EFFECTS`) on
  `ParcelsService` and mesh `ParcelsReadService`. `parcel_ids` validated
  as on `GetParcelsWithImprovementSummaryByParcelIdRequest`.
- The comments on `GetParcelsByAddressId` and `GetParcelsByPartyId` drop
  "no geometry" (finding 1).
- `mise run generate`.

**1.3 `internal/parcelrow` and the reader** (`feat: parcel bounds and etags on reads`):

- The package of finding 2, moved out of `getParcelsWithImprovementSummary`
  without changing its SQL beyond the new columns: `lower(pa.legal_valid_range)`,
  `upper(pa.legal_valid_range)`, `pa.system_updated_at`. *Amended in PR 1:*
  the affordance subquery's five strictest-limit columns, and
  `affordance_ids`, which the reader scanned and never returned, are no
  longer selected.
- `Build` sets `etag` (`KindParcelAttributes`), the bounds, and
  `feature_id` only when there is one. Unit conversion stays in one place
  (`parcelrow`), with the constants the writer uses.
- The `LEFT JOIN`s of finding 1, and the extents query's own inner join.
- `GetParcelGeometriesByParcelId`: non-voided parcels in the list, the
  geometry row at `legal_as_of` (default now), `ST_AsGeoJSON(geom_web)`,
  `ST_AsText(geom_legal)`, `local_srid`, bounds and a `KindParcelGeometry`
  etag, through `parcelrow.GeometryColumns`.
- The gateway: `mapParcelDetails` moves out of
  `mapParcelWithImprovementSummary` so writes can reuse it, and maps the
  three fields; `mapParcelGeometry` and the read's handler.

**1.4 Fixtures and tests** (`test: parcel bounds, etags and parcels without geometry`).
Acceptance criterion 10:

- The fixture header and `testutil.NoGeometryParcel`'s comment: parcel 21
  is returned by parcel reads with no `feature_id`, and still has no
  extent, tile or feature-ID lookup.
- Reader integration tests: parcel 1 has `legal_valid_from` 2024, no
  `legal_valid_to` and an etag decoding to 2024 and its
  `system_updated_at`; at 2021 it has `[2020, 2024)` and another etag. An
  `UPDATE` in the test changes the current etag but not the 2021 one. A row
  set unbounded below reads with `legal_valid_from` unset.
- Parcel 21 is returned, with no `feature_id`, by the summary read by
  parcel ID, `GetParcelsByAddressId` (address 2), `GetParcelsByPartyId`
  (party 2) and `SearchParcelsAddresses`; the assertions in
  `parcel_search_integration_test.go` that it is hidden change. It is still
  absent from `GetParcelExtentsWGS84ByParcelId`
  (`extents_party_transfers_integration_test.go`, unchanged).
- `GetParcelGeometriesByParcelId`: parcel 9 at 2021 is feature 1109 with
  `[2020, 2024)`, and now is feature 1009 with `[2024, ∞)`, each with its
  etag; parcel 21 and voided parcel 20 are left out. Shapes are compared
  with `ST_Equals` against the fixture, not as strings.
- `TestPublicRPCs` covers the new read and fields by reflection.

**1.5 Docs** (`docs: parcel bounds, etags and parcels without geometry`):

- `api/proto/public/README.md`: the new read, `ParcelDetails`' bounds and
  etag, and that parcels may have no geometry.
- `CLAUDE.md`, Known mistakes: "Assuming a parcel has geometry. It may not,
  and reads return it with no `feature_id`."

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` passes without `!`.
- `mise run test:integration`.
- e2e in its own compose project (see [Environment](#environment)).

## PR 2: create and correct, replacing `UpdateParcel` (`feat/create-correct-parcel`)

**2.1 Shared timeline code** (`refactor: share the address writer's timeline code`).
No behaviour change; the address integration tests pass unchanged.

- `services/database-writer/timeline.go` (package `main`; only the writer
  uses it): `type timeline struct{ table, rowID, owner string; kind etag.Kind }`
  with `load`, `setRange` and `checkEtag`, and the pure functions `rowAt`,
  `classify` and `startsAt` over `[]row` (today's `attrRow`).
- `addresses.go` uses an `addressTimeline` value of it. The SQL it runs is
  the same.
- `uncovered(rows, from, to) *interval`: the first part of `[from, to)` no
  row covers. Used by the reference check (2.3) and, in PR 3 and PR 4, by
  the geometry-inside-life check. Unit tests over gaps, unbounded ends and
  exact touches.

**2.2 Protos** (`feat!: parcel create and correct messages, without UpdateParcel`),
one commit:

- `ParcelFields`, `ParcelGeometryFields`, `CreateParcelRequest`/`Response`,
  `CorrectParcelRequest`/`Response`,
  `CorrectParcelGeometryRequest`/`Response`, and the three RPCs on
  `ParcelsService` and mesh `ParcelsWriteService`, as in the spec.
- Validation as in the spec's Validation section; mask paths are checked in
  the writer, as for addresses.
- `UpdateParcel` and its messages removed from both.
- `mise run generate`.

*Amended in PR 2:* so that the commit builds, it also removes
`UpdateParcel`'s code and tests from the writer, the gateway and the e2e
test (whose two steps call `CorrectParcel` instead); adds 2.5's gateway
handlers and table-driven tests, which are thin and which `TestPublicRPCs`
needs for every public RPC; and stubs the writer's three RPCs as
`Unimplemented` until 2.3. `forwardWrite` in the gateway takes a logger and
whether writes are enabled, so parcel and address writes share it. Parcel
reads predate `NO_SIDE_EFFECTS`, so `TestParcelWritesListed` knows a read by
its `Get` or `Search` prefix.

**2.3 Writer: parcels** (`feat!: create and correct parcels in the database writer`),
one commit. `parcels.go` is rewritten:

- `ParcelServer.write`, through `inTx`, and `lockParcel` (`NotFound` when
  unknown or voided).
- `parcelAttrs` and `geometryAttrs` with `applyFields` and
  `applyGeometryFields` (a masked, unset field clears; `web_geometry`
  masked without a value is `InvalidArgument`; `legal_geometry` and
  `local_srid` named and set together). Feet convert to metres with the
  existing constants. `properties` must be a JSON object; the database's
  5,000-byte check maps to `InvalidArgument` through `constraintError`.
- `checkParcelMask` and `checkGeometryMask`: explicit lists of paths.
- `validateGeometry` (finding 3), before the transaction.
- `checkReferences(tx, attrs, from, to)`: the land use exists; the address
  exists, isn't voided, is locked `FOR KEY SHARE` (finding 5), and its rows
  cover `[from, to)` with no gap (`uncovered`), else `FailedPrecondition`
  naming the interval. Called as finding 9 says.
- `landArea(tx, parcelID, at)`: `ST_Area(geom_web::geography)` of the
  geometry row containing `at`, or null when there is none.
- `readParcel(tx, parcelID, at)` and `readGeometry(tx, rowID)` through
  `parcelrow`.
- **Create:** validate; insert `core.parcels` (`AlreadyExists` on
  `idx_parcels_legacy_id`); with geometry, insert the geometry row over
  `[effective_from, ∞)`; check references; compute the area when it isn't
  sent and geometry is; insert the attribute row. Returns both.
- **Correct:** as `CorrectAddress`, on the attribute timeline; recompute the
  area at `legal_as_of` when the mask names `land_area_sq_ft` without a
  value.
- **CorrectParcelGeometry:** as `CorrectAddress`, on the geometry timeline,
  with a `KindParcelGeometry` etag. It doesn't touch attributes.
- `UpdateParcel`, `newParcelUpdate` and `parcels_unit_test.go`'s cases for
  them go; the conversion and JSON-object cases move to the new functions.

*Amended in PR 2:* `legal_geometry` sent as EWKT (`SRID=…;POLYGON…`) is
`InvalidArgument`. PostGIS reads the prefix and then overrides it with the
SRID it's given, so without the check a shape in another SRID would be
stored as if in `local_srid`.

**2.4 Unit and integration tests** (`test: create and correct parcels`).
Acceptance criteria 1, 2, 8, the Correct parts of 7 and 9, and 11's
land-area and validation cases:

- Unit: `validateGeometry`'s Go side (message building), the mask lists,
  unit conversion, and `uncovered`.
- Create as criterion 1. The "address created after `effective_from`"
  case creates the address in the test; "retired before now" retires a new
  address after creating it.
- Correct as criterion 2, plus: a voided or unknown address is
  `InvalidArgument`; correcting frontage on a row whose address the test
  has ended early by SQL succeeds (finding 9), and correcting its
  `address_id` to that address fails.
- `CorrectParcelGeometry` on parcel 9 at 2021 changes only the earlier
  shape, keeps feature 1109, and writes one geometry history row.
- Criterion 8's invalid inputs, plus a 3D polygon and a GeoJSON `crs`
  naming another SRID.
- Etags: an attribute etag on `CorrectParcelGeometry` is `InvalidArgument`;
  correcting parcel 9's geometry leaves its attribute etag valid; the
  template's stale and wrong-row cases on each timeline.
- `integration_test.go`'s `UpdateParcel` tests are replaced by these.
  `trace_id` comes from `traceparent`.

*Amended in PR 2:* the tests are in `parcels_integration_test.go`, and
`integration_test.go`, which held only the `UpdateParcel` tests and their
helpers, is removed.

**2.5 Gateway** (`feat!: create and correct parcels through the gateway`):

- The three handlers, sharing a `ParcelFields` and a
  `ParcelGeometryFields` mapper, `mapParcelDetails` and
  `mapParcelGeometry`.
- `parcelWrites`, `TestParcelWritesListed`,
  `TestParcelWritesForwardTraceparent` and `TestParcelWritesWithoutWriter`,
  as for addresses, replace the two `UpdateParcel` tests.
- The comments in `config.go` and `main.go` that name `UpdateParcel`.

**2.6 e2e and docs** (`docs: create and correct parcels`):

- `test/e2e/smoke_test.go`: the `UpdateParcel` steps become a
  `CorrectParcel` with the etag from a read; a new step creates a parcel
  with geometry and no `legacy_id`, reads it back with
  `GetParcelGeometriesByParcelId`, and corrects its geometry. PR 3 and PR 4
  extend it to criterion 13.
- `README.md`: the curl example uses `CorrectParcel`.
- `api/proto/public/README.md`: the three RPCs, `UpdateParcel` gone, and the
  two timelines in "Writes".
- `docs/architecture.md`: the writer's parcel writes, replacing
  `UpdateParcel`.
- `docs/browser-trace-propagation/intent.md`: `UpdateParcel` becomes
  `CorrectParcel`.
- `spec.md`: the reference-check rule of finding 9, as the owner decided.
- The PR description lists the grants (finding 7) and carries a
  `BEGIN_COMMIT_OVERRIDE` block with the title and a
  `BREAKING CHANGE: UpdateParcel is removed; use CorrectParcel.` footer.

*Amended in PR 2:* `docs/request-ids/intent.md` also named `UpdateParcel`,
and now says "the parcel writes".

**Checks:** as PR 1, except that `buf breaking` reports only the removal
of `UpdateParcel` and its two messages. Also, `npm pack ./sdk/js` exports
the new messages.

## PR 3: change, retire and void (`feat/change-retire-void-parcel`)

**3.1 Cascade** (`feat: the parcel cascade`): `services/database-writer/parcel_cascade.go`.

- `classifyChild(from, to, u interval) action` (pure): untouched, trim end
  to U's start, trim start to U's end, empty, or split. Unit tests over
  every case, with unbounded child and U ends (criterion 11).
- `cascade(tx, parcelID, u, traceID)`: for each child table (the geometry
  timeline, `parcel_parties`, `parcel_affordances`,
  `parcel_neighborhood_definitions` where `is_legal`,
  `parcel_improvements`, `parcel_valuations`), load the rows overlapping U
  by `parcel_id`, classify them, and collect the empties and splits. Then
  load transfers that name the parcel with `transfer_timestamp <@ U`. Any
  of these is `FailedPrecondition` naming up to 10 (`LIMIT 11`, "and more"),
  and nothing is written. Otherwise trim each row with one `UPDATE`.

**3.2 Protos** (`feat: change, retire and void parcel messages`): the
request and response messages of `ChangeParcel`, `ChangeParcelGeometry`,
`RetireParcel` and `VoidParcel`, and the four RPCs on both services.
`mise run generate`.

*Amended in PR 3:* as in PR 2, so that the commit builds, it also adds
3.5's gateway handlers and `parcelWrites` rows, and stubs the writer's four
RPCs as `Unimplemented` until 3.3.

**3.3 Writer** (`feat: change, retire and void parcels in the database writer`):

- **ChangeParcel:** as `ChangeAddress`. A reopening change must name
  `address_id` and `land_use_id`. Reference check per finding 9. Land area
  per the spec.
- **ChangeParcelGeometry:** as `ChangeAddress` on the geometry timeline. A
  reopening change must name `web_geometry`; its `feature_id` is the latest
  before T, else the earliest after T, else new; the new row must lie inside
  the attribute rows (`uncovered`), else `FailedPrecondition` naming the
  interval.
- **RetireParcel:** `RetireAddress` steps 1–3 and 5, with `cascade` over
  `[T, ∞)` in place of the referrer check, before the attribute row is
  ended.
- **VoidParcel:** transfers naming the parcel, at any time:
  `FailedPrecondition`, naming up to 10. Else set `is_voided` and
  `voided_at`. The etag's row is ignored.

**3.4 Integration tests** (`test: change, retire and void parcels`).
Acceptance criteria 3, 4, 6, and the Change parts of 7 and 9:

- Criterion 3 on parcel 1, the retire step on a parcel created in the test.
- Criterion 4 on parcel 2, checking each child table's rows and history,
  and that non-legal neighborhood rows are untouched. Retiring parcel 5 at
  2024 names transfer 6. A child row inserted by the test to start after T
  is `FailedPrecondition`, and nothing changes. A later reopening
  `ChangeParcel` leaves the cascaded rows ended.
- Criterion 6.
- `ChangeParcelGeometry` on parcel 9 at 2025 and on parcel 21 at 2021, as
  criterion 7; without `web_geometry` in the mask, `InvalidArgument`; on a
  test parcel retired at 2025, a reopening geometry change at 2026 is
  `FailedPrecondition` naming `[2026, ∞)`.
- Repeated Change, Retire and Void fail as the template's Retries section
  says.

**3.5 Gateway** (`feat: change, retire and void parcels through the gateway`):
the four handlers, and rows in `parcelWrites`.

**3.6 e2e and docs** (`docs: change, retire and void parcels`):

- `smoke_test.go`: change the parcel's attributes and geometry, then retire
  it and void another created parcel at the end.
- `api/proto/public/README.md`: the four RPCs and the cascade.
- `docs/architecture.md`: change, retire and void for parcels.

**Checks:** as PR 1.

## PR 4: boundary corrections (`feat/parcel-boundary-corrections`)

**4.1 Protos** (`feat: parcel boundary correction messages`): the four
move and remove requests and responses, the parcels `Keep` enum, and the
four RPCs on both services. `mise run generate`.

**4.2 Writer** (`feat: move and remove parcel boundaries in the database writer`):

- **MoveParcelBoundary:** as `MoveAddressBoundary`, with the uncovered
  interval U going to `cascade` instead of `referrers`. A row that gains
  time gets the reference check over the time it gains (finding 9).
- **RemoveParcelBoundary:** as `RemoveAddressBoundary`; it never shortens
  the parcel, so no cascade. A row that gains time gets the reference check.
- **MoveParcelGeometryBoundary** and **RemoveParcelGeometryBoundary:** as
  the address RPCs, on the geometry timeline, with no cascade. A row that
  gains time must stay inside the attribute rows (`uncovered`). Removing the
  geometry's first start is `FailedPrecondition`.

*Amended in PR 4:* following the rule `CLAUDE.md` gained in #158, steps
4.1, 4.2 and 4.4 are one commit (`feat: move and remove parcel
boundaries`), so the proto change lands with real handlers rather than
stubs. Before it, `refactor: share boundary moves and removals between
timelines` moves the address writer's move and remove logic into
`timeline.go` (`checkMoveTo`, `moveEffects`, `moveBoundary`, `planRemoval`,
`remove`), which both parcel timelines then use.

**4.3 Integration tests** (`test: move and remove parcel boundaries`).
Acceptance criterion 5 and the move parts of 7:

- On a test parcel with children from its first start: moving that start
  later trims each child's start; a move that would empty a child is
  `FailedPrecondition`, and nothing changes. Moving an end earlier trims
  ends; widening a gap trims or refuses as U says.
- Parcel 9's geometry: moving 2024 to 2023 moves both rows; removing it
  with `KEEP_LATER` merges them under feature 1009. A geometry move past
  the attribute rows' end is `FailedPrecondition`.
- The address cases of `addresses_boundary_integration_test.go`, repeated
  for both parcel timelines where they apply.

**4.4 Gateway** (`feat: move and remove parcel boundaries through the gateway`):
the four handlers, rows in `parcelWrites`, and the parcels `Keep` in
`TestKeepValuesMatch`.

**4.5 e2e and docs** (`docs: parcel boundary corrections`):

- `smoke_test.go`: before the retire, move and remove a boundary on each
  timeline, reading back after each step. The test now covers criterion
  13.
- `api/proto/public/README.md` and `docs/architecture.md`: boundary
  corrections for parcels.

**Checks:** as PR 1.

## Final verification (before reporting the feature done)

Check against `main` after PR 4 merges, and list the evidence in PR 4's
description:
- Acceptance criteria 1–13, each mapped to the test that covers it.
- `openapi.yaml` has the twelve new paths and no `UpdateParcel`, and
  `npm pack ./sdk/js` exports the new messages and the parcels `Keep`.
- `buf breaking` against the last release passes without `!`.

*Amended in PR 4:* until a release includes PR 2, `buf breaking` against the
last release (`public-api-v0.7.0`) also reports PR 2's removal of
`UpdateParcel`, which PR 2's `feat!` already declared. The check is that it
reports nothing else.

## PR 5: archive the docs (`docs/archive-parcel-writes`)

Branched from `main` after PR 4 merges and the final verification above
passes. One commit, `docs: archive the parcel writes docs`:

- `git mv docs/parcel-writes docs/archive/parcel-writes`.
- Relative links inside the moved spec and plan are fixed: each `../`
  gains a level (so `../parcel-lineage/intent.md`, which stays where it is,
  becomes `../../parcel-lineage/intent.md`), and links into `archive/` lose
  it.
- Every link and citation of `docs/parcel-writes/` elsewhere points to the
  archive path, found with
  `git grep -n 'docs/parcel-writes\|\.\./parcel-writes'`. That includes
  the public README, `docs/architecture.md`, `CLAUDE.md`,
  `docs/parcel-lineage/intent.md`, and comments PRs 1–4 add in protos,
  `internal/etag`, `internal/parcelrow`, the reader, the writer and the
  gateway.
- `mise run generate`, so the regenerated code carries the proto comment
  changes. There's no API change.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` passes.
- `go vet -tags integration,e2e,perf ./...` passes, since comments moved in
  tagged files too.
- Every rewritten link target exists, and the `git grep` above finds
  nothing outside the archive.

This PR changes proto comments and generated code, so CI runs its full
jobs, not just the docs-only path.

## Owner decisions

1. **The reference check** (finding 9). **Decided** by the owner on
   2026-12-07: a row is checked when the write sets its `address_id`, and
   over legal time it gains, rather than on every row whose values or range
   change. PR 2 records the rule in the spec.
2. **The spec's geometry bullet** (finding 10). Reworded in this PR.

## Risks

| Risk | Mitigation |
|---|---|
| Moving `ParcelDetails` into `parcelrow` changes what a read returns. | 1.3 moves the SQL without changing it, and the existing reader tests run unchanged before the new assertions are added. |
| A read that should keep hiding parcels without geometry is switched. | Finding 1 lists every query; 1.4 asserts parcel 21 on both sides of the line. |
| The cascade trims some children and then fails on another, leaving a partial write. | It classifies every child row and checks transfers before writing anything, all in one transaction. |
| The refactor of 2.1 changes address behaviour. | It is its own commit, and the address integration tests run unchanged against it. |
| A deployment's writer role lacks the new grants, and writes fail with `Internal`. | PRs 2–4 list them; the writer logs the SQLSTATE. |
| Breaking-change note lost in the squash merge. | PR 2's description carries a `BEGIN_COMMIT_OVERRIDE` block. |
| e2e writes accumulate parcels in a reused database. | The e2e creates without `legacy_id`, retires or voids what it creates, and runs in a throwaway compose project. |

## Out of scope for this plan (per spec)

Splits, combinations and lineage; writes for child rows; topology checks;
recomputing land area on geometry writes; `UnvoidParcel`; reading every
version of a parcel; batch writes; request IDs; authorization changes.

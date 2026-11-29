# Plan: address write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `305f165`, #97). The spec was written without an intent. |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-11-29 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in three PRs (PR 1–PR 3 below). Each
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
  (checked again while planning, in `database/schema/schema.pg.hcl`).
- **Every query treats voided records as absent**: the address itself
  (`NOT a.is_voided`), and the parcels, improvements and parties counted as
  references.
- **Every write runs in one transaction** that first locks the address's
  identity row with `SELECT … FOR UPDATE`, and sets `trace_id` on every row
  it inserts or updates.

## Environment

Docker is reachable from the session (server 29.4.1 on 2026-11-29), so
`mise run test:integration` and the e2e tests run locally.

The default compose stack's database may hold a local load that takes a long
time to rebuild. The e2e tests therefore run in their own compose project:
`docker compose stop`, then `docker compose -p civil-os-e2e up --build --wait`,
the tests, `docker compose -p civil-os-e2e down -v`, and `docker compose start`.
Before running them, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/address-etags` | `feat: address etags and reference IDs on reads` | public-api minor and Go module |
| 2 | `feat/create-correct-address` | `feat: create and correct addresses` | public-api minor and Go module |
| 3 | `feat/change-retire-void-address` | `feat: change, retire and void addresses` | public-api minor and Go module |

PR 1 is read-only: the etag encoding, `Address.etag`, and the two `id`s.
Everything a write needs to send back exists, and is tested, before any
write does. PR 2 adds the write plumbing (mesh service, writer server,
gateway client) with the two RPCs that never move a legal boundary, plus the
formatter. PR 3 adds the three RPCs that do. Each PR is additive, so a
release cut between them is harmless.

## Findings from planning

These were checked against the code. None changes a decision in the spec,
but (3) and (4) correct details the spec gets wrong, and need the owner's
agreement (see [Owner decisions](#owner-decisions)).

1. **The etag's versioning holds.** `core.record_address_attributes_history`
   is a `BEFORE UPDATE OR DELETE` trigger that sets
   `NEW.system_updated_at = now()` on every update. An insert takes the
   column's `now()` default. So any edit to a row changes the value the
   etag encodes, as the spec assumes. `now()` is the transaction's start
   time: rows written in one write share it, which is harmless.
2. **The reader has the columns it needs.** `lower(aa.legal_valid_range)`
   and `aa.system_updated_at` come from the row it already selects, and
   `countries.public_id` and `administrative_areas.public_id` exist. No new
   join.
3. **A legal range can start unbounded.** No constraint stops a
   `legal_valid_range` with a null lower bound, and the ELT builds ranges as
   `tstzrange(<date>, NULL)`, which is unbounded below when the date is
   null. The spec assumes every row has a `legal_valid_from`. The plan:
   - the etag encodes "unbounded" as its own value, not a sentinel time;
   - the writer finds the token's row with
     `lower(legal_valid_range) IS NOT DISTINCT FROM $n`;
   - `AddressVersion.legal_valid_from` is unset when the row is unbounded
     below, documented on the field the way `legal_valid_to` is;
   - `Change` and `Retire` treat an unbounded `lo` as never equal to T.

   Rows the writer creates always have a lower bound.
4. **The fixtures don't fit the formatter rule as the spec says.** Every
   fixture address has administrative area `ZZ-FX`, so a formatted address
   built from fixture 1's parts reads `1 Fixture Way, Testville ZZ-FX ZZ000`,
   not the stored `1 Fixture Way, Testville ZZ000`. The stored values are
   never rebuilt unless a write asks for it, so nothing breaks. The tests
   assert the built form, and PR 2 corrects the spec's sentence.
5. **The writer's database role needs more privileges in deployments.**
   Compose runs the writer as `postgres`. Elsewhere the writer's role needs
   `INSERT` and `UPDATE` on `core.addresses` and `core.address_attributes`,
   and `SELECT` on `core.countries`, `core.administrative_areas`, and the
   parcel, improvement and party identity and attribute tables. The history
   triggers are `SECURITY DEFINER`, so no history privileges are needed.
   Roles are made outside this repo, so PR 2 and PR 3 list the grants in
   their descriptions and the owner applies them. Nothing here touches the
   deployment repos.
6. **Gateway tests cover new RPCs automatically.** `TestPublicRPCs`
   (`services/gateway/handlers_test.go`) walks every method of
   `AddressesService`, which is already in `publicServices`, and the fake
   mesh serves the writer host too. It requires each mesh message to mirror
   its public message field for field, which the spec already says.
   `TestMeshServiceNames` accepts `AddressesWriteService` as it is.
7. **Nothing else embeds `Address`.** `mapAddress` in
   `services/gateway/addresses.go` is its only mapper, so the new fields
   need mapping in one place.
8. **Reusable pieces:** `traceIDFromTraceparent`, `lookupID` and the
   check-violation mapping in `services/database-writer/parcels.go`;
   `startWriter` in the writer's integration tests; `tu.FixtureDatabase`
   and the fixture IDs in `internal/testutil` (address 5 is
   `tu.HistoricalAddress`, address 21 is `tu.UnattachedAddress`); the
   gateway's writer wiring for `ParcelsService` in `services/gateway/main.go`.

## PR 1: etags and reference IDs on reads (`feat/address-etags`)

**1.1 Etag package** (`feat: etag encoding for bitemporal rows`):
`internal/etag`.

- `Encode(legalFrom *time.Time, version time.Time) string` and
  `Decode(string) (legalFrom *time.Time, version time.Time, err error)`.
  `legalFrom == nil` means unbounded below.
- The format is `v1.` plus base64url (no padding) of a flag byte and the
  two times as big-endian int64 Unix microseconds. Opaque to clients, and
  versioned so it can change.
- `Decode` rejects any other prefix, length or flag. The writer maps that
  to `InvalidArgument`.
- Unit tests: round trips, including unbounded, a time before 1970 and
  microsecond precision; and each rejected form.

**1.2 Protos and reader** (`feat: address etags and reference IDs on reads`),
one commit:

- Mesh and public `Address` gain `string etag = 12`. `Country` and
  `AdministrativeArea` gain `string id = 3`. The public comments say what
  each is for: the etag of the row read, to send back on a write; and the
  `public_id` to send as `country_id` or `administrative_area_id`.
- `GetAddressesById` in `services/database-reader/addresses.go` also
  selects `c.public_id::text`, `ar.public_id::text`,
  `lower(aa.legal_valid_range)` and `aa.system_updated_at`, and sets the
  three new fields.
- `mapAddress` in `services/gateway/addresses.go` copies them.
- `mise run generate`, and the regenerated code in the same commit.

**1.3 Tests** (`test: address etags on reads`):

- Reader integration test: address 5 at 2022 and at now has two different
  etags. Each decodes to its row's start (2020-01-01 and 2023-01-01) and
  `system_updated_at`. `country.id` and `administrative_area.id` are the
  fixture IDs (`80000000…1`, `81000000…1`).
- An `UPDATE` of address 5's current row in the test changes its etag but
  not its 2022 etag.
- The gateway handler tests pass unchanged (`TestPublicRPCs` covers the
  new fields by reflection).

**1.4 Docs** (`docs: address etags`): `api/proto/public/README.md`
mentions `Address.etag` and the two `id`s in the addresses row.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` passes without `!`.
- `mise run test:integration` passes with no existing test changed.
- e2e in its own compose project (see [Environment](#environment)) passes.

## PR 2: create and correct (`feat/create-correct-address`)

**2.1 Protos** (`feat: address write messages and the AddressesWriteService`),
one commit:

- Public `civil.public.addresses.v1`: `AddressFields`,
  `CreateAddressRequest`, `CorrectAddressRequest`, `AddressVersion`, and
  `rpc CreateAddress` and `rpc CorrectAddress`, as in the spec. Messages for
  PR 3's RPCs are added in PR 3.
- Validation: UUIDs on `address_id`, `country_id` and
  `administrative_area_id`; legal times bounded as in the reads;
  `coordinates` in range; strings at most 1,000 characters;
  `effective_from` required; `update_mask` required. The mask's paths are
  checked in the writer, not by protovalidate, so the mesh gives the same
  answer.
- `AddressVersion.legal_valid_from` documented as unset when the row is
  unbounded below (finding 3).
- Mesh `civil.mesh.addresses.v1`: the same messages, field for field, and
  `service AddressesWriteService` with the two RPCs.
- `mise run generate`.

**2.2 Formatter** (`feat: build USPS-style formatted addresses`):
`services/database-writer/address_format.go`, a pure function:

```go
type addressParts struct {
	line1, line2, line3, locality, areaCode, postalCode *string
}
func formatAddress(p addressParts) (string, bool) // false: nothing to build from
```

- Rule as in the spec: `{line 1} {line 2} {line 3}, {locality} {area code} {postal code}`;
  empty or unset parts dropped with their separator; the comma only with
  something on both sides; internal whitespace collapsed; case kept;
  `sublocality`, country and coordinates left out.
- `needsRebuild(mask, fieldsSet)`: true on create without a value; on
  correct or change, true when the mask names `formatted_address` without a
  value, or names any of `address_line_1`, `address_line_2`,
  `address_line_3`, `locality`, `administrative_area_id` or `postal_code`
  without also naming `formatted_address`.
- Unit tests (`address_format_test.go`): a table over every combination of
  present and empty parts (64 cases, generated), whitespace, case, the
  fixture form `1 Fixture Way, Testville ZZ-FX ZZ000`, and `needsRebuild`
  for each rule, including a custom value surviving a `coordinates`-only
  edit.

**2.3 Writer: shared address code** (`feat: address write plumbing in the database writer`):
`services/database-writer/addresses.go`:

- `AddressServer` with `db` and `logger`, registered in `newHandler`
  (`main.go`) next to `ParcelServer`, and added to the health checker.
- `lockAddress(tx, publicID) (int64, error)`: `SELECT address_id FROM
  core.addresses WHERE public_id = $1 AND NOT is_voided FOR UPDATE`;
  `NotFound` when absent.
- `checkEtag(tx, addressID, token, target *row)`: decode (bad token:
  `InvalidArgument`), find the row by `lower(...) IS NOT DISTINCT FROM`,
  compare `system_updated_at` (missing or different: `Aborted`), then
  compare with the row the write acts on (different, or no target row:
  `FailedPrecondition`, naming both rows' starts).
- `resolveRefs(tx, fields)`: `country_id` and `administrative_area_id` to
  internal IDs with `lookupID`; unknown is `InvalidArgument`. Also returns
  the area's code for the formatter.
- `applyMask(base attrs, fields, mask) (attrs, error)`: validates each path
  against `AddressFields` (`fieldmaskpb.New` / `IsValid`); unknown or empty
  is `InvalidArgument`. A masked, unset field clears; a masked `""` stores
  `""`.
- `readVersion(tx, addressID, rowID) (*AddressVersion, error)`: reads the
  written row back with the reader's joins (country, area), and builds the
  bounds and the etag with `internal/etag`.
- Error mapping as in `UpdateParcel`: `*connect.Error` passes through,
  `23514` is `InvalidArgument`, anything else is logged and `Internal`.

**2.4 Writer: Create and Correct** (`feat: create and correct addresses in the database writer`):

- **Create:** insert `core.addresses` (with `legacy_id`; a unique violation,
  `23505` on `idx_addresses_legacy_id`, is `AlreadyExists`), then one
  `address_attributes` row over `[effective_from, ∞)`, building
  `formatted_address` when unset. Nothing to build from is
  `InvalidArgument`. Returns `readVersion`.
- **Correct:** lock; find the row with `legal_valid_range @> legal_as_of`
  (default `now()`); none is `FailedPrecondition`; check the etag against
  it; `applyMask` over its values; rebuild `formatted_address` when
  `needsRebuild`, using the stored area code when the area isn't masked;
  `UPDATE` it in place, never touching `legal_valid_range`. Returns
  `readVersion`.

**2.5 Writer integration tests** (`test: create and correct addresses`),
in `services/database-writer/addresses_integration_test.go`, with a
`startAddressWriter` beside `startWriter`. Acceptance criteria 1, 2 and the
Create and Correct parts of 6:

- Create returns an ID, `legal_valid_from` = `effective_from`, unset
  `legal_valid_to` and an etag. One identity row and one attribute row
  exist. A repeated `legacy_id`, including a voided address's, is
  `AlreadyExists`. An unknown `country_id` is `InvalidArgument`. With no
  formatted address and no parts, `InvalidArgument`.
- Correct of address 5 at 2022 changes only the masked fields of
  `[2020, 2023)`, keeps its bounds, and writes one history row with the old
  values. A masked, unset `address_line_1` is null afterwards. A path not in
  `AddressFields` is `InvalidArgument`. An empty mask is `InvalidArgument`.
  Correct before 2020 is `FailedPrecondition`.
- Formatted address: correcting `address_line_1` rebuilds it; correcting
  `coordinates` keeps a custom value; correcting `address_line_1` and
  `formatted_address` together keeps the one sent.
- Etag: one read from `[2023, ∞)` succeeds once, then is `Aborted` on a
  second Correct. A `[2023, ∞)` etag on a Correct at 2022 is
  `FailedPrecondition`. A `[2020, 2023)` etag still succeeds after the
  `[2023, ∞)` row is corrected. A malformed etag is `InvalidArgument`.
  Each failure leaves the rows and history unchanged.
- `trace_id` comes from `traceparent`.
- A test sets an address's row to an unbounded lower range, and checks that
  its etag round-trips and `legal_valid_from` is unset (finding 3).

**2.6 Gateway** (`feat: create and correct addresses through the gateway`):

- `AddressServer` gains `dbWriterClient
  meshaddressesv1connect.AddressesWriteServiceClient` (nil when writes are
  off). `services/gateway/main.go` sets it in the existing
  `config.DBWriterHost != ""` block.
- The two handlers: `Unavailable` without a writer; forward `traceparent`;
  map the request (an `AddressFields` mapper shared by every write) and the
  response (`mapAddress` plus the bounds); pass the mesh error code through.
- `TestAddressWritesWithoutWriter` and `TestAddressWritesForwardTraceparent`
  in `handlers_test.go`, table-driven over the address write RPCs so PR 3
  only adds rows.

**2.7 e2e and docs** (`docs: create and correct addresses`):

- `test/e2e/smoke_test.go`: create an address with no `legacy_id` (so
  repeated runs don't collide), read it back with its etag, correct it with
  that etag, and read it again.
- `api/proto/public/README.md`: the two RPCs in the services table, and a
  short "Writes" section on the verbs, the field mask and the etag.
- `docs/address-writes/spec.md`: correct the fixture sentence (finding 4)
  and document an unbounded `legal_valid_from` (finding 3), as the owner
  agreed.
- The PR description lists the writer grants (finding 5).

**Checks:** as PR 1, plus `npm pack ./sdk/js` exports `AddressFields` and
`AddressVersion`.

## PR 3: change, retire and void (`feat/change-retire-void-address`)

**3.1 Protos** (`feat: change, retire and void address messages`): the
three request messages, `VoidAddressResponse`, and the three RPCs on both
services. `mise run generate`.

**3.2 Writer** (`feat: change, retire and void addresses in the database writer`),
in `addresses.go`. Each locks first, and checks the etag against the row it
acts on:

- **Change** at T:
  1. Find R with `legal_valid_range @> T`.
  2. If R exists and `lower = T`: `FailedPrecondition`, naming
     `CorrectAddress`.
  3. If R exists: `UPDATE` R to `[lo, T)` first, then `INSERT` `[T, hi)`
     with R's values overwritten by `applyMask`, so the exclusion constraint
     never sees an overlap.
  4. If no row contains T (retired, a gap, or before the first row):
     reject any etag (`Aborted` if the token's row changed, else
     `FailedPrecondition`), then insert `[T, next lo)` (or open when there's
     no later row) with unmasked fields null. The next row is
     `ORDER BY lower(legal_valid_range) LIMIT 1` among rows starting after T.
  5. Rebuild `formatted_address` per `needsRebuild`; in step 4, whenever
     it isn't sent.

  Returns the new row.
- **Retire** at T: R containing T (none: `FailedPrecondition`); `lo = T`:
  `FailedPrecondition`; any row starting at or after `hi`:
  `FailedPrecondition`, naming the first; references (below) at or after T:
  `FailedPrecondition`, naming up to 10; else `UPDATE` R to `[lo, T)`.
  Returns R.
- **Void:** ignores the etag's row; references at any legal time:
  `FailedPrecondition`, naming up to 10; else `UPDATE core.addresses SET
  is_voided = true, voided_at = now(), trace_id = $n`.
- **References** in one query: a `UNION ALL` over `parcel_attributes` join
  `parcels`, `improvement_attributes` join `improvements`, and
  `party_attributes` join `parties`, each `NOT is_voided` and on the
  address's `address_id`. For Retire, also
  `upper_inf(legal_valid_range) OR upper(legal_valid_range) > T`. Returns the
  type and `public_id`, `LIMIT 11` so the message can say "and more". Uses
  the existing `idx_*_attributes_address_id` indexes.

**3.3 Writer integration tests** (`test: change, retire and void addresses`).
Acceptance criteria 3–6:

- Change on address 5 at 2021: rows `[2020, 2021)`, `[2021, 2023)` and
  `[2023, ∞)`; the new row copies unmasked fields from `[2020, 2023)`; one
  history row for the shrunk row. Change at exactly 2023:
  `FailedPrecondition` naming `CorrectAddress`. Change in the future (2030)
  ends nothing after it.
- On a new address (created in the test, so no fixture references it):
  retire at 2025, then a read at 2026 leaves it out; a change at 2026 reopens
  it with `[2026, ∞)` and null unmasked fields and a built formatted
  address. Change before its first row extends it back.
- Retire before a later row: `FailedPrecondition` naming it. Retire of
  address 1 (on parcel 1) after 2020: `FailedPrecondition` naming the parcel.
  Retire of a new, unreferenced address succeeds. Retire twice:
  `FailedPrecondition`.
- Void hides the address from `GetAddressesById` (through the reader, in the
  same database) and every write is `NotFound` after. Void of address 1:
  `FailedPrecondition`. Void of an address referred to only by a voided
  record succeeds (a test voids a new party at a new address first).
  Void twice: `NotFound`.
- Etag: a `[2023, ∞)` etag is `Aborted` after that row is split or ended;
  `FailedPrecondition` on a Change at 2021; rejected on a reopening Change.
  Void ignores the token's row.
- A repeated Change, Retire and Void each fail as the spec's Retries
  section says.

**3.4 Gateway** (`feat: change, retire and void addresses through the gateway`):
the three handlers as in 2.6, and rows in the two table-driven tests.

**3.5 e2e and docs** (`docs: change, retire and void addresses`):

- `test/e2e/smoke_test.go`: on the address from 2.7, change, retire and
  void it, reading back after each step.
- `api/proto/public/README.md`: the three RPCs, and the "Writes" section
  completed.
- `docs/architecture.md`: the writer serves `ParcelsWriteService` and
  `AddressesWriteService`; "Corrections, not new facts" becomes a short
  account of correct, change, retire and void.
- `CLAUDE.md`, Rules: "Writes follow the pattern in
  `docs/address-writes/spec.md`: no `Update` verbs, a field mask, and
  version responses."

**Checks:** as PR 2.

## Final verification (before reporting the feature done)

Check against `main` after PR 3 merges, and list the evidence in PR 3's
description:
- Acceptance criteria 1–9, each mapped to the test that covers it.
- `openapi.yaml` has the five new paths, and `npm pack ./sdk/js` exports the
  new messages.
- `buf breaking` against the last release passes without `!`.

## Owner decisions

Needed before PR 2's docs commit (2.7); the plan assumes the default.

1. **Unbounded `legal_valid_from`** (finding 3). Default: unset in
   `AddressVersion`, encoded as "unbounded" in the etag, and the spec says
   so.
2. **The fixture sentence** (finding 4). Default: the spec's example becomes
   `1 Fixture Way, Testville ZZ-FX ZZ000`.

## Risks

| Risk | Mitigation |
|---|---|
| A Change inserts the new row before shrinking R, and the exclusion constraint fails. | 3.2 orders the `UPDATE` first. A test splits a row and checks there are no errors and three rows. |
| Two writes in the same transaction time leave one version, so a stale etag passes. | Writes to one address are serialized by the identity-row lock, and each is its own transaction with a later `now()`. Accepted in the spec. |
| A deployment's writer role lacks the new grants, and writes fail with `Internal`. | PR 2 and PR 3 list the grants. The writer logs the permission error with the SQLSTATE. |
| A trigger or default change later stops `system_updated_at` moving on update, and etags never go stale. | 1.3 and 2.5 assert that an update changes the etag, so the suite catches it. |
| e2e writes accumulate addresses in a reused database. | The e2e creates without `legacy_id` and voids what it creates, and runs in a throwaway compose project. |

## Out of scope for this plan (per spec)

Authorization; RPCs that list countries and administrative areas;
`UnvoidAddress`; correcting legal bounds; `GetAddressVersions`; address
standardization; batch writes; request IDs
([`../request-ids/intent.md`](../request-ids/intent.md)); renaming
`UpdateParcel` to `CorrectParcel`.

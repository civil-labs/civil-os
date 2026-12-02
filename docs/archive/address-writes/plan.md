# Plan: address write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `305f165`, #97). The spec was written without an intent. |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-11-30 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in four PRs (PR 1–PR 4 below). Each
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
- **Rows that lose legal time are written first.** Every write that moves a
  boundary shrinks or deletes before it grows or inserts, so the exclusion
  constraint never sees an overlap mid-transaction.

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
| 1 | `feat/address-read-bounds-etags` | `feat: address bounds, etags and reference IDs on reads` | public-api minor and Go module |
| 2 | `feat/create-correct-address` | `feat: create and correct addresses` | public-api minor and Go module |
| 3 | `feat/change-retire-void-address` | `feat: change, retire and void addresses` | public-api minor and Go module |
| 4 | `feat/address-boundary-corrections` | `feat: move and remove address boundaries` | public-api minor and Go module |

PR 1 is read-only: the etag encoding, and `Address.etag`,
`legal_valid_from`, `legal_valid_to` and the two `id`s. Everything a write
needs to send back exists, and is tested, before any write does. PR 2 adds
the write plumbing (mesh service, writer server, gateway client) with the
two RPCs that never move a legal boundary, plus the formatter. PR 3 adds the
legal-time writes and void. PR 4 adds the boundary corrections, which build
on PR 3's boundary and reference helpers. Each PR is additive, so a release
cut between them is harmless.

## Findings from planning

These were checked against the code. None changes a decision in the spec,
but (3), (4) and (5) correct details the spec gets wrong or leaves open.
The owner decided (3); (4) and (5) need the owner's agreement (see
[Owner decisions](#owner-decisions)).

1. **The etag's versioning holds.** `core.record_address_attributes_history`
   is a `BEFORE UPDATE OR DELETE` trigger that sets
   `NEW.system_updated_at = now()` on every update, and copies the old row
   to history on update and delete. An insert takes the column's `now()`
   default. So any edit to a row changes the value the etag encodes, and a
   row `RemoveAddressBoundary` deletes lands in history, as the spec
   assumes. `now()` is the transaction's start time: rows written in one
   write share it, which is harmless.
2. **The reader has the columns it needs.** `lower(aa.legal_valid_range)`,
   `upper(aa.legal_valid_range)` and `aa.system_updated_at` come from the
   row it already selects, and `countries.public_id` and
   `administrative_areas.public_id` exist. No new join.
3. **A legal range can start unbounded.** No constraint stops a
   `legal_valid_range` with a null lower bound, and the ELT builds ranges as
   `tstzrange(<date>, NULL)`, which is unbounded below when the date is
   null. The spec assumes every row has a `legal_valid_from`. Decided by
   the owner on 2026-11-30:
   - `Address.legal_valid_from` is declared `optional` and is unset when
     the row is unbounded below, documented on the field the way
     `legal_valid_to` is;
   - the etag encodes "unbounded" as its own value, not a sentinel time;
   - the writer finds the token's row with
     `lower(legal_valid_range) IS NOT DISTINCT FROM $n`;
   - `Change` and `Retire` treat an unbounded `lo` as never equal to T, and
     an unbounded start can't be named as a `boundary`.

   Rows the writer creates always have a lower bound. The API can't give an
   unbounded row a start: that needs SQL, or a later spec change letting
   `MoveAddressBoundary` name the unbounded start. Stopping the ELT from
   producing these rows is outside this plan.
4. **The fixtures don't fit the formatter rule as the spec says.** Every
   fixture address has administrative area `ZZ-FX`, so a formatted address
   built from fixture 5's parts reads `5 Fixture Way, Testville ZZ-FX ZZ000`,
   not the stored `5 Fixture Way, Testville ZZ000`. Stored values are never
   rebuilt unless a write asks for it, so nothing breaks. The tests assert
   the built form, and PR 2 corrects the spec's sentence.
5. **Fixture address 5 can't be retired.** Parcel 5 and its improvement
   refer to address 5 from 2020 with no end, so acceptance criteria 3
   ("after retiring the address at 2025") and 7 ("after a retire at 2025")
   would fail at `RetireAddress` step 4. The tests that retire use an
   address created in the test with the same rows (`Create` at 2020, then
   `Change` at 2023). Every other step of criteria 3 and 7 runs on fixture
   address 5 as written, including the reference check of criterion 7,
   which relies on parcel 5.
6. **The writer's database role needs more privileges in deployments.**
   Compose runs the writer as `postgres`. Elsewhere the writer's role needs
   `INSERT` and `UPDATE` on `core.addresses`, `INSERT`, `UPDATE` and
   `DELETE` on `core.address_attributes`, and `SELECT` on `core.countries`,
   `core.administrative_areas`, and the parcel, improvement and party
   identity and attribute tables. The history triggers are
   `SECURITY DEFINER`, so no history privileges are needed. Roles are made
   outside this repo, so PRs 2–4 list the grants in their descriptions and
   the owner applies them. Nothing here touches the deployment repos.
7. **Gateway tests cover new RPCs automatically.** `TestPublicRPCs`
   (`services/gateway/handlers_test.go`) walks every method of
   `AddressesService`, which is already in `publicServices`, and the fake
   mesh serves the writer host too. It requires each mesh message to mirror
   its public message field for field, which the spec already says.
   `TestMeshServiceNames` accepts `AddressesWriteService` as it is.
8. **Nothing else embeds `Address`.** `mapAddress` in
   `services/gateway/addresses.go` is its only mapper, so the new fields
   need mapping in one place, and every write response reuses it.
9. **Reusable pieces:** `traceIDFromTraceparent`, `lookupID` and the
   check-violation mapping in `services/database-writer/parcels.go`;
   `startWriter` in the writer's integration tests; `tu.FixtureDatabase`
   and the fixture IDs in `internal/testutil` (address 5 is
   `tu.HistoricalAddress`); the gateway's writer wiring for
   `ParcelsService` in `services/gateway/main.go`.

## PR 1: bounds, etags and reference IDs on reads (`feat/address-read-bounds-etags`)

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

**1.2 Protos and reader** (`feat: address bounds, etags and reference IDs on reads`),
one commit:

- Mesh and public `Address` gain `string etag = 12`,
  `optional google.protobuf.Timestamp legal_valid_from = 13` and
  `optional google.protobuf.Timestamp legal_valid_to = 14`. `Country` and
  `AdministrativeArea` gain `string id = 3`. The public comments say what
  each is for: the row's bounds (unset when open, or for
  `legal_valid_from`, unbounded, per finding 3) and etag, to send back on a
  write; and the `public_id` to send as `country_id` or
  `administrative_area_id`.
- A helper in the reader builds an `Address` from one scanned row, so the
  writer can mirror it.
- `GetAddressesById` in `services/database-reader/addresses.go` also
  selects `c.public_id::text`, `ar.public_id::text`,
  `lower(aa.legal_valid_range)`, `upper(aa.legal_valid_range)` and
  `aa.system_updated_at`, and sets the new fields.
- `mapAddress` in `services/gateway/addresses.go` copies them.
- `mise run generate`, and the regenerated code in the same commit.

**1.3 Tests** (`test: address bounds and etags on reads`). Acceptance
criterion 8:

- Reader integration test: address 5 now has `legal_valid_from` 2023, no
  `legal_valid_to`, and an etag that decodes to 2023 and its
  `system_updated_at`. At 2021 it has `[2020, 2023)` and a different etag.
  `country.id` and `administrative_area.id` are the fixture IDs
  (`80000000…1`, `81000000…1`).
- An `UPDATE` of address 5's current row in the test changes its etag but
  not its 2021 etag.
- A row set to an unbounded lower range in the test reads with
  `legal_valid_from` unset and an etag that round-trips (finding 3).
- The gateway handler tests pass unchanged (`TestPublicRPCs` covers the
  new fields by reflection).

**1.4 Docs** (`docs: address bounds and etags`): `api/proto/public/README.md`
mentions the bounds, `Address.etag` and the two `id`s in the addresses row.
`docs/archive/address-writes/spec.md` records decision 1: `legal_valid_from` is
`optional`, and unset when the row is unbounded below.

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
  `CreateAddressRequest`/`Response`, `CorrectAddressRequest`/`Response`,
  and `rpc CreateAddress` and `rpc CorrectAddress`, as in the spec. Each
  response holds one `Address`. Later PRs add their own messages.
- Validation: UUIDs on `address_id`, `country_id` and
  `administrative_area_id`; legal times bounded as in the reads;
  `coordinates` in range; strings at most 1,000 characters;
  `effective_from` required; `update_mask` required. The mask's paths are
  checked in the writer, not by protovalidate, so the mesh gives the same
  answer.
- Mesh `civil.mesh.addresses.v1`: the same messages, field for field, and
  `service AddressesWriteService` with the two RPCs.
- `buf lint` passes the `STANDARD` response-name rules.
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
- Unit tests (`address_format_test.go`). Acceptance criterion 9: a table
  over every combination of present and empty parts (64 cases, generated),
  whitespace, case, the fixture form `5 Fixture Way, Testville ZZ-FX ZZ000`,
  and `needsRebuild` for each rule, including a custom value surviving a
  `coordinates`-only edit.

**2.3 Writer: shared address code**, one commit with 2.4
(`feat: create and correct addresses in the database writer`), since
neither is testable without the other. *Amended in PR 2.*
`services/database-writer/addresses.go`:

- `AddressServer` with `db` and `logger`, registered in `newHandler`
  (`main.go`) next to `ParcelServer`, and added to the health checker.
- `lockAddress(tx, publicID) (int64, error)`: `SELECT address_id FROM
  core.addresses WHERE public_id = $1 AND NOT is_voided FOR UPDATE`;
  `NotFound` when absent.
- `loadRows(tx, addressID) ([]attrRow, error)`: every attribute row of the
  address ordered by `lower(legal_valid_range) NULLS FIRST`, with its ID,
  bounds and `system_updated_at`. Addresses have few rows, so each write
  works on this slice: finding the row at T, the neighbouring boundaries,
  and the etag's row.
- `checkEtag(rows, token, acceptable ...attrRow)`: decode (bad token:
  `InvalidArgument`), find the token's row by start (missing, or
  `system_updated_at` different: `Aborted`), then require it to be one of
  `acceptable` (otherwise, or when nothing is acceptable:
  `FailedPrecondition`, naming both rows' starts). Taking a list covers
  `MoveAddressBoundary`, where either neighbour may be named.
- `checkMask(paths)`: required, non-empty, and every path one of the ten
  `AddressFields` names; anything else is `InvalidArgument`. *Amended in
  PR 2:* an explicit list, not `fieldmaskpb.IsValid`, which would accept
  sub-paths such as `coordinates.latitude` that aren't writable alone.
- `applyFields(tx, base, fields, paths)`: sets each path from the fields;
  a masked, unset field clears, and a masked `""` stores `""`. It resolves
  `country_id` and `administrative_area_id` to internal IDs (unknown is
  `InvalidArgument`), and keeps the area's code for the formatter. A create
  applies every path.
- `setFormatted`: the sent value when the mask names `formatted_address`,
  or the built one when `needsRebuild` (always on a create without one).
- `readAddress(tx, rowID) (*Address, error)`: reads a written row back, so
  every response holds the same `Address` a read would. *Amended in PR 2:*
  the reader's `addressColumns` and `scanAddress` move to a shared
  `internal/addressrow` package (`Columns`, `Joins`, `Scan`), used by both,
  with `extensions.`-qualified PostGIS calls
  ([`../../reader-qualified-extension-calls/intent.md`](../../reader-qualified-extension-calls/intent.md)).
- Error mapping as in `UpdateParcel`: `*connect.Error` passes through,
  `23514` is `InvalidArgument`, anything else is logged and `Internal`.

**2.4 Writer: Create and Correct** (in 2.3's commit):

- **Create:** insert `core.addresses` (with `legacy_id`; a unique violation,
  `23505` on `idx_addresses_legacy_id`, is `AlreadyExists`), then one
  `address_attributes` row over `[effective_from, ∞)`, building
  `formatted_address` when unset. Nothing to build from is
  `InvalidArgument`.
- **Correct:** lock; the row at `legal_as_of` (default `now()`), none is
  `FailedPrecondition`; check the etag against it; `applyMask` over its
  values; rebuild `formatted_address` when `needsRebuild`, using the stored
  area code when the area isn't masked; `UPDATE` it in place, never touching
  `legal_valid_range`.

**2.5 Writer integration tests** (`test: create and correct addresses`),
in `services/database-writer/addresses_integration_test.go`, with a
`startAddressWriter` beside `startWriter`. Acceptance criteria 1, 2 and the
Create and Correct parts of 6:

- Create returns the address with its ID, `legal_valid_from` =
  `effective_from`, no `legal_valid_to` and an etag. One identity row and
  one attribute row exist. A repeated `legacy_id`, including a voided
  address's, is `AlreadyExists`. An unknown `country_id` is
  `InvalidArgument`. With no formatted address and no parts,
  `InvalidArgument`.
- Correct of address 5 at 2021 changes only the masked fields of
  `[2020, 2023)`, keeps its bounds, and writes one history row with the old
  values. A masked, unset `address_line_1` is null afterwards. A path not in
  `AddressFields` is `InvalidArgument`. An empty mask is `InvalidArgument`.
  Correct before 2020 is `FailedPrecondition`.
- Formatted address: correcting `address_line_1` rebuilds it; correcting
  `coordinates` keeps a custom value; correcting `address_line_1` and
  `formatted_address` together keeps the one sent.
- Etag: one read from `[2023, ∞)` succeeds once, then is `Aborted` on a
  second Correct. A `[2023, ∞)` etag on a Correct at 2021 is
  `FailedPrecondition`. A `[2020, 2023)` etag still succeeds after the
  `[2023, ∞)` row is corrected. A malformed etag is `InvalidArgument`.
  No etag succeeds. Each failure leaves the rows and history unchanged.
- `trace_id` comes from `traceparent`.

**2.6 Gateway** (`feat: create and correct addresses through the gateway`):

- `AddressServer` gains `dbWriterClient
  meshaddressesv1connect.AddressesWriteServiceClient` (nil when writes are
  off). `services/gateway/main.go` sets it in the existing
  `config.DBWriterHost != ""` block.
- The two handlers: `Unavailable` without a writer; forward `traceparent`;
  map the request (an `AddressFields` mapper shared by every write) and the
  response (`mapAddress`); pass the mesh error code through.
- `TestAddressWritesWithoutWriter` and `TestAddressWritesForwardTraceparent`
  in `handlers_test.go`, table-driven over the address write RPCs, so later
  PRs only add rows. Acceptance criterion 10.

**2.7 e2e and docs** (`docs: create and correct addresses`):

- `test/e2e/smoke_test.go`: create an address with no `legacy_id` (so
  repeated runs don't collide), read it back with its bounds and etag,
  correct it with that etag, and read it again. Later PRs extend this one
  test to criterion 11's full sequence.
- `api/proto/public/README.md`: the two RPCs in the services table, and a
  short "Writes" section on the verbs, the field mask, the bounds and the
  etag.
- `docs/archive/address-writes/spec.md`: correct the fixture sentence (finding 4),
  and note that the retiring tests use a new address (finding 5), as the
  owner agreed.
- The PR description lists the writer grants (finding 6).

**Checks:** as PR 1, plus `npm pack ./sdk/js` exports `AddressFields` and
the new request and response messages.

## PR 3: change, retire and void (`feat/change-retire-void-address`)

**3.1 Protos** (`feat: change, retire and void address messages`): the
three request and response messages, and the three RPCs on both services.
`mise run generate`.

**3.2 Writer** (`feat: change, retire and void addresses in the database writer`),
in `addresses.go`. Each locks first, and checks the etag against the row it
acts on:

- **Change** at T:
  1. R = the row containing T.
  2. If R exists and `lower = T`: `FailedPrecondition`, naming
     `CorrectAddress`.
  3. If R exists: `UPDATE` R to `[lo, T)`, then `INSERT` `[T, hi)` with R's
     values overwritten by `applyMask`.
  4. If no row contains T (retired, a gap, or before the first row):
     reject any etag (`Aborted` if the token's row changed, else
     `FailedPrecondition`), then insert `[T, next start)`, or open when no
     row starts after T, with unmasked fields null.
  5. Rebuild `formatted_address` per `needsRebuild`; in step 4, whenever
     it isn't sent.

  Returns the new row.
- **Retire** at T: R containing T (none: `FailedPrecondition`); `lo = T`:
  `FailedPrecondition`; any row starting at or after `hi`:
  `FailedPrecondition`, naming the first; referrers over `[T, ∞)`:
  `FailedPrecondition`; else `UPDATE` R to `[lo, T)`. Returns R.
- **Void:** ignores the etag's row; referrers at any legal time:
  `FailedPrecondition`; else `UPDATE core.addresses SET is_voided = true,
  voided_at = now(), trace_id = $n`.
- **`referrers(tx, addressID, interval)`**, shared with PR 4: one
  `UNION` (*amended in PR 3:* not `UNION ALL`, since a record with several
  attribute rows at the address would otherwise be named more than once) over `parcel_attributes` join `parcels`,
  `improvement_attributes` join `improvements`, and `party_attributes` join
  `parties`, each `NOT is_voided`, on the address's `address_id`, and with
  `legal_valid_range && interval` (unbounded for Void). Returns the type
  and `public_id`, `LIMIT 11`, so the error names up to 10 and says
  "and more". Uses the existing `idx_*_attributes_address_id` indexes.

**3.3 Writer integration tests** (`test: change, retire and void addresses`).
Acceptance criteria 3–6:

- Change on address 5 at 2021: rows `[2020, 2021)`, `[2021, 2023)` and
  `[2023, ∞)`; the new row copies unmasked fields from `[2020, 2023)`; one
  history row for the shrunk row. Change at exactly 2023:
  `FailedPrecondition` naming `CorrectAddress`. Change in the future (2030)
  ends nothing after it.
- On a new address shaped like address 5 (finding 5): retire at 2025, then
  a read at 2026 leaves it out; a change at 2026 reopens it with
  `[2026, ∞)`, null unmasked fields and a built formatted address. A change
  before its first row extends it back.
- Retire before a later row: `FailedPrecondition` naming it. Retire of
  address 5 at 2025: `FailedPrecondition` naming parcel 5. Retire twice:
  `FailedPrecondition`.
- Void hides the address from `GetAddressesById` (the reader's query, run
  against the same database) and every write is `NotFound` after. Void of
  address 5: `FailedPrecondition`. Void of an address referred to only by a
  voided record succeeds (the test voids a new party at a new address
  first). Void twice: `NotFound`.
- Etag: a `[2023, ∞)` etag is `Aborted` after that row is split or ended;
  `FailedPrecondition` on a Change at 2021; rejected on a reopening Change.
  Void ignores the token's row.
- A repeated Change, Retire and Void each fail as the spec's Retries
  section says.

**3.4 Gateway** (`feat: change, retire and void addresses through the gateway`):
the three handlers as in 2.6, and rows in the two table-driven tests.

**3.5 e2e and docs** (`docs: change, retire and void addresses`):

- `test/e2e/smoke_test.go`: on the address from 2.7, change it, then
  retire and void it at the end, reading back after each step. PR 4 inserts
  the boundary steps before the retire.
- `api/proto/public/README.md`: the three RPCs.
- `docs/architecture.md`: the writer serves `ParcelsWriteService` and
  `AddressesWriteService`; "Corrections, not new facts" becomes a short
  account of correct, change, retire and void.

**Checks:** as PR 2.

## PR 4: boundary corrections (`feat/address-boundary-corrections`)

**4.1 Protos** (`feat: address boundary correction messages`):
`MoveAddressBoundaryRequest`/`Response` (`repeated Address addresses`),
`RemoveAddressBoundaryRequest`/`Response`, the `Keep` enum, and the two
RPCs on both services. Validation: `boundary` and `move_to` required and
bounded as legal times; `keep` a defined value. `move_to = boundary` and
`keep` against the rows are checked in the writer, as they depend on the
data or on two fields. `mise run generate`.

**4.2 Writer** (`feat: move and remove address boundaries in the database writer`).
Both lock, load the rows, and classify `boundary` B:

- E = the row ending at B, L = the row starting at B. Neither:
  `FailedPrecondition`, naming the nearest boundaries before and after B.
- `prev` = the last boundary before B (E's start, or the end of the row
  before the gap), `next` = the first boundary after B (L's end, or the
  start of the row after the gap). Either may be unbounded.

**Move** to T′:
- T′ = B: `InvalidArgument`.
- T′ not strictly between `prev` and `next`: `FailedPrecondition`, naming
  the boundary in the way.
- Etag: may name E or L (`checkEtag(rows, token, E, L)`).
- Uncovered interval: `[B, T′)` when only L exists and moves later;
  `[T′, B)` when only E exists and moves earlier; none when both exist or
  the move covers more time. `referrers` over it: `FailedPrecondition`.
- Write: the row that loses time first, then the other. Returns E and L,
  as present, ordered by start.

**Remove**:

| Case | `keep` | Writes |
|---|---|---|
| E and L | required (else `InvalidArgument`) | `DELETE` the row not kept, then extend the kept row to `[E.lo, L.hi)`. The etag must name the kept row. |
| Only E | must be unspecified | Extend E to the next row's start, or open. |
| Only L, with a row before the gap | must be unspecified | Extend L back to that row's end. |
| Only L, no row before it | n/a | `FailedPrecondition`: an address needs a start. |

No reference check, since nothing is uncovered. Returns the spanning row.

**4.3 Writer integration tests** (`test: move and remove address boundaries`).
Acceptance criterion 7, on address 5 unless noted:

- Move 2023 to 2022: `[2020, 2022)` and `[2022, ∞)`, two history rows, both
  returned with new etags.
- Move 2023 to 2019, and to 2020: `FailedPrecondition`.
- Remove 2023 with `KEEP_LATER`: one row `[2020, ∞)` with the later row's
  values; the deleted row is in history. `KEEP_EARLIER` keeps the earlier
  values. No `keep`: `InvalidArgument`.
- On the new address of finding 5: retire at 2025, then remove 2025, and
  it's open again. `keep` given there: `InvalidArgument`.
- Move 2020 to 2021: `FailedPrecondition` naming parcel 5. Move 2020 to
  2019 succeeds.
- Remove 2020: `FailedPrecondition`.
- A boundary that isn't one (2021): `FailedPrecondition` naming 2020 and
  2023. `move_to` = `boundary`: `InvalidArgument`.
- A gap: on a new address with rows `[2020, 2022)` and `[2024, ∞)`, move
  2024 to 2023 and remove 2022, checking the uncovered-interval rule doesn't
  fire when a gap narrows.
- Etag: naming the dropped row on a remove is `FailedPrecondition`; a stale
  one is `Aborted`; a move accepts either neighbour's.
- A repeated move or remove fails, as the spec's Retries section says.

**4.4 Gateway** (`feat: move and remove address boundaries through the gateway`):
the two handlers, mapping `repeated Address` with `mapAddress`, and rows in
the two table-driven tests.

**4.5 e2e and docs** (`docs: address boundary corrections`):

- `test/e2e/smoke_test.go`: before the retire, move the boundary the
  change made and then remove it, reading back after each step. The test
  now covers acceptance criterion 11 in its order: create, change,
  correct, move, remove, retire, void.
- `api/proto/public/README.md`: the two RPCs, and the boundary corrections
  in the "Writes" section.
- `docs/architecture.md`: boundary corrections in the account of writes.
- `CLAUDE.md`, Rules: "Writes follow the pattern in
  `docs/archive/address-writes/spec.md`: no `Update` verbs, a field mask, legal
  bounds and an etag on the read message, and a response message per RPC
  that holds it."

**Checks:** as PR 2.

## Final verification (before reporting the feature done)

Check against `main` after PR 4 merges, and list the evidence in PR 4's
description:
- Acceptance criteria 1–11, each mapped to the test that covers it.
- `openapi.yaml` has the seven new paths, and `npm pack ./sdk/js` exports
  the new messages and `Keep`.
- `buf breaking` against the last release passes without `!`.

## Owner decisions

1. **Unbounded `legal_valid_from`** (finding 3). **Decided** on
   2026-11-30: declared `optional` on `Address`, unset when the row is
   unbounded below, and encoded as "unbounded" in the etag. PR 1 records it
   in the spec.

2. **The fixture sentence** (finding 4). The spec's example becomes
   `5 Fixture Way, Testville ZZ-FX ZZ000`.
3. **Retiring in criteria 3 and 7** (finding 5). Those steps run on a new
   address with address 5's rows, and the spec's criteria say so.

*Amended in PR 2:* the plan merged with defaults for 2 and 3, so PR 2's
docs commit applies them to the spec. The owner can still reverse either
in review.

## Risks

| Risk | Mitigation |
|---|---|
| A write grows a row before shrinking its neighbour, and the exclusion constraint fails. | The ground rule, and tests for every split, move and merge check there are no errors and the expected rows. |
| Two writes in the same transaction time leave one version, so a stale etag passes. | Writes to one address are serialized by the identity-row lock, and each is its own transaction with a later `now()`. Accepted in the spec. |
| A boundary case is classified wrongly (gap, first start, unbounded start). | One classifier (4.2) used by both RPCs, and a test for each row of the spec's two tables. |
| A deployment's writer role lacks the new grants, and writes fail with `Internal`. | PRs 2–4 list the grants. The writer logs the permission error with the SQLSTATE. |
| A trigger or default change later stops `system_updated_at` moving on update, and etags never go stale. | 1.3 and 2.5 assert that an update changes the etag, so the suite catches it. |
| e2e writes accumulate addresses in a reused database. | The e2e creates without `legacy_id`, voids what it creates, and runs in a throwaway compose project. |

## Out of scope for this plan (per spec)

Authorization; RPCs that list countries and administrative areas;
`UnvoidAddress`; `GetAddressVersions`; address standardization; batch
writes; request IDs ([`../../request-ids/intent.md`](../../request-ids/intent.md));
renaming `UpdateParcel` to `CorrectParcel`.

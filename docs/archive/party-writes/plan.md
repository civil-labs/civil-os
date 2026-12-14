# Plan: party write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `e8acc8b`, #197), from [`intent.md`](intent.md) (#191) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-14 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in four PRs (PR 1–PR 4 below). Each
  is branched from `main` **after the previous one has merged**, never from
  another PR's branch. The agent never pushes to `main`. The owner merges
  each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`). A proto change, its regenerated code and
  every handler it needs are one commit.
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
- **Synthetic data only.** Tests use the fixture names ("Fixture Owner n")
  and names they make up in the same style.
- **No names or addresses in messages or logs.** Errors and log lines name
  parties, parcels, improvements and transfers by `public_id` only (spec,
  Decisions).
- **Every query treats voided records as absent**: the party, its address,
  and the parcels and improvements in the ownership check.
- **Every write runs in one transaction** that first locks the party's
  identity row with `SELECT … FOR UPDATE`, and sets `trace_id` on every row
  it inserts or updates.
- **Rows that lose legal time are written first**, and **a write updates
  each row at most once**, as the shared timeline code already does.

## Environment

Docker is reachable from the session, so `mise run test:integration` and
the e2e tests run locally.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. If the default stack is running
then, it holds the ports, and the agent asks the owner before stopping it.
Before running them, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/party-read-bounds-etags` | `feat: party bounds and etags, and parties without a mailing address` | public-api minor, Go module, migration |
| 2 | `feat/create-correct-change-party` | `feat: create, correct and change parties` | public-api minor and Go module |
| 3 | `feat/retire-void-party-boundaries` | `feat: retire and void parties, and correct their boundaries` | public-api minor and Go module |
| 4 | `docs/archive-party-writes` | `docs: archive the party writes docs` | none |

PR 1 is the read side and the schema: the etag kind, `Party`'s bounds and
etag, the shared `internal/partyrow` package, and the nullable mailing
address with its migration. Everything a write returns exists and is
tested before any write does. PR 2 adds `PartiesWriteService` and the
three writes that never uncover legal time, so it has no ownership check.
PR 3 adds the four writes that can uncover time or hide the party, all of
which share the ownership check. PR 4 moves the docs to the archive.

Every PR is additive. The migration in PR 1 only drops a `NOT NULL`, so a
release from before it keeps working against the migrated database: its
reads already left-join the address (finding 1).

## Owner decisions

None open. The spec merged on 2026-12-14 as written, so its three
*proposed* choices (ownership on voided records is ignored, names are 1 to
500 trimmed characters and not unique, and existing ownership outside a
party's life isn't checked until a write uncovers time around it) are taken
as accepted. The owner reviews the HCL change in PR 1 before generating the
migration (step 1.2).

## Findings from planning

These were checked against the code on `main` at `e8acc8b`.

1. **Every read already keeps a party with a null address.** No read query
   changes for the nullable column. Each one either left-joins the address
   or doesn't join it:

   | Read | Where | Address join |
   |---|---|---|
   | `GetPartiesById` | `database-reader/parties.go`, `visiblePartyJoinsSQL` | `LEFT JOIN`, address id set through `CASE` |
   | `GetPartiesByAddressId` | `database-reader/addresses.go` | inner join on `addr`, so a null address is never returned, as the spec requires |
   | `GetParcelsByPartyId` | `database-reader/parties.go` | none |
   | Parcel owner name and address (every parcel read and the writer's `readParcel`) | `internal/parcelrow`, `parties_agg` | `LEFT JOIN` |
   | Improvement shares and `GetImprovementsByPartyId` | `database-reader/improvements.go` | none |
   | Transfer parties, including `GetTransfersByPartyId` | `database-reader/transfers.go` | `LEFT JOIN` on both attributes and address |

   Parcel search and comparables don't join parties.
   | Address referrer check | `database-writer/addresses.go`, `referrers` | `x.address_id = $1`, which a null never matches |

   PR 1's reader tests prove it for one fixture party (step 1.5).
2. **`internal/partyrow`** takes `visiblePartyColumnsSQL` and
   `visiblePartyJoinsSQL` out of the reader, as `internal/addressrow` did for
   addresses. It adds `lower(pa.legal_valid_range)`,
   `upper(pa.legal_valid_range)` and `pa.system_updated_at`, and a `Scan`
   that builds the mesh `Party` with its etag (`KindPartyAttributes`) and
   bounds. The reader's two party reads and the writer's `readParty` use it.
   The SQL is otherwise unchanged, with the legal time as `$1`.
3. **The timeline code is already shared.** `timeline.go` (from the parcel
   writes) has `load`, `setRange`, `checkEtag`, `rowAt`, `classify`,
   `uncovered`, `moveEffects`, `moveBoundary`, `planRemoval` and `remove`. A
   `partyTimeline` value over `core.party_attributes` is all the party
   writes need. There's no cascade.
4. **The address check.** `checkAddressCovers` in `parcels.go` takes a
   `parcelAttrs` and says "the parcel's row". Step 2.1 makes it take the
   address's internal and public IDs and the referring record's kind, so
   parties reuse it. The parcel messages are unchanged. The address is
   looked up and locked `FOR KEY SHARE`, as `applyParcelFields` does, so a
   concurrent `RetireAddress` or `VoidAddress` (which takes `FOR UPDATE`)
   waits. Lock order is party, then address. The address writer never
   locks a party, so there's no cycle.
5. **The ownership check** is one query over the four referrer tables, in
   the style of `referrers` and `transfersIn`. It returns up to
   `maxBlockers + 1` lines, each `parcel <id>`, `improvement <id>` or
   `transfer <id> on <time>`, and the error joins them with `listBlockers`.
   For a retire or move, ownership rows match on
   `legal_valid_range && tstzrange(u.from, u.to, '[)')` and transfers on
   `transfer_timestamp <@` the same range. For a void, every row matches.
   Parcel and improvement rows join their record with `NOT is_voided`.
   Transfer rows don't, as the spec says.
6. **Concurrency with other writers.** Party writes don't lock ownership or
   transfer rows. Today only the parcel writes touch those rows: a parcel
   retire or boundary move only shortens ownership rows, and a parcel void
   only makes them ignored. Neither can turn a passing check into a wrong
   one. The transfer writes will add the party lock (spec, Concurrency).
7. **Logs don't carry names.** `inTx` logs only the RPC, the party's
   `public_id` and the trace ID, and logs an unexpected error with pgx's
   `PgError.Error()`. That gives Postgres's message and SQLSTATE, not its
   `Detail`, which is where Postgres puts a failing row's values. The
   gateway's request log has no bodies. PR 2 and PR 3 add a test that
   captures the writer's log and checks it for fixture names (step 2.4).
8. **Indexes.** Every lookup is indexed: `idx_parties_public_id`,
   `idx_parties_legacy_id` (unique, voided or not, for `AlreadyExists`),
   `idx_party_attributes_party_id`, `idx_address_attributes_address_id`,
   and `party_id` on all four referrer tables (`idx_parcel_parties_party_id`,
   `idx_improvement_parties_party_id`, `idx_rpt_party_parcels_party_id`,
   `idx_rpt_party_improvements_party_id`).
9. **Writer grants.** Compose runs the writer as `postgres`. Elsewhere its
   role needs, beyond what the parcel and address writes use: `INSERT` and
   `UPDATE` on `core.parties`; `INSERT`, `UPDATE` and `DELETE` on
   `core.party_attributes`; `SELECT` on `core.improvement_parties`,
   `core.improvements` and `core.real_property_transfer_party_improvements`.
   The history triggers are `SECURITY DEFINER`. PRs 2 and 3 list the grants
   each needs in their descriptions, and the owner applies them. Nothing
   here touches the deployment repos.
10. **Unbounded rows.** A party row may be unbounded below, as for
    addresses. The shared code handles nil bounds, and the ownership check
    treats an ownership row unbounded below as reaching into any U that
    starts before its end.

## PR 1: bounds, etags and the nullable address (`feat/party-read-bounds-etags`)

**1.1 Etag kind** (`feat: etag kind for party attributes`):
`KindPartyAttributes = 10` in `internal/etag`, with round-trip and
wrong-kind cases in its tests.

**1.2 Schema** (`feat: allow parties without a mailing address`).
`party_attributes.address_id` and `party_attributes_history.address_id`
become `null = true`. The foreign key and index stay. `mise run check`.
Then the agent stops and gives the owner the change to review, as the
atlas-migrations skill says, with the SQL it expects:

```sql
ALTER TABLE "core"."party_attributes" ALTER COLUMN "address_id" DROP NOT NULL;
ALTER TABLE "core"."party_attributes_history" ALTER COLUMN "address_id" DROP NOT NULL;
```

Operational effect: a catalog change under a brief `ACCESS EXCLUSIVE` lock,
with no rewrite or scan. Loaders that set an address keep working. Once the
owner approves, they run `mise run db:diff` and `mise run db:validate`, and
the agent reviews the generated migration and commits it with the HCL.

**1.3 Protos, `internal/partyrow` and the reader**
(`feat: party bounds and etags on reads`), one commit:

- Public and mesh `Party` gain `string etag = 5`,
  `optional google.protobuf.Timestamp legal_valid_from = 6` and
  `legal_valid_to = 7`, documented as on `Address`. The public
  `mailing_address_id` comment says it's unset when the address is unknown,
  voided or not live.
- `mise run generate`.
- `internal/partyrow` (finding 2), and the reader's `GetPartiesById` and
  `GetPartiesByAddressId` switched to it.
- The gateway's `mapParty` maps the three fields.

**1.4 Fixtures** (no commit unless needed). The fixtures already give every
party a mailing address. Null addresses are set by SQL inside the tests
that need them, since each test database is a copy of the fixture template.

**1.5 Tests** (`test: party bounds, etags and parties without a mailing address`).
Spec acceptance criterion 9:

- Party 8 reads with `legal_valid_from` 2023, no `legal_valid_to`, and an
  etag decoding to 2023 and its `system_updated_at`. At 2021 it reads
  `[2020, 2023)` with another etag. An `UPDATE` in the test changes the
  current etag and not the 2021 one. A row set unbounded below reads with
  `legal_valid_from` unset.
- With party 3's address set to null by SQL: `GetPartiesById` returns it
  with no `mailing_address_id` or `mailing_address`.
  `GetPartiesByAddressId` for address 3 leaves it out. It's still an owner
  of parcel 3 (primary owner name set, address unset), of improvements 2
  and 3, and a party of transfers 2 and 7.
- `TestPublicRPCs` covers the new fields by reflection.

**1.6 Docs** (`docs: party bounds and etags, and parties without a mailing address`):

- `api/proto/public/README.md`: `Party`'s bounds and etag, and that a party
  may have no mailing address.
- `CLAUDE.md`, Known mistakes: "Assuming a party has a mailing address. It
  may not, and reads return it with none."

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` passes without `!`.
- `mise run test:integration`, including the migration tests.
- e2e in its own compose project (see [Environment](#environment)).

## PR 2: create, correct and change (`feat/create-correct-change-party`)

**2.1 Shared address check** (`refactor: share the address coverage check`).
No behaviour change. `checkAddressCovers(ctx, tx, addressID, publicID, kind,
from, to)` and a `lockLiveAddress(ctx, tx, field, publicID)` that returns the
internal ID under `FOR KEY SHARE`, or `InvalidArgument` when it's unknown or
voided, both moved out of `parcels.go` (finding 4). The parcel integration
tests pass unchanged.

**2.2 Protos, writer and gateway** (`feat: create, correct and change parties`),
one commit:

- Public: `PartyFields`, `Keep` (declared now so PR 3 adds no enum),
  `CreatePartyRequest`/`Response`, `CorrectPartyRequest`/`Response`,
  `ChangePartyRequest`/`Response`, and the three RPCs on `PartiesService`,
  as in the spec, with the spec's validation: UUIDs, legal time bounds,
  `name` 1 to 500 characters, `legacy_id` at most 1,000.
- Mesh: a new `PartiesWriteService` with the three RPCs, mirroring the
  public messages.
- `mise run generate`.
- Writer, a new `parties.go`:
  - `PartyServer`, registered in `newHandler`, and `partyWrite` over
    `inTx`, with `what = "party"` and `idKey = "party_id"`.
  - `lockParty` (`NotFound` when unknown or voided) and `partyTimeline`.
  - `partyAttrs{name string; addressID *int64; addressPublicID string}`,
    `loadPartyAttrs`, `insertPartyAttrs` and `updatePartyAttrs`.
  - `checkPartyMask` (paths `name` and `mailing_address_id`) and
    `applyPartyFields`: `name` trimmed with `strings.TrimSpace`, and
    `InvalidArgument` when it's empty or masked without a value; a masked,
    unset `mailing_address_id` clears it; a set one goes through
    `lockLiveAddress`.
  - The reference check where the spec says: on a row whose address the
    write sets, over its whole range, and on a row with an address that
    gains time, over the time gained.
  - `readParty(tx, partyID, at)` through `partyrow`, at `readTime`.
  - **Create:** insert `core.parties` with `legacy_id` (`AlreadyExists` on
    `idx_parties_legacy_id`); `name` is required; insert the row over
    `[effective_from, ∞)` after the address check.
  - **Correct** and **Change:** as `CorrectAddress` and `ChangeAddress`, on
    `partyTimeline`. A reopening change without `name` in the mask is
    `InvalidArgument`, and its unmasked address is null.
- Gateway: `PartyServer` gains a `dbWriterClient`, wired in `main.go` when
  `DBWriterHost` is set; the three handlers through `forwardWrite`, with a
  `mapPartyFields` mapper and `mapParty`; `partyWrites`,
  `TestPartyWritesListed`, `TestPartyWritesForwardTraceparent` and
  `TestPartyWritesWithoutWriter`, as for affordances.

**2.3 Integration tests** (`test: create, correct and change parties`), in
`parties_integration_test.go`. Spec acceptance criteria 1 to 3, and the
etag cases of 7:

- Create as criterion 1, with history rows checked.
- Correct as criterion 2, plus: a voided or unknown address is
  `InvalidArgument`; correcting a name on a row whose address the test
  ended early by SQL succeeds, and setting that address is
  `FailedPrecondition`.
- Change as criterion 3. The reopening case retires a test party by SQL,
  since `RetireParty` arrives in PR 3.
- Etags: a parcel etag is `InvalidArgument`; a stale token, or one naming
  a row that's gone, is `Aborted`; a current token of another row, or any
  token on a reopening change, is `FailedPrecondition`, as the template
  says.
- `trace_id` comes from `traceparent`.

**2.4 Personal data test** (`test: party writes keep names out of messages and logs`).
Criterion 8 for PR 2's refusals: the writer under test logs to a buffer
through `slog`. After every refused write in 2.3, neither the returned
message nor the buffer contains "Fixture Owner" or a fixture address line.
PR 3 extends the same test.

**2.5 e2e and docs** (`docs: create, correct and change parties`):

- `test/e2e/smoke_test.go`: create a party with address 21, change its
  mailing address to address 19 a year later, and read both versions back
  (criterion 11).
- `api/proto/public/README.md`: the three RPCs, and in "Writes", that party
  writes don't change ownership.
- `docs/architecture.md`: the writer's party writes.

**Checks:** as PR 1, and the grants of finding 9 for these RPCs in the PR
description.

## PR 3: retire, void and boundaries (`feat/retire-void-party-boundaries`)

**3.1 Ownership check** (`feat: the party ownership check`): `partyBlockers(ctx,
tx, partyID, u interval)` in `party_ownership.go`, as finding 5 says, and
`checkPartyBlockers`, which makes the refusal. `interval{}` means all time
(void), as `transfersIn` takes it for `VoidParcel`. Postgres builds the
range from the bounds, with a nil bound unbounded, so there's no Go range
logic to unit-test: 3.3 covers unbounded ends through the RPCs. No RPC uses
it yet, so this commit is dead code that builds and is tested in 3.3.

**3.2 Protos, writer and gateway** (`feat: retire and void parties, and correct their boundaries`),
one commit:

- Public and mesh: `RetirePartyRequest`/`Response`,
  `VoidPartyRequest`/`Response`, `MovePartyBoundaryRequest`/`Response`,
  `RemovePartyBoundaryRequest`/`Response`, and the four RPCs, as in the
  spec. `mise run generate`.
- Writer:
  - **Retire:** `RetireAddress` steps 1 to 3 on `partyTimeline`, then
    `partyBlockers` over `[T, ∞)`, then the range update.
  - **Void:** `partyBlockers` with no interval, then `is_voided` and
    `voided_at`. The etag is checked and its row ignored, as `VoidAddress`
    does.
  - **Move:** as `MoveAddressBoundary`; when `moveEffects` reports lost
    time, `partyBlockers` over it; when a row with an address gains time,
    the address check over the gain.
  - **Remove:** as `RemoveAddressBoundary`, with the address check on the
    row that grows. No ownership check: removing never uncovers time.
  - Each refusal is `FailedPrecondition`:
    `cannot retire party <id>: still named by <blockers>`.
- Gateway: the four handlers, and `partyWrites` grows to seven.

**3.3 Integration tests** (`test: retire and void parties, and correct their boundaries`).
Spec acceptance criteria 4 to 6, the rest of 7, and 8 for these
refusals:

- Retire as criterion 4. The test parties are created by `CreateParty`;
  the transfer case and the voided-parcel case add their transfer and
  ownership rows by SQL. An improvement-only owner is refused too, naming
  the improvement.
- Move and remove on party 8 as criterion 5. Moving its 2023 boundary to
  2022 checks address 8 over `[2022, 2023)`.
- Void as criterion 6, plus a test party named only by a transfer is
  refused.
- The personal data test of 2.4 covers every refusal here.
- The reopening case in 2.3 switches from SQL to `RetireParty`.

**3.4 e2e and docs** (`docs: retire and void parties, and correct their boundaries`):

- The smoke test moves the created party's boundary, retires it, and voids
  it, reading back after each step, so repeated runs leave no party
  behind. Voiding party 1 is refused.
- `api/proto/public/README.md`: the four RPCs, and that a retire, a
  boundary move or a void is refused while ownership or a transfer depends
  on the party.

**Checks:** as PR 1, and the grants of finding 9 in the PR description.

## PR 4: archive (`docs/archive-party-writes`)

`docs: archive the party writes docs`, after PR 3 merges:
`docs/party-writes/` moves to `docs/archive/party-writes/`. Relative links
inside the three files are updated (`../archive/…` becomes `../…`, and
links to live docs gain a `../`). So are links to them from elsewhere,
such as `docs/party-merge/intent.md` if #198 has merged and
`docs/real-property-transfer-writes/intent.md`. A `grep -rn "party-writes/"
docs CLAUDE.md` before and after confirms no link is left dangling.

## Acceptance criteria map

| Spec criterion | Where |
|---|---|
| 1 Create | 2.3 |
| 2 Correct | 2.3 |
| 3 Change | 2.3, reopening via `RetireParty` in 3.3 |
| 4 Retire | 3.3 |
| 5 Move and remove | 3.3 |
| 6 Void | 3.3 |
| 7 Etags | 2.3, 3.3 |
| 8 No names in messages | 2.4, 3.3 (plus logs, finding 7) |
| 9 Reads | 1.5 |
| 10 Gateway | 2.2, 3.2 |
| 11 e2e | 2.5, extended in 3.4 |

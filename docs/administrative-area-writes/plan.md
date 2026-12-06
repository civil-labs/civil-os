# Plan: administrative area write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `cdf2a40`, #149). The spec was written without an intent. |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-06 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **One PR**, branched from `main` after this plan merges. The agent never
  pushes to `main`. The owner merges.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`).
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit. If the departure changes the spec,
  the agent stops and asks the owner first.
- **Verification before "done".** The PR's checks are run locally, and their
  output goes in the PR description before the PR is reported as done.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`, and the regenerated `api/gen/go`, `internal/gen/go`
  and SDK output are committed with the `.proto` change.
- **Synthetic data only.** Tests use the fixtures' `ZZ` "Testland", its
  area `ZZ-FX`, and countries and areas they create (`ZY` "Otherland",
  `NU`, `NV`).
- **No Atlas, no migration.** The spec changes no schema.
- **Every write runs in one transaction** (`inTx`) that sets `trace_id` on
  the row it inserts or updates.

## Environment

Docker is reachable from the session (server 29.5.3 on 2026-12-06), so
`mise run test:integration` and the e2e tests run locally.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. If the default stack is running
then, it holds the ports, and the agent asks the owner before stopping it.
Before running them, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/administrative-area-writes` | `feat: add administrative area write APIs` | public-api minor and Go module |

The country writes needed two PRs because their reads gained an RPC
(`GetCountryNames`) and the etag package gained a form. Here the reads
only gain a field and the etag package already has the form, so one PR
holds it. Its read-side commit comes first, so everything a write sends
back exists and is tested before any write does.

## Findings from planning

These were checked against the code on `main` at `cdf2a40`. (1) to (6)
fill in details the spec leaves open. (7) corrects a slip in the spec's
acceptance criteria.

1. **The etag form already exists.** `internal/etag` has `EncodeVersion`
   and `DecodeVersion` from the country writes. Areas use them. An address
   etag sent to `CorrectAdministrativeArea` is `InvalidArgument`, as for
   countries. A country's etag isn't told apart from an area's: both
   encode only a time. Sent to the wrong RPC, it's `Aborted`, unless the
   two rows were written in one transaction, as the fixtures' `ZZ` and
   `ZZ-FX` were, and then it passes. The etag guards against a concurrent
   change to the row the request names, not against a token from another
   row, so the plan accepts this and the spec needs no change.
2. **Three places build an `AdministrativeArea`** and each needs the etag:
   - the reader's `GetAdministrativeAreas`
     (`services/database-reader/countries.go`), which selects
     `public_id, code, name` and also needs `system_updated_at`;
   - `internal/addressrow`, for an address's area, whose `Columns` gains
     `ar.system_updated_at` and whose `Scan` sets the etag, as it does for
     the country;
   - the gateway's area mapping (`services/gateway/countries.go`), which
     copies it.
3. **Closing the "unused" race takes two locks.** The spec lets `code`
   change only while no address uses the area, so that no stored
   formatted address holds the old code. Two things can break that:
   - *An address write that's under way.* It takes a `FOR KEY SHARE` lock
     on the area's row through its foreign keys when it inserts. The
     writer locks the area with `SELECT … FOR UPDATE` before the
     [unused](spec.md#unused) check, which conflicts with `FOR KEY SHARE`.
     So the address write commits first and the check sees it. An
     `UPDATE` of `code` alone would only take `FOR NO KEY UPDATE`, which
     doesn't conflict, so the explicit lock is needed even without an
     etag.
   - *An address write that read the code before the recode committed.*
     When a write sets `administrative_area_id`, `applyFields` reads the
     area's `code` with a plain `SELECT`
     (`services/database-writer/addresses.go`, the query on
     `administrative_areas` by `public_id`), and later builds the
     formatted address from it. A recode that commits between that read
     and the insert leaves the address with the old code. So that query
     gains `FOR KEY SHARE`. Then either the address write locks first, and
     the recode waits and finds the area in use, or the recode locks
     first, and the address read waits and returns the new code. This
     changes the address writes only by that wait, not what they return.
   History rows only appear when an address that already refers to the
   area changes, and such an area isn't unused, so they need nothing
   more. A test covers both orders.
4. **The referrer check generalizes.** `countryReferrers`
   (`services/database-writer/countries.go`) builds the
   `FailedPrecondition` message, and its text says "cannot delete
   country". The address and history queries differ from the area ones
   only in their column. So a shared `referrers(tx, what, groups, id)`
   takes the subject ("delete country ZZ", "change the code of
   administrative area ZZ-FX") and the queries, and `countryReferrers`
   becomes a caller of it. The address query probes `core.addresses` by
   the `address_id` index and stops at 11, so a refusal stays quick
   without an index on `administrative_area_id`.
5. **The mesh needs its own validation.** It has no protovalidate, so the
   writer checks the code pattern, the name length, UUIDs and the mask
   itself, as the country writes do (`checkCountryFields`,
   `checkCountryMask`).
6. **The gateway tests' filler already fits.** `validString` gives fields
   named `code` the value `ZZ`, which matches the area code pattern, and
   `country_id` a UUID. `TestPublicRPCs` walks every method of
   `AddressesService` and requires each mesh message to mirror its public
   one, so it covers the new RPCs. `TestAddressWritesWithoutWriter` and
   `TestAddressWritesForwardTraceparent` are table-driven, so the PR adds
   rows. `TestReverseLookupPlacement` lists reads only, so it doesn't
   change. Authorization doesn't change either: `admin_services` is empty
   by default.
7. **Acceptance criterion 5 can't fail as worded.** It recodes `NU` to
   `NV`, then expects moving it to `ZY`, "which has its own `NU`", to be
   `AlreadyExists`. By then the area's code is `NV`, so the move
   succeeds. The test instead creates `NV` in `ZY` (which also tests
   criterion 1's per-country uniqueness), expects the move to be
   `AlreadyExists`, deletes `ZY`'s `NV`, and expects the move to succeed.
   The docs commit rewords the criterion to match.

## PR 1: the writes (`feat/administrative-area-writes`)

**1.1 Reads** (`feat: administrative area etags`):

- Public and mesh `AdministrativeArea` gain `string etag = 5`, with the
  spec's comment. The stale "Empty when no country has been set" sentence
  on `country_id` goes.
- The reader, `internal/addressrow` and the gateway, as in finding 2.
- `mise run generate`.
- Reader integration tests (acceptance criterion 11):
  `GetAdministrativeAreas` for `ZZ` and an address's area carry the same
  etag for `ZZ-FX`, which decodes with `DecodeVersion` to its
  `system_updated_at`. An `UPDATE` of `ZZ-FX` in the test changes it.

**1.2 Writer refactor** (`refactor: share the writer's referrer check`):
`referrers` as in finding 4. The country integration tests pass
unchanged: the message for countries stays word for word.

**1.3 Protos, writer and gateway** (`feat: add administrative area write APIs`),
one commit, because new RPCs don't build until the writer and gateway
implement them:

- **Protos:** `AdministrativeAreaFields`, the three request and response
  pairs, and the three RPCs on `AddressesService` (public) and
  `AddressesWriteService` (mesh), as in the spec. Validation: `code`
  matches `^[A-Z0-9]+(-[A-Z0-9]+)*$` and is at most 10 characters; `name`
  1 to 100 characters; UUIDs; `update_mask` required. The public `code`
  comment says writes require that pattern, though rows a loader stored
  may not match it. `mise run generate`.
- **Writer:** `services/database-writer/administrative_areas.go`, the three
  handlers on `AddressServer`, each in `inTx`:
  - **Shared:** `checkAreaFields` and `checkAreaMask` (finding 5);
    `lockArea(tx, publicID)` locks the row `FOR UPDATE` and returns its
    ID, code, `country_id` and `system_updated_at` (`NotFound` when absent);
    the etag check reuses the country writes' with the area's version;
    `countryByPublicID(tx, id)` returns the country's ID, or
    `InvalidArgument` when there's none; `areaReferrers(tx, id, subject)`
    runs the address and history queries through `referrers`;
    `readArea(tx, id)` returns the `AdministrativeArea` as the reader
    builds it.
  - **Address writes:** the area lookup in `applyFields` gains
    `FOR KEY SHARE` (finding 3).
  - **Errors:** `23505` on `idx_administrative_areas_country_id_code` is
    `AlreadyExists`; `23503` on `administrative_areas`' `fk_country_id` is
    `InvalidArgument` (a country deleted between the check and the write).
    The rest is `inTx`'s mapping.
  - **CreateAdministrativeArea:** validate; resolve the country; insert
    (a code in use: `AlreadyExists` naming it and the country's code).
  - **CorrectAdministrativeArea:** validate the mask (`code`, `name` and
    `country_id`, each set when named); lock; check the etag; resolve a
    masked country; if the masked `code` or the resolved country differs
    from the stored value, `areaReferrers` (`FailedPrecondition`); then
    `UPDATE` the masked columns and `trace_id`.
  - **DeleteAdministrativeArea:** lock; check the etag; `areaReferrers`;
    `DELETE`.
- **Gateway:** the three handlers in a new
  `services/gateway/administrative_areas.go`, `Unavailable` without the
  writer, forwarding `traceparent`, mapping `AdministrativeAreaFields` and
  the responses; rows in `TestAddressWritesWithoutWriter` and
  `TestAddressWritesForwardTraceparent`. Acceptance criterion 12.

**1.4 Writer integration tests** (`test: administrative area writes`), in
`services/database-writer/administrative_areas_integration_test.go`.
Acceptance criteria 1–10 as the spec words them, with criterion 5 as in
finding 7, plus:

- Criterion 3: a fixture address read with `GetAddressesById`'s query
  after the rename shows the new name.
- Criterion 6: the history case creates an area and an address in it,
  then corrects the address to `ZZ-FX`, so only a history row refers to
  the new area. An area with more than 10 referring addresses names 10 and
  "and more".
- An address etag sent to `CorrectAdministrativeArea` is
  `InvalidArgument` (finding 1).
- The locks (finding 3), each order in two transactions:
  - A correction locks the unused area and recodes it before committing.
    An address write setting that area, started meanwhile, waits, then
    stores a formatted address with the new code.
  - An address write setting the area has read its code and not yet
    committed. A correction of the code waits, then is
    `FailedPrecondition`.

**1.5 e2e and docs** (`docs: administrative area writes`):

- `test/e2e/smoke_test.go`, criterion 13: create an area in `ZZ` with a
  code not in the fixtures, rename and recode it, see it in
  `GetAdministrativeAreas`, and delete it. It deletes what it creates, so
  repeated runs don't collide.
- `api/proto/public/README.md`: the three RPCs in the services table.
- `docs/architecture.md`: the writer also writes administrative areas.
- `docs/archive/country-writes/spec.md`: the "Out of scope" line on area
  writes points to `docs/administrative-area-writes/spec.md`.
- `docs/administrative-area-writes/spec.md`: criterion 5 as in finding 7.
- The PR description lists the writer grants from the spec.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` passes without `!`.
- `mise run test:integration` passes, with no existing test changed.
- e2e in its own compose project (see [Environment](#environment)) passes.
- `npm pack ./sdk/js` exports `AdministrativeAreaFields` and the new
  request and response messages.

## Final verification (before reporting the feature done)

Check against `main` after the PR merges, and list the evidence in its
description:
- Acceptance criteria 1–13, each mapped to the test that covers it.
- `openapi.yaml` has the three new paths.
- `buf breaking` against the last release passes without `!`.
- The feature folder moves to `docs/archive/administrative-area-writes/`
  in a follow-up `docs:` PR.

## Risks

| Risk | Mitigation |
|---|---|
| An address write adds a reference, or builds from the old code, around a recode, leaving a formatted address with a code the area no longer has. | The area's `FOR UPDATE` lock and the address writes' `FOR KEY SHARE` read (finding 3), with a test in both orders. |
| An area is removed or recoded under history rows that point at it. | The history query in the unused check, tested by criterion 6. |
| Two writes give one country the same code twice. | The unique index; the writer maps the violation to `AlreadyExists`. |
| A deployment's writer role lacks the new grants, and writes fail with `Internal`. | The PR lists the grants. The writer logs the permission error with its SQLSTATE. |
| A slow passing unused check on a large deployment. | Accepted in the spec, as for countries. An index on `address_attributes(administrative_area_id)` is the fallback, as its own spec change. |
| A country's etag is accepted for an area written in the same transaction (finding 1). | Accepted: it needs a caller to send a token from another row. |
| The refactor changes the country delete's message. | The country tests check the message unchanged. |

## Out of scope for this plan (per spec)

Recoding or moving an area that addresses use; alternative names for
areas; tying the US territories' two forms together; history, voiding and
undeleting; batch writes; a default policy restricting these writes to
admins; checking codes against ISO 3166-2 or USPS; request IDs
([`../request-ids/intent.md`](../request-ids/intent.md)).

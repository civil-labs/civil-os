# Plan: administrative area write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `cdf2a40`, #149). The spec was written without an intent. |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-06 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Two PRs.** PR 1 is branched from `main` after this plan merges. PR 2,
  which only archives the docs, is branched from `main` **after PR 1 has
  merged**, never from PR 1's branch. The agent never pushes to `main`.
  The owner merges each PR.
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
| 2 | `docs/archive-administrative-area-writes` | `docs: archive the administrative area writes docs` | none |

The country writes needed two PRs of code because their reads gained an
RPC (`GetCountryNames`). Here the reads only gain a field, so one PR holds
all the code. The etag change and the read side come first, so everything
a write sends back exists and is tested before any write does. PR 2 moves
the docs to the archive once the code has merged, as #148 did for the
country writes.

## Findings from planning

These were checked against the code on `main` at `cdf2a40`. (1) led the
owner to amend the spec. (2) to (6) fill in details the spec leaves open.
(7) corrects a slip in the spec's acceptance criteria.

1. **A country's etag couldn't be told from an area's.**
   `EncodeVersion` encodes only a time, so the two rows' tokens matched
   when one transaction wrote both, as the fixtures' `ZZ` and `ZZ-FX`
   were. The owner decided that every etag names its row type, and the
   spec's [Etag](spec.md#etag) section now says so. In `internal/etag`:
   - The `v1.` format changes in place: base64url of a kind byte
     (1 address, 2 country, 3 administrative area), the flag byte, and
     the two microsecond times, 18 bytes. `Kind` is a named type with
     those three constants.
   - `Encode(kind, legalFrom, version)`, `Decode(kind, token)`,
     `EncodeVersion(kind, version)` and `DecodeVersion(kind, token)`. A
     token of another kind, or of the other form, is `ErrInvalid`, which
     the writers already map to `InvalidArgument`.
   - Old 17-byte tokens aren't read: their length is wrong, so they're
     `ErrInvalid`. The owner accepted that, since civil-os is in alpha
     and no production workflow relies on etags.
   - Every caller passes its kind: the address row and writer
     (`KindAddress`), the country reader and writer (`KindCountry`), and
     the new area code (`KindAdministrativeArea`).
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

**1.1 Etag kinds** (`feat: etags name their row type`), as in finding 1:

- `internal/etag`: the kind byte, `Kind` and the new signatures. The
  package comment points to the spec's Etag section.
- The callers in `internal/addressrow`, the reader and the writer pass
  their kind.
- Unit tests: a round trip for each kind and form; a token of each kind
  rejected by the others; each form rejected by the other's function;
  a kind byte of 0 or 4 rejected; an old 17-byte token rejected;
  malformed tokens as today.
- Integration tests that decode a token pass its kind; nothing else in
  them changes.

**1.2 Reads** (`feat: administrative area etags`):

- Public and mesh `AdministrativeArea` gain `string etag = 5`, with the
  spec's comment. The stale "Empty when no country has been set" sentence
  on `country_id` goes.
- The reader, `internal/addressrow` and the gateway, as in finding 2.
- `mise run generate`.
- Reader integration tests (acceptance criterion 11):
  `GetAdministrativeAreas` for `ZZ` and an address's area carry the same
  etag for `ZZ-FX`, which decodes with
  `DecodeVersion(etag.KindAdministrativeArea, …)` to its
  `system_updated_at`. An `UPDATE` of `ZZ-FX` in the test changes it.

**1.3 Writer refactor** (`refactor: share the writer's referrer check`):
`referrers` as in finding 4. The country integration tests pass
unchanged: the message for countries stays word for word.

**1.4 Protos, writer and gateway** (`feat: add administrative area write APIs`),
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
    `checkAreaEtag(version, token)` decodes with
    `KindAdministrativeArea` (`InvalidArgument` if it doesn't, `Aborted`
    if it differs);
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

**1.5 Writer integration tests** (`test: administrative area writes`), in
`services/database-writer/administrative_areas_integration_test.go`.
Acceptance criteria 1–10 as the spec words them, with criterion 5 as in
finding 7, plus:

- Criterion 3: a fixture address read with `GetAddressesById`'s query
  after the rename shows the new name.
- Criterion 6: the history case creates an area and an address in it,
  then corrects the address to `ZZ-FX`, so only a history row refers to
  the new area. An area with more than 10 referring addresses names 10 and
  "and more".
- Criterion 8's etag types (finding 1): `ZZ`'s etag and an address's
  are `InvalidArgument` on `CorrectAdministrativeArea` and
  `DeleteAdministrativeArea`, and `ZZ-FX`'s is `InvalidArgument` on
  `CorrectCountry`, though `ZZ` and `ZZ-FX` share a `system_updated_at`.
- The locks (finding 3), each order in two transactions:
  - A correction locks the unused area and recodes it before committing.
    An address write setting that area, started meanwhile, waits, then
    stores a formatted address with the new code.
  - An address write setting the area has read its code and not yet
    committed. A correction of the code waits, then is
    `FailedPrecondition`.

**1.6 e2e and docs** (`docs: administrative area writes`):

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
- `mise run test:integration` passes, with no existing test changed
  beyond passing a kind to the etag package (1.1).
- e2e in its own compose project (see [Environment](#environment)) passes.
- `npm pack ./sdk/js` exports `AdministrativeAreaFields` and the new
  request and response messages.

## PR 2: archive the docs (`docs/archive-administrative-area-writes`)

One commit, `docs: archive the administrative area writes docs`, as #148
did for the country writes:

- `git mv docs/administrative-area-writes docs/archive/administrative-area-writes`.
- Relative links inside the moved spec and plan are fixed: each `../`
  gains a level, and links into `archive/` lose it.
- Every link and citation of `docs/administrative-area-writes/` elsewhere
  points to the archive path, found with
  `git grep -n 'docs/administrative-area-writes\|\.\./administrative-area-writes'`.
  That includes the public README, the archived country writes spec's "Out
  of scope" line, and comments PR 1 adds in protos, `internal/etag`,
  `internal/addressrow`, the reader, the writer and the gateway.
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

## Final verification (before reporting the feature done)

Check against `main` after PR 1 merges, and list the evidence in its
description:
- Acceptance criteria 1–13, each mapped to the test that covers it.
- `openapi.yaml` has the three new paths.
- `buf breaking` against the last release passes without `!`.

The feature is done when PR 2 merges.

## Risks

| Risk | Mitigation |
|---|---|
| An address write adds a reference, or builds from the old code, around a recode, leaving a formatted address with a code the area no longer has. | The area's `FOR UPDATE` lock and the address writes' `FOR KEY SHARE` read (finding 3), with a test in both orders. |
| An area is removed or recoded under history rows that point at it. | The history query in the unused check, tested by criterion 6. |
| Two writes give one country the same code twice. | The unique index; the writer maps the violation to `AlreadyExists`. |
| A deployment's writer role lacks the new grants, and writes fail with `Internal`. | The PR lists the grants. The writer logs the permission error with its SQLSTATE. |
| A slow passing unused check on a large deployment. | Accepted in the spec, as for countries. An index on `address_attributes(administrative_area_id)` is the fallback, as its own spec change. |
| A client holds an address or country etag issued before the release. | Accepted (owner): its write is `InvalidArgument`, and it reads the record again. The PR description says so. |
| A token of one row type passes another's check. | Tokens name their type, and the decoders check it (finding 1), with tests across all three types. |
| The refactor changes the country delete's message. | The country tests check the message unchanged. |

## Out of scope for this plan (per spec)

Recoding or moving an area that addresses use; alternative names for
areas; tying the US territories' two forms together; history, voiding and
undeleting; batch writes; a default policy restricting these writes to
admins; checking codes against ISO 3166-2 or USPS; request IDs
([`../../request-ids/intent.md`](../../request-ids/intent.md)).

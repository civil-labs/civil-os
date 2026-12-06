# Plan: country write APIs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `4e780e5`, #142). The spec was written without an intent. |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-06 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in two PRs (PR 1 and PR 2 below).
  PR 2 is branched from `main` **after PR 1 has merged**, never from PR 1's
  branch. The agent never pushes to `main`. The owner merges each PR.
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
- **Synthetic data only.** Tests use the fixtures' `ZZ` "Testland" and
  countries they create (`ZY` "Otherland" and similar).
- **No Atlas, no migration.** The owner accepted the unindexed scans of
  decision 1.
- **Every write runs in one transaction** that sets `trace_id` on every row
  it inserts or updates.

## Environment

Docker is reachable from the session (server 29.4.1 on 2026-12-06), so
`mise run test:integration` and the e2e tests run locally.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. If the default stack is running
then, it holds the ports, and the agent asks the owner before stopping it.
Before running them, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/country-etags-names` | `feat: country etags and GetCountryNames` | public-api minor and Go module |
| 2 | `feat/country-writes` | `feat: add country write APIs` | public-api minor and Go module |

PR 1 is read-only: the etag on every `Country`, and `GetCountryNames` with
`own`. Everything a write sends back, or a test checks after one, exists
and is tested before any write does. PR 2 adds the five writes. Both are
additive, so a release cut between them is harmless.

## Findings from planning

These were checked against the code. (1) and (2) fill in details the spec
leaves open. (3) corrects a slip in the spec. (4) contradicts the spec's
"every check uses existing indexes", and the owner decided it (see
[Owner decisions](#owner-decisions)).

1. **The etag package has no form for a row without legal time.**
   `internal/etag` encodes a legal start (or "unbounded") and a version.
   Encoding a country as `Encode(nil, version)` would make it
   indistinguishable from an address row that's unbounded below. So the
   package gains `EncodeVersion(version)` and `DecodeVersion(token)`, with
   the same `v1.` prefix and length, and a third flag byte value meaning "no
   legal time". `Decode` rejects that flag, and `DecodeVersion` rejects the
   other two. An address etag sent to `CorrectCountry` is then
   `InvalidArgument`, not a misleading `Aborted`.
2. **`Address.country` is a `Country` too.** `internal/addressrow` builds
   it, for the reader's `GetAddressesById` and the writer's responses. So
   the etag goes there as well (`c.system_updated_at` in `Columns`), which
   makes acceptance criterion 9's "every `Country` read carries an etag"
   true without exceptions. The country of an address's administrative area
   (`arc`) is only used for its ID, so it needs nothing.
3. **`GetCountryNames` returns no `Country`.** The spec says
   `GetCountries`, `GetCountriesByName` "and `GetCountryNames`" return the
   etag, but `GetCountryNamesResponse` holds only `CountryName`s, which have
   no etag field. `GetCountryNames` carries no etag, and PR 2's docs commit
   corrects the spec's sentence.
4. **No index covers `country_id` on the address tables.**
   `address_attributes` has indexes on `address_id` and the formatted
   address, and `address_attributes_history` on its two IDs. Neither has
   one on `country_id`. `DeleteCountry`'s reference checks therefore scan
   both tables:
   - when the country is in use, a scan stops after its first 11 matches, so
     the refusal is quick;
   - when nothing refers to it (the case that succeeds), both checks read
     every row, and the database's own `ON DELETE RESTRICT` check scans
     `address_attributes` a third time.
   `administrative_areas` is covered by
   `idx_administrative_areas_country_id_administrative_area_id`. Not
   measured: no loaded database was running while planning.
5. **"Adopting" a row writes nothing.** When a name of the country already
   normalizes to the new name, it already counts as the country's own,
   because `own` is computed. Adopting is just "don't insert".
6. **Writes need a lock even without an etag.** `RemoveCountryName` checks
   that the row isn't the country's own, and a concurrent rename could make
   it so between the check and the delete. So every write locks the
   country's row (`SELECT … FOR UPDATE`) first, not only when an etag is
   sent. Callers see no difference, apart from writes to one country being
   serialized.
7. **The writer's transaction helper returns an `*Address`.**
   `AddressServer.write` in `services/database-writer/addresses.go` is typed
   for addresses. PR 2 makes it a generic package function,
   `inTx[T any](…)`, used by both, without changing the address writes'
   behaviour or log lines.
8. **The mesh needs its own validation.** It has no protovalidate, so the
   writer checks the code pattern, name lengths, UUIDs and the mask itself,
   as the reader's `GetAdministrativeAreas` does for `country_id`.
9. **Authorization needs no change.** `admin_services` is empty by default
   and lists whole services, so the new methods are allowed to any
   authenticated caller, as the spec decides. `authz_test.rego` doesn't
   change.
10. **Gateway tests cover new RPCs automatically.** `TestPublicRPCs`
    (`services/gateway/handlers_test.go`) walks every method of
    `AddressesService` and requires each mesh message to mirror its public
    one field for field. `TestAddressWritesWithoutWriter` and
    `TestAddressWritesForwardTraceparent` are table-driven, so PR 2 adds
    rows.
11. **The fixtures fit the criteria as written.** `ZZ` "Testland" has the
    names "Testland" and "Republic of Testland"
    (`database/fixtures/synthetic.sql`), area `ZZ-FX`, and the fixture
    addresses.

## PR 1: etags and names on reads (`feat/country-etags-names`)

**1.1 Etag package** (`feat: version-only etags for rows without legal time`):
`EncodeVersion` and `DecodeVersion` in `internal/etag`, as in finding 1.
Unit tests: round trip, microsecond precision, and each package function
rejecting the other's tokens.

**1.2 Protos, reader and gateway** (`feat: country etags and GetCountryNames`),
one commit:

- Public and mesh `Country` gain `string etag = 4`, with the spec's
  comment. `CountryName`, `GetCountryNamesRequest`/`Response`, and
  `rpc GetCountryNames` on `AddressesService` (public) and
  `AddressesReadService` (mesh), as in the spec. Validation: `country_id`
  required, UUID.
- Reader, `services/database-reader/countries.go`: `GetCountries` and
  `GetCountriesByName` also select `c.system_updated_at`, and `scanCountry`
  sets `Etag: etag.EncodeVersion(…)`. `GetCountryNames` checks the UUID
  (`InvalidArgument`), looks up the country (`NotFound`), and selects its
  names with
  `core.search_normalize(cn.name) = core.search_normalize(c.name) AS own`.
- `internal/addressrow`: `Columns` adds `c.system_updated_at`, and `Scan`
  sets the address's country etag (finding 2).
- Gateway, `services/gateway/countries.go`: `mapCountry` copies the etag;
  a `GetCountryNames` handler and `mapCountryName`.
- `mise run generate`.

**1.3 Tests** (`test: country etags and names`). Acceptance criterion 9:

- Reader integration tests: `GetCountryNames` for `ZZ` returns both names,
  "Testland" with `own` true and "Republic of Testland" with `own` false.
  A non-UUID is `InvalidArgument`, an unknown country `NotFound`.
- `GetCountries`, `GetCountriesByName` and an address's `country` carry the
  same etag for `ZZ`, which decodes with `DecodeVersion` to its
  `system_updated_at`. An `UPDATE` of `ZZ` in the test changes it.
- A country whose own name isn't listed has `own` false on every row.
- The gateway handler tests pass, with `TestPublicRPCs` covering the new
  RPC.

**1.4 Docs** (`docs: country etags and names`): `api/proto/public/README.md`
lists `GetCountryNames` and mentions `Country.etag`.

**Checks:**
- `mise run check`, and `buf format --diff --exit-code` in `api/`.
- Generated-code freshness.
- `buf breaking` passes without `!`.
- `mise run test:integration` passes with no existing test changed, except
  as below.
- e2e in its own compose project (see [Environment](#environment)) passes.

*Amended in PR 1:* `TestReverseLookupPlacement`
(`services/gateway/address_party_test.go`) lists `AddressesService`'s reads
on purpose, so it gains `GetCountryNames`.

## PR 2: the writes (`feat/country-writes`)

**2.1 Protos** (`feat: country write messages`): `CountryFields` and the
five request and response pairs, and the five RPCs on `AddressesService`
(public) and `AddressesWriteService` (mesh), as in the spec. Validation:
`code` matches `^[A-Z]{2}$`; a country name 1 to 100 characters and a
listed name 1 to 200; UUIDs; `update_mask` required. The public `Country`
comment on `code` says writes require two capital letters, though rows a
loader stored may not. `mise run generate`.

**2.2 Writer refactor** (`refactor: share the writer's transaction helper`):
`inTx[T any]` as in finding 7. The address integration tests pass
unchanged.

**2.3 Writer** (`feat: country writes in the database writer`):
`services/database-writer/countries.go`, the five handlers on
`AddressServer`, each in `inTx`:

- **Shared:** `checkCountryFields` (finding 8); `lockCountry(tx, publicID)`
  locks the row and returns its ID and `system_updated_at` (`NotFound`
  when absent); `checkCountryEtag(version, token)` (`InvalidArgument` if it
  doesn't decode, `Aborted` if it differs); `normalizesEmpty(tx, name)` by
  `SELECT core.search_normalize($1) = ''`; `nameOwner(tx, name)` returns
  the ID and code of the country a name already finds, if any;
  `readCountry(tx, id)` returns the `Country` as the reader builds it.
- **Errors:** `23505` on `idx_countries_code` or
  `idx_country_names_normalized` is `AlreadyExists`, for races the
  explicit checks miss. The rest is `inTx`'s mapping.
- **CreateCountry:** validate; empty normalized name is `InvalidArgument`;
  `nameOwner` found is `AlreadyExists` naming its code; insert the country
  (a code in use: `AlreadyExists` naming it), then its own name.
- **CorrectCountry:** validate the mask (`code` and `name` only, each set
  when named); lock; check the etag; for `name`: the empty check, then
  `nameOwner`, which is `AlreadyExists` when it's another country and
  means "adopt" when it's this one (finding 5); `UPDATE` the masked
  columns and `trace_id`; insert the own name unless adopted.
- **DeleteCountry:** lock; check the etag; three reference queries, each
  `LIMIT 11`: areas by code, address attribute rows by address
  `public_id` (voided or not), and history rows by address `public_id`.
  Any found is `FailedPrecondition`, naming up to 10 of each and "and
  more". Then `DELETE`; names go by cascade.
- **AddCountryName:** lock the country; the empty check; `nameOwner`
  found is `AlreadyExists` naming its code; insert.
- **RemoveCountryName:** find the name and its country (`NotFound`); lock
  the country; recheck the row (a concurrent remove: `NotFound`); own
  name is `FailedPrecondition`; `DELETE`.

**2.4 Writer integration tests** (`test: country writes`), in
`services/database-writer/countries_integration_test.go`. Acceptance
criteria 1–8 as the spec words them, plus:

- Criterion 4: an address in `ZZ` read with `GetAddressesById`'s query
  after the code correction shows the new code.
- Criterion 6: the history case creates a country and an address in it,
  then corrects the address to `ZZ`, so only a history row refers to the
  new country. A country with more than 10 referring addresses names 10
  and "and more".
- An address etag sent to `CorrectCountry` is `InvalidArgument`
  (finding 1).
- A removal blocked by a concurrent rename: two transactions, the rename
  first, and the removal of the name that became own fails
  (finding 6).

**2.5 Gateway** (`feat: country writes through the gateway`): the five
handlers in `services/gateway/countries.go`, `Unavailable` without the
writer, forwarding `traceparent`, mapping `CountryFields` and the
responses; rows in `TestAddressWritesWithoutWriter` and
`TestAddressWritesForwardTraceparent`. Acceptance criterion 10.

**2.6 e2e and docs** (`docs: country writes`):

- `test/e2e/smoke_test.go`, criterion 11: create a country with a code not
  in the fixtures, add a name and remove it, rename it, find it by the old
  and new names with `GetCountriesByName`, and delete it. It deletes what
  it creates, so repeated runs don't collide.
- `api/proto/public/README.md`: the five RPCs, and the "Writes" line that
  reference data has only system-time verbs.
- `docs/architecture.md`: the writer also writes countries.
- `docs/archive/countries-and-administrative-areas/spec.md`: the "Out of
  scope" line on API writes points to `docs/archive/country-writes/spec.md`.
- `docs/archive/country-writes/spec.md`: the `GetCountryNames` etag sentence
  (finding 3), and the schema line: no change, but a successful delete
  scans the address tables (decision 1).
- The PR description gives the time of a successful delete against the
  largest database available locally (decision 1).
- The PR description lists the writer grants from the spec.

**Checks:** as PR 1, plus `npm pack ./sdk/js` exports `CountryFields`,
`CountryName` and the new request and response messages.

*Amended in PR 2:* new RPCs don't build until the writer and gateway
implement them, so the refactor (2.2) comes first, and the protos, writer
and gateway (2.1, 2.3, 2.5) are one commit, `feat: add country write APIs`,
with the gateway test rows. The gateway's test filler gives fields named
`code` the value `ZZ`, to pass the code pattern. The writer tests also
check that a removal waits for a rename's lock.

## Final verification (before reporting the feature done)

Check against `main` after PR 2 merges, and list the evidence in PR 2's
description:
- Acceptance criteria 1–11, each mapped to the test that covers it.
- `openapi.yaml` has the six new paths.
- `buf breaking` against the last release passes without `!`.
- The feature folder moves to `docs/archive/country-writes/` in a
  follow-up `docs:` PR.

## Owner decisions

1. **Deleting a country scans the address tables** (finding 4).
   **Decided** on 2026-12-06: accept the scans, with no indexes and no
   migration. `DeleteCountry` is a rare admin fix, a refusal stays quick,
   and the full scan only happens for a country with no addresses, where
   the database's own `RESTRICT` check scans anyway. PR 2 times a
   successful delete against the largest database available locally and
   puts the time in its description. If it's too slow for the admin
   frontend, indexes on `address_attributes(country_id)` and
   `address_attributes_history(country_id)` follow as their own spec
   change.

## Risks

| Risk | Mitigation |
|---|---|
| A rename and a name write race, and two countries end up claiming one normalized name. | The unique index on the normalized name makes that impossible; the writer maps the violation to `AlreadyExists`. |
| A concurrent rename makes a name own between `RemoveCountryName`'s check and its delete. | Every write locks the country row first (finding 6), with a test. |
| A deleted country leaves history rows pointing nowhere. | The history check, tested by criterion 6. |
| A deployment's writer role lacks the new grants, and writes fail with `Internal`. | PR 2 lists the grants. The writer logs the permission error with its SQLSTATE. |
| A slow successful delete on a large deployment. | Accepted (decision 1). PR 2 measures it, and indexes are the fallback. |
| #143 adds the country to the formatted address, and code or name corrections leave stored formatted addresses stale. | Out of scope here; the spec notes it, and whichever spec merges second handles it. |

## Out of scope for this plan (per spec)

Writes to administrative areas; history, voiding and undeleting; batch
writes; a default policy restricting these writes to admins; checking codes
against ISO 3166-1; request IDs
([`../../request-ids/intent.md`](../../request-ids/intent.md)).

# Plan: countries and administrative areas: schema and reads

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `e84835c`, #106, and amended in #108 with the writer check and criterion 2) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-11-30 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Two PRs. PR 2 is branched from `main` **after PR 1
  has merged**, never from PR 1's branch. The agent never pushes to `main`.
  The owner merges each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`).
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit. If the departure changes the spec,
  the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks are run locally, and their
  output goes in the PR description.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`.
- **Atlas.** The agent edits only `database/schema/schema.pg.hcl`, then
  stops and follows the `atlas-migrations` skill: the owner reviews the HCL,
  runs `db:diff` and `db:validate`, and the agent reviews what was
  generated. Agents never run Atlas or write in `database/migrations`.
- **No reference rows.** No migration inserts countries, areas or names. The
  only rows added are the synthetic fixtures'.

## Environment

As in [`../address-writes/plan.md`](../address-writes/plan.md#environment):
Docker is available for `mise run test:integration`, and the e2e tests run in
their own compose project (`docker compose -p civil-os-e2e`) after checking
that nothing holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/country-area-schema` | `feat: unique country codes, area countries and country names in the schema` | Go module |
| 2 | `feat/country-area-reads` | `feat: read countries and administrative areas, and check an address's area country` | public-api minor and Go module |

PR 1 changes only the schema and the fixtures, and is where Atlas runs. PR 2
adds the protos, the reader, the gateway, the writer check and the docs. It needs
`administrative_areas.country_id` and `country_names`, so it waits for PR 1.

## Findings from planning

These were checked against the code. The owner agreed to finding 8 on
2026-11-30 (see [Owner decision](#owner-decision)). The others don't change
the spec.

1. **The normalized-name index needs no ordering work.**
   `core.search_normalize` already exists in an earlier migration, so the
   expression index on `country_names` can be generated in one pass. The
   skill's `depends_on` and two-pass rules apply only to a function created
   in the same diff.
2. **Two Atlas behaviours are unconfirmed:**
   - **Identity `start` on existing columns.** On an existing identity,
     Postgres's `SET START WITH` alone doesn't move the next value. A
     `RESTART` does. The owner reports that Atlas handles it. The generated
     SQL is checked in step 1.2. If it only sets the start, the plan stops
     and asks the owner.
   - **`NULLS NOT DISTINCT`.** The HCL is written with `nulls_distinct =
     false` on the index. If Atlas rejects that attribute, the fallback is
     two unique indexes, `(country_id, code)` and `(code) WHERE country_id
     IS NULL`. These enforce the same thing.
3. **An area's country needs its own join.** `AdministrativeArea.country_id`
   is the area's country, which needn't be the address's. So
   `internal/addressrow` gains a join to `core.countries` through
   `ar.country_id` (alias `arc`). `addressrow` is the one place an address's
   columns are selected. The reader and the writer both read through it,
   so both return the new field.
4. **The gateway tests cover new RPCs automatically.** `TestPublicRPCs`
   walks every `AddressesService` method, and requires each mesh message to
   mirror its public one field for field. `fixStrings` fills strings,
   including UUID fields and repeated strings.
5. **Reference reads follow `GetLandUses`.** That means one query, a map
   keyed by `public_id`, and `Internal` on database errors
   (`services/database-reader/land_uses.go`). The new queries name
   `core.` and `extensions.`, as `addressrow` does, so they don't depend on
   `search_path`.
6. **The reader's role needs `SELECT` on `core.country_names`** in
   deployments. Compose runs as `postgres`. PR 2's description lists the
   grant. The tables are new in PR 1, so nothing reads them before PR 2.
7. **Migration tests can start part-way.** `TestBathroomsRenameKeepsValues`
   (`database/migrations_integration_test.go`) applies migrations up to a
   marker with `testutil.ExecFiles`, inserts rows, then applies the rest.
   Acceptance criterion 1 uses the same pattern.
8. **Criterion 2's "or the next ID after any higher one" can't hold.**
   That clause dates from the dropped `setval` design. An identity `start`,
   even with a restart, sets a fixed next value, and Postgres never skips
   past rows inserted with `OVERRIDING SYSTEM VALUE`. If a database already
   held a country at 1000 or above, the first generated insert would fail
   on the primary key. In practice the rows loaders hold today are below
   1000 and 10000, which is the point of the ranges.

## PR 1: schema (`feat/country-area-schema`)

**1.1 HCL** (no commit yet). In `database/schema/schema.pg.hcl`:

- `countries`:
  - `start = 1000` in the `country_id` identity block;
  - `index "idx_countries_code" { unique = true, columns = [column.code] }`;
  - a `comment` naming `PR`, `GU`, `VI`, `AS` and `MP` as both countries
    and US areas, linking to the spec's "US territories have two forms".
- `administrative_areas`:
  - `start = 10000` in the identity block;
  - a `country_id` column, `bigint`, nullable;
  - `foreign_key "fk_country_id"` (`ON DELETE RESTRICT`);
  - `index "idx_administrative_areas_country_id"`;
  - `index "idx_administrative_areas_country_id_code"`, unique, on
    `(country_id, code)`, with `nulls_distinct = false`;
  - the same territories `comment`.
- A new `function "touch_system_updated_at"` in `core`, `PLpgSQL`, returning
  `trigger`: `NEW.system_updated_at = now(); RETURN NEW;`. It goes beside the
  existing functions.
- Three `trigger` blocks, `touch_countries_system_updated_at`,
  `touch_administrative_areas_system_updated_at` and
  `touch_country_names_system_updated_at`, each `before { update = true }`,
  `for = ROW`, with `execute { function = function.touch_system_updated_at
  }`. They go beside the `record_*_history` triggers, in their style. The
  trigger names the function, so Atlas orders the function first. That's
  unlike an index `expr`, so no `depends_on` is needed.
- A new `table "country_names"` after `administrative_areas`, in the style
  of the tables around it:
  - `country_name_id bigint`, identity `GENERATED ALWAYS`, as the primary
    key, with the default start (loaders don't assign these IDs);
  - `public_id uuid NOT NULL` with default `gen_random_uuid()`, and
    `index "idx_country_names_public_id"`, unique, as on every other table;
  - `name varchar(200) NOT NULL`. It needs no unique index of its own,
    since the normalized-name index below already rejects a repeated name;
  - `system_updated_at timestamptz NOT NULL` with default `now()`, as on
    `countries`. There is no history table, as for `countries`;
  - `country_id bigint NOT NULL`, with `foreign_key` (`ON DELETE CASCADE`)
    and an index;
  - `trace_id varchar(32) NOT NULL`;
  - `index "idx_country_names_normalized"`, unique, with
    `on { expr = "core.search_normalize(name)" }`, and a comment linking to
    the spec.

`mise run check` passes. Then **stop** and give the owner what the skill's
step 2 lists: the diff, the expected SQL statement by statement, finding 2's
two uncertainties, and the operational effects. The unique indexes fail on
duplicate codes in an existing database. Otherwise the tables are small, so
the locks are brief.

**1.2 Generate and review.** After the owner approves:
1. The owner runs `! mise run db:diff` and `! mise run db:validate`.
2. The agent reads the new migration and `atlas.sum`, and compares them with
   the expected SQL. It checks especially that the identity starts take
   effect on existing sequences (finding 2).
3. The agent runs `scripts/check-migrations-size.sh database/migrations`.

**1.3 Fixtures and tests**, one commit with the HCL and the generated files
(`feat: unique country codes, area countries and country names in the schema`):

- `database/fixtures/synthetic.sql`:
  - the `ZZ-FX` insert sets `country_id` from `ZZ` by code;
  - `country_names` gets "Testland" and "Republic of Testland" for `ZZ`,
    with `public_id`s `pg_temp.fid('82000000', 1)` and `(…, 2)`, and the
    header's prefix list gains `82000000 country names`.
- `internal/testutil/fixtures.go`: `CountryNamePrefix = "82000000"`.
- `database/migrations_integration_test.go`, covering criteria 1–4 and
  7's IDs:
  - **`TestCountryAreaMigrationKeepsRows`**: apply migrations up to the new
    one, then insert two countries and two areas with fixed IDs under 1000
    and 10000. Apply the rest, then check every row, ID and `public_id` is
    unchanged, no rows were added, and the areas' `country_id` is null.
  - **`TestCountryAreaIdentityStarts`**: after all migrations, an insert
    without an ID takes 1000 for countries and 10000 for areas (criterion 2
    as amended, finding 8).
  - **`TestCountryAreaUniqueness`**: a second country with an existing
    code is rejected. So is a second area with the same code in the same
    country, or with no country. The same code in two countries is
    allowed. Two `country_names` that normalize alike ("Testland",
    "TESTLAND!") are rejected.
  - **`TestFixturesLoad`** (existing): also checks `ZZ` is 1000 and `ZZ-FX`
    is 10000 with `ZZ`'s `country_id`.
  - **`TestReferenceRowsTouchSystemUpdatedAt`** (criterion 10): insert a
    country, an area and a name in one transaction. In a later one, update
    each row's `name` without setting `system_updated_at`, and check the
    value moved forward.
- The tests look rows up by `public_id` (`CountryPrefix`,
  `AdministrativeAreaPrefix`, `CountryNamePrefix`).

**Checks:**
- `mise run check`;
- `mise run test:integration`;
- the compose stack, through `dev/migrate.sh` in the e2e project;
- the owner's `db:validate` output in the PR description;
- criterion 8: the owner runs `db:diff` again, and it generates nothing.

## PR 2: reads (`feat/country-area-reads`)

**2.1 Protos** (`feat: country and administrative area read messages`). In
both the public and mesh `addresses.proto`:
- `AdministrativeArea.country_id = 4`;
- `GetCountries`, `GetAdministrativeAreas` and `GetCountriesByName`, with
  their messages, comments and protovalidate rules exactly as in the spec's
  [Read APIs](spec.md#read-apis);
- the RPCs on `AddressesService` and `AddressesReadService`, each
  `NO_SIDE_EFFECTS`.

Then `buf format -w`, `buf lint` and `mise run generate`. So that this commit
builds, the reader's `APIServer` and the gateway's `AddressServer` embed the
generated `Unimplemented` handlers, as PR 2 of the address writes did. 2.2
and 2.3 remove the embeds.

**2.2 Reader** (`feat: read countries and administrative areas in the database reader`):
- **`internal/addressrow`:** `Columns` gains `arc.public_id::text`, and
  `Joins` gains `LEFT JOIN core.countries arc ON arc.country_id =
  ar.country_id`. `Scan` sets `AdministrativeArea.CountryId`, empty when
  null (finding 3).
- **New `services/database-reader/countries.go`:**
  - `GetCountries`: `SELECT public_id::text, code, name FROM
    core.countries`, as a map keyed by `public_id`.
  - `GetAdministrativeAreas`:
    - resolve `country_id` with `SELECT country_id FROM core.countries
      WHERE public_id = $1::uuid`, returning `NotFound` if there's no row,
      and `InvalidArgument` if `country_id` is empty or malformed (the
      mesh has no protovalidate);
    - select the areas `WHERE country_id = $1`, each with that
      `country_id`.
  - `GetCountriesByName`: one query, for every name:

    ```sql
    SELECT n.input, c.public_id::text, c.code, c.name
    FROM unnest($1::text[]) AS n(input)
    JOIN core.country_names cn
      ON core.search_normalize(cn.name) = core.search_normalize(n.input)
    JOIN core.countries c ON c.country_id = cn.country_id
    ```

    The result is a map keyed by `n.input` as sent. The unique
    normalized-name index makes each input match at most once.
- Remove the reader's `Unimplemented` embed.

**2.3 Gateway** (`feat: read countries and administrative areas through the gateway`):
- `services/gateway/addresses.go`:
  - `mapAddress` copies `AdministrativeArea.CountryId`;
  - three handlers forward to `dbReaderClient` and map the results with a
    shared `mapCountry`.
- Remove the gateway's `Unimplemented` embed.
- `TestReverseLookupPlacement`
  (`services/gateway/address_party_test.go`) checks that
  `AddressesService`'s reads are only `GetAddressesById`. It is updated to
  list the three new reads too.

**2.4 Tests** (`test: read countries and administrative areas`). Reader
integration tests on `tu.FixtureDatabase`, covering criteria 5 and 6:
- **`TestGetCountries`**: includes `ZZ` with its `public_id`, code and name.
- **`TestGetAdministrativeAreas`**:
  - `ZZ` returns only `ZZ-FX`, with `ZZ`'s `country_id`;
  - a country inserted in the test with no areas returns an empty map;
  - an unknown UUID is `NotFound`;
  - an empty or malformed `country_id` is `InvalidArgument`;
  - an area inserted with no country is returned for no country.
- **`TestGetCountriesByName`**: "Testland" and "republic of testland!" find
  `ZZ`, keyed as sent, and "Atlantis" is absent.
- **`TestAddressAreaCountry`**: `GetAddressesById` for a fixture address
  returns `AdministrativeArea.country_id` equal to `ZZ`'s `public_id`.

The gateway's `TestPublicRPCs` and `TestPublicRPCValidation` cover the three
RPCs and their rules. `TestPublicRPCValidation` gets cases for:
- a missing `country_id`;
- no names, 101 names, an empty name, a 201-character name, and a
  duplicate name.

**2.5 Writer check** (`feat: check that an address's area belongs to its country`),
per the spec's [Writer check](spec.md#writer-check), covering criterion 9:
- **`services/database-writer/addresses.go`:**
  - `attrRow`'s loaded attributes (`loadAttrs`) and `applyFields` also carry
    the area's `country_id`. The area lookup becomes `SELECT
    administrative_area_id, code, country_id FROM core.administrative_areas
    WHERE public_id = $1::uuid`.
  - A new `checkAreaCountry(ctx, tx, a)` runs after `applyFields`, on
    `CreateAddress` always, and on `CorrectAddress` and `ChangeAddress`
    (including a reopening change) when the mask names `country_id` or
    `administrative_area_id`.
  - If the area has a country and the row's `country_id` differs or is
    null, the write fails with `InvalidArgument`. The message is built from
    one query for the two codes, such as `administrative_area_id <uuid>
    (PR) belongs to US, not PR`, or `…, not no country`.
- **Tests:** `services/database-writer/addresses_area_country_integration_test.go`.
  The test inserts a second country and an area with no country, letting
  the database generate their IDs. It covers every case of criterion 9. Rejected writes leave
  the rows and history unchanged, as the other writer tests check.
- `docs/archive/address-writes/spec.md`'s errors table already names the case
  (#108). `api/proto/public/README.md`'s "Writes" section gets one line.

**2.6 e2e and docs** (`docs: country and administrative area reads`):
- `test/e2e/smoke_test.go`: a subtest that calls the three reads through
  the gateway. It finds `ZZ` with `GetCountries` and `ZZ-FX` with
  `GetAdministrativeAreas`, and checks `GetCountriesByName` with "Testland".
  It runs in the e2e compose project, whose database holds only fixtures.
- `api/proto/public/README.md`: the addresses row lists the three reads.

**Checks:**
- `mise run check`;
- `buf format --diff --exit-code`;
- generated-code freshness;
- `buf breaking` against `main`, which should pass, so no `!`;
- `mise run test:integration`;
- e2e in its own compose project;
- `npm pack ./sdk/js`, checking the new schemas are exported.

The PR description lists the reader's `SELECT` grant on
`core.country_names` (finding 6).

## Final verification

Before the feature is reported done, each acceptance criterion is mapped to
its test in PR 2's description:

| Criterion | Test |
|---|---|
| 1–4, 10 | PR 1's migration tests |
| 5–6 | PR 2's reader tests and gateway tests |
| 9 | PR 2's writer check tests (step 2.5) |
| 7 | `TestFixturesLoad`, plus every suite and e2e |
| 8 | The owner's second `db:diff` |

## Owner decision

**Finding 8**, agreed by the owner on 2026-11-30. Acceptance criterion 2
now reads: "After migrating, a country or area inserted without an ID takes
1000 or 10000." The spec amendment (#108) makes the change, so step 1.3
doesn't need to. Loaders' own fixed IDs stay below those numbers, as the
spec's "What loaders do" already says.

## Risks

- **Identity `start` on existing sequences** (finding 2). If Atlas only
  emits `SET START`, `ZZ` would take ID 1 in a fresh database, and
  `TestFixturesLoad` fails in step 1.3. The plan stops for the owner rather
  than working around a generated file.
- **Duplicate codes in a deployed database** fail the migration at its
  unique indexes. They are fixed by hand before migrating. A quick query per
  deployment before release finds them:
  `SELECT code, count(*) FROM core.countries GROUP BY 1 HAVING count(*) > 1`,
  and the same for areas.
- **Loaders and the new column.** Until a loader sets
  `administrative_areas.country_id`, `GetAdministrativeAreas` returns no
  areas from a deployed database. That is expected, and is the loaders'
  work, outside this repo.

## Out of scope (per spec)

- Loading countries, areas or names in any migration.
- Making `administrative_areas.country_id` `NOT NULL`.
- Looking up areas by name, and writes to countries, areas or names.
- The database constraint that an address's area belongs to its country
  ([`../../address-area-country-constraint/intent.md`](../../address-area-country-constraint/intent.md),
  #109).

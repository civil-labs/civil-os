# Plan: enforce in the database that an address's area belongs to its country

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `bcf9c68`, #131), which implements [`intent.md`](intent.md) (#109) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-02 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **One PR**, `feat/address-area-country-constraint`, branched from `main`,
  titled `feat!: enforce in the database that an address's area belongs to
  its country`. It changes the schema, the writer, tests and docs. No public
  API file changes, so `buf breaking` is skipped and only the main package
  is released.
- **The breaking note.** The squash commit ends with a `BREAKING CHANGE:`
  footer, as #126's did, so release-please puts it in the changelog. Its
  text is in [The breaking note](#the-breaking-note). The PR body carries
  it too, for the owner to paste when merging.
- **Atlas** follows the `atlas-migrations` skill: the agent edits only the
  HCL and stops for review. The owner runs `mise run db:diff` and
  `mise run db:validate`. The generated migration is not edited (spec,
  Decisions). The agent never writes in `database/migrations`.
- **Commits** end with the `Co-Authored-By` line, and the PR body with the
  Claude Code line.

## Findings from planning

These were checked against the code. None changes the spec.

1. **Test migrations run as one transaction per file.**
   `testutil.ExecFiles` sends each file with the simple protocol, which
   Postgres runs as one implicit transaction, and `dev/migrate.sh` uses
   `--single-transaction`. So a migration that fails on a blocking row
   leaves the test database as it was, as Atlas does in production.
2. **One writer test makes a mismatched row with SQL.** The end of
   `TestAddressAreaCountry` (`services/database-writer/addresses_area_country_integration_test.go`)
   updates address 1's `country_id` to `YY` directly, then shows the
   writer can still correct its other fields. The foreign key now rejects
   that update. The case goes, and the update becomes a check that SQL
   can't make the mismatch (criterion 1). The writer check still runs only
   when a write names `country_id` or `administrative_area_id`. That no
   longer matters, because no stored row can mismatch.
3. **Areas with no country, in tests.** Five places insert one:
   - `TestAddressAreaCountry` in the writer (the `NC` area);
   - `TestGetAdministrativeAreas` in the reader (`NC` again, which only
     shows that an area with no country belongs to no country's list);
   - `TestCountryAreaMigrationKeepsRows`, `TestCountryAreaIdentityStarts`
     and `TestCountryAreaUniqueness` in `database/countries_areas_integration_test.go`.

   No fixture, other test or e2e step does. Every fixture address has
   country `ZZ` and area `ZZ-FX`, which match.
4. **The migration-split helper.** `migrated(t, before)` in
   `database/countries_areas_integration_test.go` finds the migration that
   creates `country_names`, applies everything before it, and returns the
   rest. `TestCountryAreaMigrationKeepsRows` applies all of the rest, which
   now includes this spec's migration. The helper is generalised to split
   at any migration containing a marker string, and returns the files
   between two markers, so that test can stop before the new migration.
   The marker for the new one is `"fk_country_id_administrative_area_id"`,
   which no other migration contains.
5. **The writer's error mapping is written out twice.** `AddressServer.write`
   and `UpdateParcel` each map `pgCheckViolation` to `InvalidArgument`
   inline. Both move to one function, so the new foreign-key case is added
   once and can be unit tested without a database (spec, Tests).
6. **No architecture change.** `docs/architecture.md` doesn't describe the
   address tables' foreign keys.

## Steps

**1. HCL** (no commit yet). In `database/schema/schema.pg.hcl`, as the
spec's [Schema](spec.md#schema) section says:
- `administrative_areas`: `country_id` to `null = false`, dropping its
  "Nullable until …" comment. `idx_administrative_areas_country_id` gives
  way to `idx_administrative_areas_country_id_administrative_area_id`. The
  comment on `idx_administrative_areas_country_id_code` drops the part about
  areas with no country.
- `address_attributes`: `check "chk_address_attributes_area_needs_country"`
  and `foreign_key "fk_country_id_administrative_area_id"`, with
  `deferrable = INITIALLY_IMMEDIATE`, after the two existing foreign keys.

`mise run check` passes. Then **stop** and give the owner what the skill's
step 2 lists. Call out, in particular:
- the expected SQL, which is the spec's [Expected migration](spec.md#expected-migration);
- `deferrable`, which no block in the file uses yet, and how it should come
  out: `DEFERRABLE` or `DEFERRABLE INITIALLY IMMEDIATE`, not `INITIALLY
  DEFERRED`;
- the order: the unique index has to come before the foreign key;
- the locks: `address_attributes` is read in full under `ACCESS EXCLUSIVE`,
  so address reads and writes wait (spec, [Locks](spec.md#locks)).

**2. Migration.** After approval, the owner runs `! mise run db:diff` and
`! mise run db:validate`. The agent reads the generated file and checks:
- every statement in it matches the expected SQL, and nothing else is in it;
- the index is created before the foreign key;
- the foreign key is deferrable and initially immediate.

Then it runs `scripts/check-migrations-size.sh database/migrations`.

- **If the order is wrong,** `db:validate` fails. Split into two passes as
  the skill describes: first the `administrative_areas` changes, then the
  `address_attributes` constraints, each with its own `db:diff`.
- **If `deferrable` comes out wrong or can't be expressed,** stop and ask
  the owner (spec, Schema).

**3. Writer.** In `services/database-writer`:
- **A new `errors.go`** with `const pgForeignKeyViolation = "23503"`, and
  `pgCheckViolation` moved there from `parcels.go`. It also gets
  `constraintError(err error) *connect.Error`. That returns
  `InvalidArgument` with the existing message, `value rejected by database
  constraint %q`, for any check violation, and for a foreign-key violation
  whose `ConstraintName` is `fk_country_id_administrative_area_id`. For
  anything else it returns nil. `AddressServer.write` and `UpdateParcel`
  call it in place of their inline mapping, which leaves parcels
  behaving as before.
- **`checkAreaCountry`:** the join on the area's country becomes a left
  join. When the area has no country, the check returns `InvalidArgument`:
  `administrative_area_id <public_id> (<code>) has no country`. The rest of
  the function is unchanged. The comment drops "An area with no country
  passes …", says the database enforces the same rule
  (`docs/archive/address-area-country-constraint/spec.md`, step 5), and notes the check
  stays to give the friendly error first.
- The comment on `write` lists the foreign-key case.

**4. Tests.**
- **`errors_test.go`** (unit, criterion 5), table-driven over
  `constraintError`:
  - a check violation → `InvalidArgument`, naming the constraint;
  - `23503` on `fk_country_id_administrative_area_id` → `InvalidArgument`;
  - `23503` on `fk_address_id` → nil (stays `Internal`);
  - `23505` → nil;
  - a `*connect.Error` → nil;
  - a non-Postgres error → nil;
  - a check violation wrapped with `fmt.Errorf("…: %w", …)` → `InvalidArgument`.
- **`TestAddressAreaCountry`** (writer, criteria 1 and 5):
  - the `NC` area: the test first runs `ALTER TABLE
    core.administrative_areas ALTER COLUMN country_id DROP NOT NULL` on its
    own fixture database, which each test gets afresh. Then creating with
    `NC` is rejected, naming `(NC) has no country`, where it used to pass;
  - finding 2's change: the direct `UPDATE` to `YY` fails with a
    foreign-key violation on `fk_country_id_administrative_area_id`, and
    the "corrected in its other fields" case goes.
- **`TestGetAdministrativeAreas`** (reader): the `NC` area goes, since it
  can't exist. `YY` still checks a country with no areas.
- **`database/countries_areas_integration_test.go`:**
  - finding 4's helper;
  - `TestCountryAreaMigrationKeepsRows` stops before the new migration;
  - `TestCountryAreaIdentityStarts` gives its area the country it has just
    inserted;
  - `TestCountryAreaUniqueness` loses the `N1` rows and the "a second N1
    with no country" case.
- **A new file, `database/area_country_constraint_integration_test.go`:**
  - **`TestAreaCountryMigrationBlocks`** (criterion 6). One subtest per
    blocking row, each on its own database migrated to just before the new
    migration, with a country `AA`, a country `BB`, an area `A1` in `AA`,
    and an address:
    1. an area with no country;
    2. an address row with area `A1` and no country;
    3. a current address row in `BB` with area `A1`;
    4. a past address row (a closed `legal_valid_range`) in `BB` with area
       `A1`, behind a matching current row.

    Each subtest:
    - runs the spec's three queries and checks the row is listed;
    - applies the new migration and expects an error;
    - checks the schema is unchanged: `administrative_areas.country_id` is
      still nullable, and neither constraint is in `pg_constraint`;
    - fixes the row;
    - checks the migration now applies.
  - **`TestAreaCountryConstraints`** (criteria 1 to 4), over a fully
    migrated empty database with `AA`, `BB`, `A1` in `AA` and an address:
    - an insert of an address row in `BB` with `A1` fails on
      `fk_country_id_administrative_area_id`, and so does an update of a
      good row to `BB`;
    - a row with `A1` and no country fails on
      `chk_address_attributes_area_needs_country`;
    - rows with `AA` and no area, and with neither, insert;
    - an area with no country fails with a not-null violation, on insert
      and on update;
    - with the key deferred (`SET CONSTRAINTS
      fk_country_id_administrative_area_id DEFERRED`), moving `A1` and its
      address to `BB` in one transaction commits. Moving the area alone
      fails at `COMMIT`.

**5. Docs.**
- In [`../countries-and-administrative-areas/spec.md`](../countries-and-administrative-areas/spec.md#writer-check),
  the Writer check's first bullet becomes: "**No area:** passes. **An area
  with no country:** fails with `InvalidArgument`, such as
  `administrative_area_id … (NC) has no country`. Once
  `administrative_areas.country_id` is `NOT NULL`, no such area can exist."
  The "A write that names neither field isn't checked …" sentence adds
  that the database rejects a mismatched row anyway, so none is stored,
  with a link to this spec. Its status line gets an "Amended on …" note,
  like the earlier amendments (criterion 8).
- **The folder moves to `docs/archive/address-area-country-constraint/`
  in this PR,** since it's the feature's last planned PR. Every new path
  the PR writes points there: the HCL and writer comments, the countries
  spec's link and the breaking note. Links into the folder are fixed as in
  #130.

**6. Checks:**
- `mise run check`.
- `mise run test:integration`.
- e2e in its own compose project, which leaves any default stack's
  database alone:
  - `docker compose -p civil-os-e2e up --build --wait`;
  - `go test -tags e2e ./test/e2e/...`;
  - `docker compose -p civil-os-e2e down -v`.

**7. Commit and PR.** One commit with everything:
- the HCL;
- the generated migration and `atlas.sum`;
- the writer changes;
- the tests;
- the docs.

The PR body says the owner generated the migration and ran `db:validate`,
with its output, and carries the breaking note.

## The breaking note

```
BREAKING CHANGE: The database now requires every administrative area to
have a country, and an address's area to belong to the address's country.
Before a database takes this release, its loaders must set country_id on
every administrative area and fix any address row that breaks the rule.
The queries in docs/archive/address-area-country-constraint/spec.md
("Before a deployment migrates") list every such row. A database with any left fails
to migrate and is unchanged. The migration reads all of
core.address_attributes while holding a lock, so address reads and writes
wait for it: migrate at a quiet time.
```

## Departures during implementation

| Date | Where | Departure | Why |
|---|---|---|---|
| 2026-12-02 | Step 1 | `deferrable = INITIALLY_IMMEDIATE`, not `deferrable = true`. | Atlas rejects `true`: the attribute takes `INITIALLY_IMMEDIATE` or `INITIALLY_DEFERRED`. The generated SQL is `DEFERRABLE`, as the spec asks. |
| 2026-12-02 | Step 2 | The migration drops `idx_administrative_areas_country_id` before `SET NOT NULL`, not after. | Atlas's order. It has no effect: the unique index still comes before the foreign key, and `db:validate` passed. |
| 2026-12-02 | Step 3 | `checkAreaCountry` also matches an area with no country when the row has no country either. | Its `country_id IS DISTINCT FROM $2` is false for two nulls, so that case passed. The spec says any area with no country fails. |
| 2026-12-02 | Step 4 | `TestAreaCountryMigrationBlocks` also checks the SQLSTATE each blocking row fails with, and `TestAddressAreaCountry` adds the case of an area with no country on a row with no country. | So each case fails for the reason it tests, and the step 3 fix is covered. |

## Final verification

| Criterion | Check |
|---|---|
| 1 | `TestAreaCountryConstraints`, plus the writer's direct `UPDATE` in `TestAddressAreaCountry` |
| 2 | `TestAreaCountryConstraints` |
| 3 | `TestAreaCountryConstraints` |
| 4 | `TestAreaCountryConstraints`, deferred case |
| 5 | `TestAddressAreaCountry` and `errors_test.go` |
| 6 | `TestAreaCountryMigrationBlocks` |
| 7 | Step 2, and the `db:validate` output in the PR |
| 8 | Step 5 |
| 9 | Step 6 |

## Risks

- **Atlas orders the index after the foreign key.** `db:validate` catches
  it, and step 2 splits the migration.
- **`deferrable` in Atlas's HCL** hasn't been used in this repo. If it
  generates the wrong form, the owner decides (step 2).
- **The lock on deploy.** Address reads and writes wait while the
  migration reads `address_attributes`. The breaking note says to migrate
  at a quiet time.
- **A deployment that isn't ready.** The migration fails and changes
  nothing, but the release's other migrations after it can't apply until
  the data is fixed. The breaking note says so up front.

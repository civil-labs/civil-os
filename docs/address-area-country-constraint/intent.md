# Intent: enforce in the database that an address's area belongs to its country

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-11-30 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Follows** | [`../archive/countries-and-administrative-areas/spec.md`](../archive/countries-and-administrative-areas/spec.md) |

## Problem

`core.address_attributes` has two independent foreign keys, `country_id` and
`administrative_area_id`. Nothing ties them together, so a row can name
country `CA` with the area `FL`. A row can also mix the two forms of a US
territory: country `PR` with the US area `PR`. The countries and
administrative areas spec forbids that
([US territories have two forms](../archive/countries-and-administrative-areas/spec.md#us-territories-have-two-forms)).

The countries and administrative areas spec adds a check to the writer
([Writer check](../archive/countries-and-administrative-areas/spec.md#writer-check)).
That check leaves three gaps:

- **Loaders skip it.** Loaders write `address_attributes` directly, not
  through the API, so nothing checks their rows.
- **Areas without a country pass.** `administrative_areas.country_id` is
  nullable. Until a loader sets it, the check can't tell which country an
  area belongs to, so it lets any country through.
- **Existing rows aren't checked.** A row written before the check, or by a
  loader, can already mismatch. The writer checks only the fields a write
  sets.

## Proposed outcome

1. **Every administrative area has a country.**
   `administrative_areas.country_id` becomes `NOT NULL`.
2. **The database rejects a mismatched address row.** A composite foreign key
   from `address_attributes (country_id, administrative_area_id)` to
   `administrative_areas (country_id, administrative_area_id)` means an
   address's area must belong to its country. Postgres's default `MATCH
   SIMPLE` skips the check when either column is null, so an address with no
   country or no area is still allowed.
3. **The writer check no longer lets a null country through.** Today an
   area whose `country_id` is null passes the writer check
   ([Writer check](../archive/countries-and-administrative-areas/spec.md#writer-check)).
   This change removes that exception, so the writer rejects such an area
   with `InvalidArgument`, as it does a mismatch. Once
   `administrative_areas.country_id` is `NOT NULL`, such an area can't
   exist. The writer still says so in its own words, rather than surfacing
   a database error, and the countries spec's Writer check section is
   updated to match.
4. **Existing data is checked, not assumed.** Before the constraint is
   validated, a query lists the rows that would break it, and they are fixed.
5. **The history tables are left alone.** History records what was stored,
   mismatches included.

## Affected users and systems

- **Loaders:** must set `country_id` on every administrative area, and write
  matching pairs on addresses, before a database takes this migration.
- **Deployed databases:** areas loaded before loaders set their country, and
  any mismatched address rows, block the migration until they are fixed.
- **The writer:** its check loses the null-country exception (outcome 3),
  and stays as the friendly error ahead of the constraint. The constraint
  itself would surface as an unexpected database error.

## Constraints

- **Order of rollout.** Loaders must have set every area's country and
  fixed mismatched addresses in a database before that database migrates.
  The migration must fail clearly, without a partial change, if they
  haven't.
- **Large tables.** `address_attributes` can be large. Adding the foreign key
  shouldn't hold a long lock: `NOT VALID` first, then `VALIDATE CONSTRAINT`.
- **Migrations follow the Atlas rules** (the `atlas-migrations` skill). The
  owner runs Atlas.

## Success criteria

- An `address_attributes` row whose area belongs to another country can't be
  inserted or updated, whether by the writer, a loader or SQL.
- An administrative area can't be inserted without a country.
- The writer rejects an area with no country with `InvalidArgument`, and
  the countries spec no longer describes that exception.
- A deployed database that meets the rollout conditions migrates without a
  long lock on `address_attributes`. One that doesn't fails with a message
  naming the rows to fix.
- The fixtures, integration tests and e2e tests pass.

## Open questions (carry into spec)

- **Whether Atlas can do it.** Can Atlas express a `NOT VALID` foreign key
  and a separate `VALIDATE`, or must validation be a hand-written migration?
- **The referenced key.** The composite key needs a unique index on
  `administrative_areas (country_id, administrative_area_id)`. That's
  trivially unique, but must exist. Should it replace the index on
  `country_id`?
- **Writer errors.** Should the writer map the new foreign-key violation to
  `InvalidArgument`, as a safety net behind its own check?
- **Addresses with an area but no country.** `MATCH SIMPLE` allows them.
  Should they be forbidden too, with `MATCH FULL` or a check constraint?
- **When.** Tie this to a release once known loaders set area countries, or
  leave it to each deployment to decide when to migrate?

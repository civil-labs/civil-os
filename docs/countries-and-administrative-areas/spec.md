# Spec: pre-load countries and US administrative areas, and read them

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-11-30 |
| **Status** | Draft. The owner confirmed every decision below on 2026-11-30. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) (#83) |

This spec covers three things:
- which rows the schema pre-loads into `core.countries` and
  `core.administrative_areas`, with their IDs and names;
- how a country is found by the names addresses use;
- the read APIs that list countries and administrative areas and look
  countries up by name.

The order of the work goes in `plan.md`.

**Departure from the intent.** The intent rules out public API changes. The
owner has since added read APIs to this feature (see [Read APIs](#read-apis)).
They are additive. The other constraints stand.

## Background

- Both tables have a generated identity ID, a `public_id`, a `code` and a
  `name`, and no unique index on `code`. `core.address_attributes` references
  both. Neither table has a history twin.
- The migrations insert nothing into either table. The synthetic fixtures
  insert `ZZ` "Testland" and `ZZ-FX` "Fixture Province" through the identity
  columns, so both take ID 1. A database loaded with real rows that use fixed
  IDs can collide with them.
- Deployed databases already hold countries and US administrative areas
  under one numbering, inserted with fixed IDs that left the identity
  sequences where they were:
  - **countries 1–194**: the sovereign states, in alphabetical order of
    their common English short name ("Russia", "South Korea", "Czechia").
    `US` is 185.
  - **administrative areas 1–59**: the 50 states in alphabetical order of
    name (1–50), then `AS`, `GU`, `MP`, `PR`, `VI` (51–55), then `DC`, `AA`,
    `AE`, `AP` (56–59).

  Loaders may refer to these IDs directly, so this spec adopts that numbering.
- `AddressesService` returns `Country` and `AdministrativeArea` inside an
  `Address`, each with `id`, `code` and `name`. There is no way to list
  them, so a client can't offer a choice of country or state, or find the
  `id` to send on a write.

## Decisions

| Question (intent) | Decision |
|---|---|
| Fixed IDs or lookup by code | **Fixed IDs**, keeping the numbering deployed databases hold: countries 1–194 and areas 1–59 (listed in the [appendix](#appendix-fixed-ids)). New rows take the next fixed IDs. Countries 1–999 and areas 1–9999 are **reserved** for reference rows the migrations insert. The identity sequences restart at 1000 and 10000, so a generated ID never lands in a reserved range. Code that can should still resolve by `code`. |
| How Atlas carries the data | **Atlas `data` blocks** in the schema source, in `UPSERT` mode, so `db:diff` generates the `INSERT`s and `UPDATE`s like any other change (see [Reference data in the schema](#reference-data-in-the-schema)). Adding or renaming a country later is a change to a row in the HCL. A small hand-written migration does the two things a data block can't (see [Migrations](#migrations)). |
| Where alternative names live | **A table, `core.country_names`**: one row per name, with its source, and unique on the normalized name across all countries. An array column couldn't enforce that a name finds only one country. |
| Which alternative names | Where they differ from `name`, the ISO short name and the ISO official name; former ISO short names of codes still assigned (listed below); and an ASCII spelling of every name with accents. Other names seen in real addresses are added later, one migration at a time. |
| Puerto Rico and the other territories | **Both forms are allowed, and each resolves as written.** See [US territories have two forms](#us-territories-have-two-forms). |
| Unique `code` | **`countries.code` is unique.** Administrative areas get a **`country_id`** column, `NOT NULL` and referencing `countries`, and `(country_id, code)` is unique, so a later Canadian `ON` can't clash with anything in the US. |
| The fixtures' IDs | **Generated**, so they land at 1000 and 10000 after the restart and never take a reserved ID. The fixtures already look up their rows by code. `ZZ-FX` gets the `country_id` of `ZZ`. |
| Where the reads live | **`AddressesService`**, since `Country` and `AdministrativeArea` are messages in `civil.public.addresses.v1`. The mesh RPCs go on `AddressesReadService`. |

## The rows

### Countries

All 249 ISO 3166-1 alpha-2 entries, as published in Debian `iso-codes` 4.16
(`iso_3166-1.json`). The reference-data file names the source and version in a
comment.

- **1–194** are the sovereign states, with the codes and names in the
  [appendix](#countries-1194).
- **195–249** are the other 55 entries, in order of code: dependent
  territories such as `HK`, `PR`, `BM`, `KY` and `CW`, plus `CI` Côte
  d'Ivoire and `PS` Palestine. Each `name` is the ISO short name, uninverted
  to match the style of 1–194, such as "British Virgin Islands" for "Virgin
  Islands, British". They are listed in the [appendix](#countries-195249).

Kosovo (`XK`) is a user-assigned code, not an ISO 3166-1 entry, and is out
of scope. A later country takes the next free ID below 1000.

### Administrative areas

The 59 US areas in the [appendix](#administrative-areas-159), all with
`country_id` 185 (`US`). Codes and names are the USPS state abbreviations
and names, except that 55 is "U.S. Virgin Islands". A later area, in any
country, takes the next free ID below 10000.

### Country names

`core.country_names`:

| Column | Type | |
|---|---|---|
| `name` | `varchar(200)` | primary key |
| `country_id` | `bigint` | `NOT NULL`, references `countries`, `ON DELETE CASCADE`, indexed |
| `source` | `varchar(20)` | `NOT NULL`, one of `name`, `iso_short`, `iso_official`, `iso_former`, `ascii` |
| `trace_id` | `varchar(32)` | `NOT NULL` |

The name is the primary key, so its `data` block rows need no ID. A unique
index on `core.search_normalize(name)` means a normalized name finds
at most one country. Every country has one row with source `name`, equal to
its `countries.name`, so a lookup needs only this table:

```sql
SELECT country_id FROM core.country_names
WHERE core.search_normalize(name) = core.search_normalize($1)
```

The other sources add a row only where its normalized name differs from
every row already there:

- `iso_short`, `iso_official`: from the same `iso-codes` file. Examples are
  "Russian Federation", "Korea, Republic of", "Taiwan, Province of China",
  "Czech Republic" and "Hong Kong Special Administrative Region of China".
- `iso_former`: former ISO short names of codes still assigned: `SZ`
  Swaziland, `MK` Macedonia, the former Yugoslav Republic of, and `CV` Cape
  Verde.
- `ascii`: every name above with its accents removed, such as "Cote
  d'Ivoire", "Curacao", "Reunion" and "Turkiye".

That comes to about 450 rows. If a name normalized to the same string for
two countries, the list would be wrong, and the unique index would make the
migration fail. The lists above have no such name.

## US territories have two forms

Puerto Rico (`PR`), Guam (`GU`), the U.S. Virgin Islands (`VI`), American
Samoa (`AS`) and the Northern Mariana Islands (`MP`) are each both a country
and a US administrative area, and both are standard:

- **As a country.** ISO 3166-1 gives each its own code, and lists built from
  it offer them as countries. These include CLDR, many international forms,
  and UN M49. The United States Minor Outlying Islands (`UM`) are a country
  only.
- **As a US area.** USPS treats them as domestic: `San Juan PR 00901`, with
  the territory as the state, a US ZIP code, and no country line. ISO
  3166-2:US also lists them as US subdivisions (`US-PR`, …).

civil-os allows both forms, and **resolves each address as written**:

- An address whose country is "Puerto Rico" gets country `PR` and no area.
- An address in the US with state `PR` gets country `US` and area `PR`.
- Nothing rewrites one form into the other. `country_names` holds "Puerto
  Rico" for country `PR` only.

So one place can be stored either way. Anything that selects, counts,
groups, deduplicates or validates addresses in a territory must accept both:
country `PR`, or country `US` with area `PR`. The same goes for `GU`, `VI`,
`AS` and `MP`. To keep that in front of later work:

- the schema's comments on `countries` and `administrative_areas` say so;
- `CLAUDE.md`'s "Known mistakes" lists it, with a link here.

## Schema

Changes to `database/schema/schema.pg.hcl`:

- `countries`: a unique index on `code`.
- `administrative_areas`: `country_id`, referencing `countries`
  (`ON DELETE RESTRICT`), with an index. It then becomes `NOT NULL`, with a
  unique index on `(country_id, code)` (see [Migrations](#migrations) for
  the two steps).
- `country_names`, as above.
- A comment on `countries` and on `administrative_areas` naming the five
  territories that appear in both tables, with a link to
  [US territories have two forms](#us-territories-have-two-forms).

The writer doesn't change. Addresses read back as before, except that more
of them now resolve to a country or an area.

## Reference data in the schema

The rows go at the end of `database/schema/schema.pg.hcl`, under their own
header, as one Atlas `data` block per table. That's about 760 rows in all:

```hcl
##############################
### Reference Data
##############################

# Countries: ISO 3166-1, from Debian iso-codes 4.16 (iso_3166-1.json).
# IDs 1-999 are reserved for these rows (docs/countries-and-administrative-areas/spec.md).
data {
  table = table.countries
  rows = [
    { country_id = 1, code = "AF", name = "Afghanistan", trace_id = "00000000000000000000000000000000" },
    # ...
    { country_id = 185, code = "US", name = "United States", trace_id = "00000000000000000000000000000000" },
    # ...
  ]
}

# US administrative areas: USPS state abbreviations. IDs 1-9999 are reserved.
data {
  table = table.administrative_areas
  rows = [
    { administrative_area_id = 1, country_id = 185, code = "AL", name = "Alabama", trace_id = "00000000000000000000000000000000" },
    # ...
  ]
}

data {
  table = table.country_names
  rows = [
    { name = "Afghanistan", country_id = 1, source = "name", trace_id = "00000000000000000000000000000000" },
    # ...
  ]
}
```

`database/atlas.hcl` turns on data management for every table:

```hcl
env "local" {
  # ...
  data {
    mode         = UPSERT
    preserve_ids = true
  }
}
```

- **`UPSERT`** inserts missing rows and updates declared rows that differ,
  matched by primary key. It never deletes, and tables without a `data`
  block are left alone. So:
  - rows a database adds itself, such as the fixtures' `ZZ`, stay;
  - reserved rows take this spec's names, so every environment ends up the
    same;
  - areas 1–59 get `country_id` 185 as an update, which is the backfill.
- **`preserve_ids`** keeps the fixed IDs. Atlas writes them with `OVERRIDING
  SYSTEM VALUE`, since both ID columns are `GENERATED ALWAYS`.
- Data blocks are an Atlas Pro feature. Only the owner runs Atlas, under
  their licence. CI and the local tooling only apply the generated SQL.

When the plan's PR first runs `db:diff`, check that the generated migration
contains the rows, after the tables they need, with `countries` before the
rows that reference it. Atlas's documentation doesn't say.

## Migrations

Three versioned migrations, in this order, in one PR:

1. **Guard**, hand-written (see [The guard migration](#the-guard-migration)).
   It checks that reserved IDs hold the codes this spec gives them, and moves
   the identity sequences past the reserved ranges.
2. **Schema and data, first pass** (generated by `db:diff`):
   `country_names`, the unique index on `countries.code`,
   `administrative_areas.country_id` as a nullable column with its foreign
   key and index, and then the rows from the `data` blocks.
3. **Schema, second pass** (generated by `db:diff`):
   `administrative_areas.country_id` becomes `NOT NULL`, with the unique
   index on `(country_id, code)`. This fails if any area is still without a
   country.

`db:validate` runs once over all three. The fixtures change in the same PR:
the `ZZ-FX` insert sets `country_id` from `ZZ`.

### The guard migration

A `data` block can't do two jobs the change needs, so one hand-written
migration does them, before the generated ones. It runs once, when a
database first migrates to this version.

**Why it checks the existing rows.** `UPSERT` matches rows by primary key
and makes them match the block. If a reserved ID already holds a different
country, the upsert doesn't fail. It rewrites the row's code and name, and
every address that pointed at the old country now points at the new one,
with nothing in the output to say so. The compose stack shows the case
today: the fixtures took ID 1 for `ZZ`, and the upsert would turn Testland
into Afghanistan. So before any row is written, the guard compares what's
there with this spec:

- each existing row with a reserved ID must have the code the spec gives
  that ID;
- each code the spec lists must not already exist under another ID. (The
  unique index on `code` would also stop that, but with a less useful
  error.)

Any mismatch raises an exception naming every bad row, such as `ID 1 holds
ZZ, where the reference rows have AF at ID 1`, and the migration's
transaction rolls back, so nothing changes. A local database that fails is recreated. A deployed database that
fails needs its rows looked at by hand before it can migrate, since only a
person can tell which addresses meant which country.

**Why it moves the sequences.** Inserting a row with an explicit ID, as the
upsert does for every reference row, doesn't advance the identity sequence.
Without the guard, the next row inserted without an ID, such as the
fixtures' `ZZ`, would be given ID 1 and fail on the primary key. Changing
the identity's `start` in the HCL wouldn't help: on a sequence that already
exists, `SET START` doesn't change the next value. So the guard sets each
sequence so that the next generated ID is 1000 for countries and 10000 for
areas, or one past the highest existing ID if that is higher. It never moves
a sequence backwards.

**What it looks like.** The PR drafts the SQL, and the owner creates the
file with `atlas migrate new` before running `db:diff`, so it sorts first.
Agents never write in `database/migrations`. In outline:

```sql
DO $$
DECLARE
  bad text;
BEGIN
  WITH expected(id, code) AS (VALUES (1, 'AF'), (2, 'AL'), /* ... */ (249, 'YT'))
  SELECT string_agg(format('ID %s holds %s, where the reference rows have %s at ID %s',
                           c.country_id, c.code, e.code, e.id), '; ')
  INTO bad
  FROM core.countries c
  JOIN expected e ON (c.country_id = e.id) <> (c.code = e.code)
                 AND (c.country_id = e.id OR c.code = e.code);
  IF bad IS NOT NULL THEN
    RAISE EXCEPTION 'countries don''t match the reference rows: %', bad;
  END IF;

  -- The same for core.administrative_areas, by (id, code), for areas 1-59.
END $$;

SELECT setval(pg_get_serial_sequence('core.countries', 'country_id'),
              GREATEST(999, (SELECT coalesce(max(country_id), 0) FROM core.countries)));
SELECT setval(pg_get_serial_sequence('core.administrative_areas', 'administrative_area_id'),
              GREATEST(9999, (SELECT coalesce(max(administrative_area_id), 0) FROM core.administrative_areas)));
```

The `expected` lists repeat the IDs and codes from the `data` blocks: 249
country pairs and 59 area pairs. They are copied once, from the appendix,
and never change afterwards, because the guard only matters for databases
migrating from before this version. Later changes to the reference rows
don't touch it.

**On a fresh database** both tables are empty, the check finds nothing, and
the sequences move to 1000 and 10000. **On a deployed database** that
holds the 194 countries and 59 areas under this numbering, the check passes
and the sequences move past them.

**Later changes** to the reference rows are edits to the `data` blocks,
followed by `db:diff`. Rows are never removed by the upsert. To retire a
listed row, a later spec has to decide what happens to the addresses that
point at it.

**For loaders.** Once migration 3 has run, inserting an administrative area
without a `country_id` fails. A loader that inserted these reference rows
itself should stop doing so, since the schema now provides them. A loader
must run against a database only after the database has migrated. The fixed
IDs don't change, so loaders that use them keep working.

## Read APIs

Three RPCs on the public `AddressesService`, each `NO_SIDE_EFFECTS`, and on
the mesh `AddressesReadService`. They follow the existing reference-data
reads (`GetLandUses`, `GetImprovementTypes`): unpaginated, and keyed by ID.
Each response has a bound:
- countries: 249 today;
- areas: one country's at a time;
- name lookups: 100 names at most.

These are the public messages, with the comments and rules the protos will
carry:

```proto
service AddressesService {
  // ... the existing address reads and writes ...

  // Lists every country. Unpaginated: the list is ISO 3166-1 (249 entries)
  // plus any a database adds itself.
  rpc GetCountries(GetCountriesRequest) returns (GetCountriesResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }

  // Lists one country's administrative areas. Unpaginated: no country has
  // more than a few hundred. `INVALID_ARGUMENT` without a `country_id`, and
  // `NOT_FOUND` when it names no country.
  rpc GetAdministrativeAreas(GetAdministrativeAreasRequest) returns (GetAdministrativeAreasResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }

  // Finds countries by the names addresses use: the country's name, its ISO
  // short and official names, former ISO names, and spellings without
  // accents. Case, punctuation and spacing don't matter.
  rpc GetCountriesByName(GetCountriesByNameRequest) returns (GetCountriesByNameResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }
}

// Existing message; unchanged.
message Country {
  // The ISO 3166-1 alpha-2 code, in upper case, such as "US" or "HK".
  // The same in every database.
  string code = 1;
  // The country's English short name, such as "United States" or
  // "Hong Kong". Not the ISO formal name.
  string name = 2;
  // The country's UUID, to send as an address's `country_id` on a write, or
  // as `GetAdministrativeAreasRequest.country_id`. Each database generates
  // its own, so match countries across databases by `code`, not `id`.
  string id = 3;
}

// Existing message; gains `country_id`.
message AdministrativeArea {
  // Up to 10 characters. For the US, the USPS state abbreviation, such as
  // "FL", "DC", "PR" or "AE". Unique within its country, not across
  // countries.
  string code = 1;
  // Such as "Florida", "District of Columbia" or "Armed Forces Europe".
  string name = 2;
  // The administrative area's UUID, to send as an address's
  // `administrative_area_id` on a write.
  string id = 3;
  // The UUID of the country it belongs to: the `id` of a `Country`.
  string country_id = 4;
}

message GetCountriesRequest {}

message GetCountriesResponse {
  // Every country, keyed by its `id`. Map order means nothing: sort by
  // `name` or `code` to display.
  map<string, Country> countries = 1;
}

message GetAdministrativeAreasRequest {
  // The country whose areas to return.
  string country_id = 1 [
    (buf.validate.field).required = true,
    (buf.validate.field).string.uuid = true
  ];
}

message GetAdministrativeAreasResponse {
  // The country's administrative areas, keyed by each area's own `id` (the
  // `AdministrativeArea.id`, not the `country_id` sent). Every area carries
  // the requested `country_id`. Empty when the country has none, which today
  // is every country but the US.
  map<string, AdministrativeArea> administrative_areas = 1;
}

message GetCountriesByNameRequest {
  // 1 to 100 unique names to look up, as written in addresses.
  repeated string names = 1 [(buf.validate.field).repeated = {
    min_items: 1
    max_items: 100
    unique: true
    items: {
      string: {min_len: 1, max_len: 200}
    }
  }];
}

message GetCountriesByNameResponse {
  // Each name that found a country, exactly as sent (same case, accents
  // and spacing), to that country. A name that found nothing is absent, so
  // the names sent but missing from the keys are the ones to report or fix.
  // Several names can find the same country.
  map<string, Country> countries = 1;
}
```

### Example responses

In Connect's JSON form. The UUIDs are placeholders: each database generates
its own.

**`GetCountries {}`** returns every country: 249 in a migrated database, and
250 with the fixtures, which add `ZZ`.

```json
{
  "countries": {
    "0b4e…": { "id": "0b4e…", "code": "US", "name": "United States" },
    "7c1a…": { "id": "7c1a…", "code": "HK", "name": "Hong Kong" },
    "a93f…": { "id": "a93f…", "code": "PR", "name": "Puerto Rico" }
  }
}
```

(246 more.)

**`GetAdministrativeAreas { country_id: "0b4e…" }`** (the US) returns the 59
US areas, each with the US's `id` as `countryId`:

```json
{
  "administrativeAreas": {
    "5d20…": { "id": "5d20…", "code": "FL", "name": "Florida", "countryId": "0b4e…" },
    "e817…": { "id": "e817…", "code": "PR", "name": "Puerto Rico", "countryId": "0b4e…" },
    "41c9…": { "id": "41c9…", "code": "AE", "name": "Armed Forces Europe", "countryId": "0b4e…" }
  }
}
```

(56 more.)

With Hong Kong's `id` it returns `{}`, since no areas are listed outside the
US. The country `PR` returns `{}` too: Puerto Rico's area form belongs to the
US ([US territories have two forms](#us-territories-have-two-forms)).

**`GetCountriesByName { names: ["Russian Federation", "curacao", "Curaçao",
"Korea Republic Of", "US", "Atlantis"] }`**:

```json
{
  "countries": {
    "Russian Federation": { "id": "…", "code": "RU", "name": "Russia" },
    "curacao": { "id": "…", "code": "CW", "name": "Curaçao" },
    "Curaçao": { "id": "…", "code": "CW", "name": "Curaçao" },
    "Korea Republic Of": { "id": "…", "code": "KR", "name": "South Korea" }
  }
}
```

- "Russian Federation" is RU's ISO short name. The result carries the
  country's own `name`, "Russia".
- "curacao" and "Curaçao" are different strings, so each is a key, and both
  map to `CW`.
- "Korea Republic Of" matches "Korea, Republic of", since case and
  punctuation are ignored.
- "US" is a code, not a listed name, so it is absent, as is "Atlantis".

### Errors

| Request | Code |
|---|---|
| `GetAdministrativeAreas` without `country_id`, or with one that isn't a UUID | `INVALID_ARGUMENT` |
| `GetAdministrativeAreas` with a UUID that names no country | `NOT_FOUND` |
| `GetCountriesByName` with no names, more than 100, an empty name, a name over 200 characters, or the same string twice | `INVALID_ARGUMENT` |
| `GetCountriesByName` with names that match nothing | Not an error: those names are absent from the map. |

### Notes

- **`GetAdministrativeAreas` takes a required country and isn't paginated.**
  - *Why the country is required:* worldwide, ISO 3166-2 has about 5,000
    subdivisions, which is too many for one unpaginated response. Per
    country, it is at most 221 (`GB`, counting every level). A client
    always picks or resolves an area within a known country.
  - *Why no pagination:* the bound is enough. Paging would make a client
    loop for what is nearly always one page.
  - *Why decide now:* adding pagination or a required filter to the call
    later would break clients.
- **`GetCountriesByName`** matches through `country_names`, with the query
  in [Country names](#country-names). An ISO code, such as "US", matches
  only if it is also a listed name. To look up codes, use `GetCountries`.
- **Validation** is the protovalidate rules above, on the public messages.
  The mesh messages mirror them without rules.
- **Reads return every row**, including those a database adds itself (such
  as the fixtures' `ZZ`), since none is voided or time-bound.
- The README's services table lists the three RPCs.

The reader serves them from `core.countries`, `core.administrative_areas` and
`core.country_names`, which needs `SELECT` on `country_names` in each
deployment. The gateway forwards them like the other reads, and its handler
tests cover them.

## Out of scope

- Administrative areas outside the US.
- Looking up administrative areas by name, and alternative area names.
- Checking, in the writer, that an address's administrative area belongs to
  its country.
- Other names seen in real addresses, beyond the lists above.
- Writes to countries, areas or names.

## Acceptance criteria

1. A freshly migrated database holds 249 countries and 59 areas, with the
   IDs, codes and names in the appendix, and `country_id` 185 on every area.
2. Migrating a database that already holds countries 1–194 and areas 1–59
   adds the 55 missing countries and the names. It keeps every existing
   `public_id`, and duplicates nothing.
3. Migrating a database where a reserved ID holds a different code fails,
   and changes nothing.
4. After migrating, a row inserted without an ID takes 1000 (countries) or
   10000 (areas) or above.
5. The unique indexes reject a second country with an existing code, and a
   second area with an existing code in the same country.
6. Each of these finds the listed country through `country_names`,
   case-insensitively and ignoring punctuation: "Hong Kong", "Puerto Rico",
   "Bermuda", "Cayman Islands", "Curaçao" and "Curacao", "Czech Republic",
   "Russian Federation", "Korea, Republic of", "Taiwan, Province of China"
   and "Cote d'Ivoire".
7. No two countries share a normalized name.
8. `GetCountries` returns every country, with `id`, `code` and `name`.
   `GetAdministrativeAreas` with `US`'s ID returns the 59 US areas, each
   with its `country_id`. With `ZZ`'s ID it returns only `ZZ-FX`. With a
   country that has no areas, it returns an empty map. A missing
   `country_id` is `InvalidArgument`, and an unknown one is `NotFound`.
9. `GetCountriesByName` with "Russian Federation", "curacao", "Puerto Rico"
   and "Atlantis" returns `RU`, `CW` and `PR`, keyed by those names as sent,
   and leaves "Atlantis" out. An empty list, more than 100 names, or a
   duplicate name is `InvalidArgument`.
10. The fixtures load: `ZZ` and `ZZ-FX` take IDs 1000 and 10000, and the
    integration and e2e tests pass. The e2e test calls the three reads
    through the gateway.
11. Running `db:diff` again after the PR's migrations generates nothing, so
    the schema files and the migrations agree. The owner runs this check,
    since only they run Atlas.

Criteria 1–7 are integration tests against migrated databases. Criteria 2
and 3 start from a database that holds countries 1–194 and areas 1–59 (or a
broken copy of them) before the migrations above run. Criteria 8 and 9 are
reader integration tests, plus gateway handler tests.

## Appendix: fixed IDs

### Countries 1–194

| ID | Code | Name | ID | Code | Name | ID | Code | Name |
|---|---|---|---|---|---|---|---|---|
| 1 | `AF` | Afghanistan | 66 | `GR` | Greece | 131 | `PK` | Pakistan |
| 2 | `AL` | Albania | 67 | `GD` | Grenada | 132 | `PW` | Palau |
| 3 | `DZ` | Algeria | 68 | `GT` | Guatemala | 133 | `PA` | Panama |
| 4 | `AD` | Andorra | 69 | `GN` | Guinea | 134 | `PG` | Papua New Guinea |
| 5 | `AO` | Angola | 70 | `GW` | Guinea-Bissau | 135 | `PY` | Paraguay |
| 6 | `AG` | Antigua and Barbuda | 71 | `GY` | Guyana | 136 | `PE` | Peru |
| 7 | `AR` | Argentina | 72 | `HT` | Haiti | 137 | `PH` | Philippines |
| 8 | `AM` | Armenia | 73 | `HN` | Honduras | 138 | `PL` | Poland |
| 9 | `AU` | Australia | 74 | `HU` | Hungary | 139 | `PT` | Portugal |
| 10 | `AT` | Austria | 75 | `IS` | Iceland | 140 | `QA` | Qatar |
| 11 | `AZ` | Azerbaijan | 76 | `IN` | India | 141 | `RO` | Romania |
| 12 | `BS` | Bahamas | 77 | `ID` | Indonesia | 142 | `RU` | Russia |
| 13 | `BH` | Bahrain | 78 | `IR` | Iran | 143 | `RW` | Rwanda |
| 14 | `BD` | Bangladesh | 79 | `IQ` | Iraq | 144 | `KN` | Saint Kitts and Nevis |
| 15 | `BB` | Barbados | 80 | `IE` | Ireland | 145 | `LC` | Saint Lucia |
| 16 | `BY` | Belarus | 81 | `IL` | Israel | 146 | `VC` | Saint Vincent and the Grenadines |
| 17 | `BE` | Belgium | 82 | `IT` | Italy | 147 | `WS` | Samoa |
| 18 | `BZ` | Belize | 83 | `JM` | Jamaica | 148 | `SM` | San Marino |
| 19 | `BJ` | Benin | 84 | `JP` | Japan | 149 | `ST` | Sao Tome and Principe |
| 20 | `BT` | Bhutan | 85 | `JO` | Jordan | 150 | `SA` | Saudi Arabia |
| 21 | `BO` | Bolivia | 86 | `KZ` | Kazakhstan | 151 | `SN` | Senegal |
| 22 | `BA` | Bosnia and Herzegovina | 87 | `KE` | Kenya | 152 | `RS` | Serbia |
| 23 | `BW` | Botswana | 88 | `KI` | Kiribati | 153 | `SC` | Seychelles |
| 24 | `BR` | Brazil | 89 | `KP` | North Korea | 154 | `SL` | Sierra Leone |
| 25 | `BN` | Brunei | 90 | `KR` | South Korea | 155 | `SG` | Singapore |
| 26 | `BG` | Bulgaria | 91 | `KW` | Kuwait | 156 | `SK` | Slovakia |
| 27 | `BF` | Burkina Faso | 92 | `KG` | Kyrgyzstan | 157 | `SI` | Slovenia |
| 28 | `BI` | Burundi | 93 | `LA` | Laos | 158 | `SB` | Solomon Islands |
| 29 | `CV` | Cabo Verde | 94 | `LV` | Latvia | 159 | `SO` | Somalia |
| 30 | `KH` | Cambodia | 95 | `LB` | Lebanon | 160 | `ZA` | South Africa |
| 31 | `CM` | Cameroon | 96 | `LS` | Lesotho | 161 | `SS` | South Sudan |
| 32 | `CA` | Canada | 97 | `LR` | Liberia | 162 | `ES` | Spain |
| 33 | `CF` | Central African Republic | 98 | `LY` | Libya | 163 | `LK` | Sri Lanka |
| 34 | `TD` | Chad | 99 | `LI` | Liechtenstein | 164 | `SD` | Sudan |
| 35 | `CL` | Chile | 100 | `LT` | Lithuania | 165 | `SR` | Suriname |
| 36 | `CN` | China | 101 | `LU` | Luxembourg | 166 | `SE` | Sweden |
| 37 | `CO` | Colombia | 102 | `MG` | Madagascar | 167 | `CH` | Switzerland |
| 38 | `KM` | Comoros | 103 | `MW` | Malawi | 168 | `SY` | Syria |
| 39 | `CG` | Congo (Congo-Brazzaville) | 104 | `MY` | Malaysia | 169 | `TW` | Taiwan |
| 40 | `CD` | Congo (Democratic Republic) | 105 | `MV` | Maldives | 170 | `TJ` | Tajikistan |
| 41 | `CR` | Costa Rica | 106 | `ML` | Mali | 171 | `TZ` | Tanzania |
| 42 | `HR` | Croatia | 107 | `MT` | Malta | 172 | `TH` | Thailand |
| 43 | `CU` | Cuba | 108 | `MH` | Marshall Islands | 173 | `TL` | Timor-Leste |
| 44 | `CY` | Cyprus | 109 | `MR` | Mauritania | 174 | `TG` | Togo |
| 45 | `CZ` | Czechia | 110 | `MU` | Mauritius | 175 | `TO` | Tonga |
| 46 | `DK` | Denmark | 111 | `MX` | Mexico | 176 | `TT` | Trinidad and Tobago |
| 47 | `DJ` | Djibouti | 112 | `FM` | Micronesia | 177 | `TN` | Tunisia |
| 48 | `DM` | Dominica | 113 | `MD` | Moldova | 178 | `TR` | Turkey |
| 49 | `DO` | Dominican Republic | 114 | `MC` | Monaco | 179 | `TM` | Turkmenistan |
| 50 | `EC` | Ecuador | 115 | `MN` | Mongolia | 180 | `TV` | Tuvalu |
| 51 | `EG` | Egypt | 116 | `ME` | Montenegro | 181 | `UG` | Uganda |
| 52 | `SV` | El Salvador | 117 | `MA` | Morocco | 182 | `UA` | Ukraine |
| 53 | `GQ` | Equatorial Guinea | 118 | `MZ` | Mozambique | 183 | `AE` | United Arab Emirates |
| 54 | `ER` | Eritrea | 119 | `MM` | Myanmar | 184 | `GB` | United Kingdom |
| 55 | `EE` | Estonia | 120 | `NA` | Namibia | 185 | `US` | United States |
| 56 | `SZ` | Eswatini | 121 | `NR` | Nauru | 186 | `UY` | Uruguay |
| 57 | `ET` | Ethiopia | 122 | `NP` | Nepal | 187 | `UZ` | Uzbekistan |
| 58 | `FJ` | Fiji | 123 | `NL` | Netherlands | 188 | `VU` | Vanuatu |
| 59 | `FI` | Finland | 124 | `NZ` | New Zealand | 189 | `VA` | Vatican City |
| 60 | `FR` | France | 125 | `NI` | Nicaragua | 190 | `VE` | Venezuela |
| 61 | `GA` | Gabon | 126 | `NE` | Niger | 191 | `VN` | Vietnam |
| 62 | `GM` | Gambia | 127 | `NG` | Nigeria | 192 | `YE` | Yemen |
| 63 | `GE` | Georgia | 128 | `MK` | North Macedonia | 193 | `ZM` | Zambia |
| 64 | `DE` | Germany | 129 | `NO` | Norway | 194 | `ZW` | Zimbabwe |
| 65 | `GH` | Ghana | 130 | `OM` | Oman |  |  |  |

### Countries 195–249

| ID | Code | Name | ID | Code | Name | ID | Code | Name |
|---|---|---|---|---|---|---|---|---|
| 195 | `AI` | Anguilla | 214 | `GI` | Gibraltar | 233 | `PF` | French Polynesia |
| 196 | `AQ` | Antarctica | 215 | `GL` | Greenland | 234 | `PM` | Saint Pierre and Miquelon |
| 197 | `AS` | American Samoa | 216 | `GP` | Guadeloupe | 235 | `PN` | Pitcairn |
| 198 | `AW` | Aruba | 217 | `GS` | South Georgia and the South Sandwich Islands | 236 | `PR` | Puerto Rico |
| 199 | `AX` | Åland Islands | 218 | `GU` | Guam | 237 | `PS` | Palestine |
| 200 | `BL` | Saint Barthélemy | 219 | `HK` | Hong Kong | 238 | `RE` | Réunion |
| 201 | `BM` | Bermuda | 220 | `HM` | Heard Island and McDonald Islands | 239 | `SH` | Saint Helena, Ascension and Tristan da Cunha |
| 202 | `BQ` | Bonaire, Sint Eustatius and Saba | 221 | `IM` | Isle of Man | 240 | `SJ` | Svalbard and Jan Mayen |
| 203 | `BV` | Bouvet Island | 222 | `IO` | British Indian Ocean Territory | 241 | `SX` | Sint Maarten (Dutch part) |
| 204 | `CC` | Cocos (Keeling) Islands | 223 | `JE` | Jersey | 242 | `TC` | Turks and Caicos Islands |
| 205 | `CI` | Côte d'Ivoire | 224 | `KY` | Cayman Islands | 243 | `TF` | French Southern Territories |
| 206 | `CK` | Cook Islands | 225 | `MF` | Saint Martin (French part) | 244 | `TK` | Tokelau |
| 207 | `CW` | Curaçao | 226 | `MO` | Macao | 245 | `UM` | United States Minor Outlying Islands |
| 208 | `CX` | Christmas Island | 227 | `MP` | Northern Mariana Islands | 246 | `VG` | British Virgin Islands |
| 209 | `EH` | Western Sahara | 228 | `MQ` | Martinique | 247 | `VI` | U.S. Virgin Islands |
| 210 | `FK` | Falkland Islands | 229 | `MS` | Montserrat | 248 | `WF` | Wallis and Futuna |
| 211 | `FO` | Faroe Islands | 230 | `NC` | New Caledonia | 249 | `YT` | Mayotte |
| 212 | `GF` | French Guiana | 231 | `NF` | Norfolk Island |  |  |  |
| 213 | `GG` | Guernsey | 232 | `NU` | Niue |  |  |  |

### Administrative areas 1–59

All in country 185 (`US`).

| ID | Code | Name | ID | Code | Name | ID | Code | Name |
|---|---|---|---|---|---|---|---|---|
| 1 | `AL` | Alabama | 21 | `MA` | Massachusetts | 41 | `SD` | South Dakota |
| 2 | `AK` | Alaska | 22 | `MI` | Michigan | 42 | `TN` | Tennessee |
| 3 | `AZ` | Arizona | 23 | `MN` | Minnesota | 43 | `TX` | Texas |
| 4 | `AR` | Arkansas | 24 | `MS` | Mississippi | 44 | `UT` | Utah |
| 5 | `CA` | California | 25 | `MO` | Missouri | 45 | `VT` | Vermont |
| 6 | `CO` | Colorado | 26 | `MT` | Montana | 46 | `VA` | Virginia |
| 7 | `CT` | Connecticut | 27 | `NE` | Nebraska | 47 | `WA` | Washington |
| 8 | `DE` | Delaware | 28 | `NV` | Nevada | 48 | `WV` | West Virginia |
| 9 | `FL` | Florida | 29 | `NH` | New Hampshire | 49 | `WI` | Wisconsin |
| 10 | `GA` | Georgia | 30 | `NJ` | New Jersey | 50 | `WY` | Wyoming |
| 11 | `HI` | Hawaii | 31 | `NM` | New Mexico | 51 | `AS` | American Samoa |
| 12 | `ID` | Idaho | 32 | `NY` | New York | 52 | `GU` | Guam |
| 13 | `IL` | Illinois | 33 | `NC` | North Carolina | 53 | `MP` | Northern Mariana Islands |
| 14 | `IN` | Indiana | 34 | `ND` | North Dakota | 54 | `PR` | Puerto Rico |
| 15 | `IA` | Iowa | 35 | `OH` | Ohio | 55 | `VI` | U.S. Virgin Islands |
| 16 | `KS` | Kansas | 36 | `OK` | Oklahoma | 56 | `DC` | District of Columbia |
| 17 | `KY` | Kentucky | 37 | `OR` | Oregon | 57 | `AA` | Armed Forces Americas |
| 18 | `LA` | Louisiana | 38 | `PA` | Pennsylvania | 58 | `AE` | Armed Forces Europe |
| 19 | `ME` | Maine | 39 | `RI` | Rhode Island | 59 | `AP` | Armed Forces Pacific |
| 20 | `MD` | Maryland | 40 | `SC` | South Carolina |  |  |  |

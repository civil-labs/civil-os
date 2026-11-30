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
| Fixed IDs or lookup by code | **Fixed IDs**, keeping the numbering deployed databases hold: countries 1–194 and areas 1–59. New rows take the next fixed IDs. Countries 1–999 and areas 1–9999 are **reserved** for reference rows the schema declares. The identity columns `start` at 1000 and 10000, so a generated ID never lands in a reserved range. Code that can should still resolve by `code`. |
| How Atlas carries the data | **Atlas `data` blocks** in the schema, so `db:diff` generates the rows like any other change (see [Reference data in the schema](#reference-data-in-the-schema)). The blocks are the one full list of the rows: this spec gives the rules they follow, not the rows. Adding or renaming a country later is a change to a row in the HCL. |
| Where alternative names live | **A table, `core.country_names`**: one row per name, with its source, and unique on the normalized name across all countries. An array column couldn't enforce that a name finds only one country. |
| Which alternative names | Where they differ from `name`, the ISO short name and the ISO official name; former ISO short names of codes still assigned (listed below); and an ASCII spelling of every name with accents. Other names seen in real addresses are added later, one migration at a time. |
| Puerto Rico and the other territories | **Both forms are allowed, and each resolves as written.** See [US territories have two forms](#us-territories-have-two-forms). |
| Unique `code` | **`countries.code` is unique.** Administrative areas get a **`country_id`** column, `NOT NULL` and referencing `countries`, and `(country_id, code)` is unique, so a later Canadian `ON` can't clash with anything in the US. |
| The fixtures' IDs | **Generated**, so they land at 1000 and 10000 and never take a reserved ID. The fixtures already look up their rows by code. `ZZ-FX` gets the `country_id` of `ZZ`. |
| Where the reads live | **`AddressesService`**, since `Country` and `AdministrativeArea` are messages in `civil.public.addresses.v1`. The mesh RPCs go on `AddressesReadService`. |

## The rows

### Countries

All 249 ISO 3166-1 alpha-2 entries, as published in Debian `iso-codes` 4.16
(`iso_3166-1.json`). A comment on the `data` block names the source and
version.

- **1–194** are the sovereign states, numbered as deployed databases already
  hold them: in alphabetical order of their common English short name, such
  as "Russia", "South Korea" and "Czechia". `US` is 185.
- **195–249** are the other 55 entries, numbered in order of code. They are
  dependent territories such as `HK`, `PR`, `BM`, `KY` and `CW`, plus `CI`
  Côte d'Ivoire and `PS` Palestine. Each `name` is the ISO short name,
  uninverted to match the style of 1–194, such as "British Virgin Islands"
  for "Virgin Islands, British".

Kosovo (`XK`) is a user-assigned code, not an ISO 3166-1 entry, and is out
of scope. A later country takes the next free ID below 1000.

### Administrative areas

The 59 US areas, all with `country_id` 185 (`US`), numbered as deployed
databases hold them:
- 1–50: the 50 states, in alphabetical order of name;
- 51–55: `AS`, `GU`, `MP`, `PR` and `VI`;
- 56–59: `DC`, `AA`, `AE` and `AP`.

Codes and names are the USPS state abbreviations and names, except that 55
is "U.S. Virgin Islands". A later area, in any country, takes the next free
ID below 10000.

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

- `countries`: a unique index on `code`, and `start = 1000` on the
  `country_id` identity.
- `administrative_areas`: `start = 10000` on the `administrative_area_id`
  identity, and `country_id`, referencing `countries`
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

- **`preserve_ids`** keeps the fixed IDs. Atlas writes them with `OVERRIDING
  SYSTEM VALUE`, since both ID columns are `GENERATED ALWAYS`.
- **`UPSERT`** never deletes, and tables without a `data` block are left
  alone, so rows a database adds itself, such as the fixtures' `ZZ`, stay.
- Data blocks are an Atlas Pro feature. Only the owner runs Atlas, under
  their licence. CI and the local tooling only apply the generated SQL.

When the plan's PR first runs `db:diff`, check that the generated migration
contains the rows, after the tables they need, with `countries` before the
rows that reference it, and that the identity `start` changes move the next
generated ID. Atlas's documentation doesn't say.

## Migrations

Two versioned migrations, both generated by `db:diff`, in one PR:

1. **Schema and data, first pass:** `country_names`, the unique index on
   `countries.code`, the identity starts, `administrative_areas.country_id`
   as a nullable column with its foreign key and index, and then the rows
   from the `data` blocks.
2. **Schema, second pass:** `administrative_areas.country_id` becomes
   `NOT NULL`, with the unique index on `(country_id, code)`. This fails if
   any area is still without a country.

`db:validate` runs once over both. The fixtures change in the same PR: the
`ZZ-FX` insert sets `country_id` from `ZZ`.

**Open question: databases that already hold the rows.** `db:diff` compares
the schema with the migration directory replayed on Atlas's dev database,
not with any deployed database. The dev database has no reference rows, so
migration 1 will insert every row. A deployed database that already holds
countries 1–194 and areas 1–59 would then fail on duplicate keys. The owner
decides how those databases migrate before the plan is written.

**Later changes** to the reference rows are edits to the `data` blocks,
followed by `db:diff`. `UPSERT` never removes a row. To retire a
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
   IDs, codes and names in the `data` blocks, numbered by the rules above,
   and `country_id` 185 on every area.
2. A database that already holds countries 1–194 and areas 1–59 migrates
   as the owner decides (see the open question in
   [Migrations](#migrations)). It keeps every existing `public_id`, and
   duplicates nothing.
3. After migrating, a row inserted without an ID takes 1000 (countries) or
   10000 (areas) or above.
4. The unique indexes reject a second country with an existing code, and a
   second area with an existing code in the same country.
5. Each of these finds the listed country through `country_names`,
   case-insensitively and ignoring punctuation: "Hong Kong", "Puerto Rico",
   "Bermuda", "Cayman Islands", "Curaçao" and "Curacao", "Czech Republic",
   "Russian Federation", "Korea, Republic of", "Taiwan, Province of China"
   and "Cote d'Ivoire".
6. No two countries share a normalized name.
7. `GetCountries` returns every country, with `id`, `code` and `name`.
   `GetAdministrativeAreas` with `US`'s ID returns the 59 US areas, each
   with its `country_id`. With `ZZ`'s ID it returns only `ZZ-FX`. With a
   country that has no areas, it returns an empty map. A missing
   `country_id` is `InvalidArgument`, and an unknown one is `NotFound`.
8. `GetCountriesByName` with "Russian Federation", "curacao", "Puerto Rico"
   and "Atlantis" returns `RU`, `CW` and `PR`, keyed by those names as sent,
   and leaves "Atlantis" out. An empty list, more than 100 names, or a
   duplicate name is `InvalidArgument`.
9. The fixtures load: `ZZ` and `ZZ-FX` take IDs 1000 and 10000, and the
    integration and e2e tests pass. The e2e test calls the three reads
    through the gateway.
10. Running `db:diff` again after the PR's migrations generates nothing, so
    the schema files and the migrations agree. The owner runs this check,
    since only they run Atlas.

Criteria 1–6 are integration tests against migrated databases. Criterion
2 starts from a database that holds countries 1–194 and areas 1–59 before
the migrations run. Criteria 7 and 8 are reader integration tests, plus
gateway handler tests.

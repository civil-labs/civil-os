# Spec: pre-load countries and US administrative areas

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-11-30 |
| **Status** | Draft. The decisions marked *proposed* wait for the owner. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) (#83) |

This spec says which rows the schema pre-loads into `core.countries` and
`core.administrative_areas`, with which IDs and names, how a country is found
by the names addresses use, and how the migrations get there without
renumbering what existing databases hold. The order of the work goes in
`plan.md`.

## Background

- Both tables have a generated identity ID, a `public_id`, a `code` and a
  `name`, and no unique index on `code`. `core.address_attributes` references
  both. Neither table has a history twin.
- The migrations insert nothing into either table. The synthetic fixtures
  insert `ZZ` "Testland" and `ZZ-FX` "Fixture Province" through the identity
  columns, so both take ID 1.
- Every database that holds real data got its rows from the ELT repo's
  `internal/db/lookup` package. It inserts fixed IDs with `OVERRIDING SYSTEM
  VALUE … ON CONFLICT DO NOTHING`, and doesn't move the identity sequences:
  - **countries 1–194**: the sovereign states in alphabetical order of their
    common English short name ("Russia", "South Korea", "Czechia"), from `AF`
    Afghanistan (1) to `ZW` Zimbabwe (194). `US` is 185. Côte d'Ivoire and
    Palestine are missing.
  - **administrative areas 1–59**: the 50 states in alphabetical order of
    name (1–50), then `AS`, `GU`, `MP`, `PR`, `VI` (51–55), then `DC`, `AA`,
    `AE`, `AP` (56–59).
- One ELT pipeline hard-codes `country_id = 185` and an
  `administrative_area_id` from that numbering. Another matches mailing
  countries by `upper(c.name)` and US states by `code`, and reports the names
  and codes that matched nothing.
- In a database where the fixtures ran first (the compose stack), `ZZ` holds
  country 1 and `ZZ-FX` area 1, so the ELT's `AF` and Alabama are skipped.
  That is the collision the intent describes.

## Decisions

| Question (intent) | Decision |
|---|---|
| Fixed IDs or lookup by code | **Fixed IDs**, the ones existing databases already hold: countries 1–194 and areas 1–59 keep their numbers. New rows take the next fixed IDs (below). Countries 1–999 and areas 1–9999 are **reserved** for reference rows the migrations insert; the identity sequences restart at 1000 and 10000, so a generated ID never lands in a reserved range. Code that can should still resolve by `code`. |
| How Atlas carries the data | **A data migration**: a versioned migration of plain `INSERT`s and checks between two schema migrations (see [Migrations](#migrations)). The owner creates the file with `atlas migrate new`, since agents never write in `database/migrations`, and pastes the SQL the plan's PR drafts. It runs under `dev/migrate.sh` and `testutil.ExecFiles` unchanged. *Proposed alternative:* Atlas's declarative data management, if the owner's licence and Atlas 1.3 support it for these tables; the plan uses it only if the owner confirms. |
| Where alternative names live | **A table, `core.country_names`**, one row per name with its source, unique on the normalized name across all countries. An array column can't enforce that a name finds only one country. |
| Which alternative names | *Proposed:* the ISO short name and ISO official name where they differ from `name`, former ISO short names of codes still assigned (listed below), and an ASCII spelling of every name with accents. Names seen in real addresses come later, one migration at a time, from the ELT's unmatched-country reports. |
| Puerto Rico and the other territories | *Proposed:* **resolve as written.** An address whose country is "Puerto Rico" gets country `PR`. An address in the US with state `PR` (the USPS form, `San Juan PR 00901`) gets country `US` and area `PR`. No name is rewritten into the other form, so `country_names` holds "Puerto Rico" for `PR` only. The same holds for `GU`, `VI`, `AS` and `MP`. |
| Unique `code` | **`countries.code` is unique.** Administrative areas get a **`country_id`** column, `NOT NULL`, referencing `countries`, and `(country_id, code)` is unique, so a later Canadian `ON` can't clash with anything in the US. |
| The fixtures' IDs | **Generated**, so they land at 1000 and 10000 after the restart and never take a reserved ID. The fixtures already look up their rows by code; `ZZ-FX` gets `country_id` of `ZZ`. |

## The rows

### Countries

All 249 ISO 3166-1 alpha-2 entries, as published in Debian
`iso-codes` 4.16 (`iso_3166-1.json`). The source and version are named in a
comment in the data migration.

- **1–194** keep the code and `name` they have in existing databases
  (`internal/db/lookup/countries.go` in the ELT repo at `2ac07a6`). The data
  migration lists them all.
- **195–249** are the other 55 entries, in order of code. Their `name` is
  the ISO short name, uninverted to match the existing style:

| ID | Code | Name | ID | Code | Name |
|---|---|---|---|---|---|
| 195 | `AI` | Anguilla | 223 | `JE` | Jersey |
| 196 | `AQ` | Antarctica | 224 | `KY` | Cayman Islands |
| 197 | `AS` | American Samoa | 225 | `MF` | Saint Martin (French part) |
| 198 | `AW` | Aruba | 226 | `MO` | Macao |
| 199 | `AX` | Åland Islands | 227 | `MP` | Northern Mariana Islands |
| 200 | `BL` | Saint Barthélemy | 228 | `MQ` | Martinique |
| 201 | `BM` | Bermuda | 229 | `MS` | Montserrat |
| 202 | `BQ` | Bonaire, Sint Eustatius and Saba | 230 | `NC` | New Caledonia |
| 203 | `BV` | Bouvet Island | 231 | `NF` | Norfolk Island |
| 204 | `CC` | Cocos (Keeling) Islands | 232 | `NU` | Niue |
| 205 | `CI` | Côte d'Ivoire | 233 | `PF` | French Polynesia |
| 206 | `CK` | Cook Islands | 234 | `PM` | Saint Pierre and Miquelon |
| 207 | `CW` | Curaçao | 235 | `PN` | Pitcairn |
| 208 | `CX` | Christmas Island | 236 | `PR` | Puerto Rico |
| 209 | `EH` | Western Sahara | 237 | `PS` | Palestine |
| 210 | `FK` | Falkland Islands | 238 | `RE` | Réunion |
| 211 | `FO` | Faroe Islands | 239 | `SH` | Saint Helena, Ascension and Tristan da Cunha |
| 212 | `GF` | French Guiana | 240 | `SJ` | Svalbard and Jan Mayen |
| 213 | `GG` | Guernsey | 241 | `SX` | Sint Maarten (Dutch part) |
| 214 | `GI` | Gibraltar | 242 | `TC` | Turks and Caicos Islands |
| 215 | `GL` | Greenland | 243 | `TF` | French Southern Territories |
| 216 | `GP` | Guadeloupe | 244 | `TK` | Tokelau |
| 217 | `GS` | South Georgia and the South Sandwich Islands | 245 | `UM` | United States Minor Outlying Islands |
| 218 | `GU` | Guam | 246 | `VG` | British Virgin Islands |
| 219 | `HK` | Hong Kong | 247 | `VI` | U.S. Virgin Islands |
| 220 | `HM` | Heard Island and McDonald Islands | 248 | `WF` | Wallis and Futuna |
| 221 | `IM` | Isle of Man | 249 | `YT` | Mayotte |
| 222 | `IO` | British Indian Ocean Territory | | | |

Kosovo (`XK`) is a user-assigned code, not an ISO 3166-1 entry, and is out
of scope. A later country takes the next free ID below 1000.

### Administrative areas

The 59 existing rows, with the codes, names and IDs above, all with
`country_id` 185 (`US`). Codes and names are the USPS state abbreviations
and names, except that 55 stays "U.S. Virgin Islands", as existing databases
hold it. A later area, in any country, takes the next free ID below 10000.

### Country names

`core.country_names`:

| Column | Type | |
|---|---|---|
| `country_name_id` | `bigint` identity | primary key |
| `country_id` | `bigint` | `NOT NULL`, references `countries`, `ON DELETE CASCADE` |
| `name` | `varchar(200)` | `NOT NULL` |
| `source` | `varchar(20)` | `NOT NULL`, one of `name`, `iso_short`, `iso_official`, `iso_former`, `ascii` |
| `trace_id` | `varchar(32)` | `NOT NULL` |

A unique index on `core.search_normalize(name)` means a normalized name finds
at most one country. Every country has one row with source `name` equal to
its `countries.name`, so a lookup needs only this table:

```sql
SELECT country_id FROM core.country_names
WHERE core.search_normalize(name) = core.search_normalize($1)
```

The other sources add a row only where its normalized name differs from
every row already there:

- `iso_short`, `iso_official`: from the same `iso-codes` file, such as
  "Russian Federation", "Korea, Republic of", "Taiwan, Province of China",
  "Hong Kong Special Administrative Region of China".
- `iso_former`: former ISO short names of codes still assigned: `SZ`
  Swaziland, `MK` Macedonia, the former Yugoslav Republic of, and `CV` Cape
  Verde. ("Czech Republic", `CZ`'s former short name, is already there as its
  ISO official name.)
- `ascii`: every name above with its accents removed, such as "Cote
  d'Ivoire", "Curacao", "Reunion", "Turkiye".

That comes to about 450 rows. A name that normalizes to the same string for
two countries is a mistake in the list, and the unique index makes the
migration fail on it; the lists above have none.

## Schema

Changes to `database/schema/schema.pg.hcl`:

- `countries`: a unique index on `code`.
- `administrative_areas`: `country_id`, referencing `countries`
  (`ON DELETE RESTRICT`), with an index; then `NOT NULL` and a unique index
  on `(country_id, code)` (see [Migrations](#migrations) for the two steps).
- `country_names`, as above.

No change to the protos, the readers or the writer. Addresses read back
exactly as before, except that more of them now resolve to a country or an
area.

## Migrations

Three versioned migrations, in this order, in one PR:

1. **Schema, first pass** (generated by `db:diff`): `country_names`, the
   unique index on `countries.code`, and `administrative_areas.country_id`
   as a nullable column with its foreign key and index.
2. **Data** (created by the owner with `atlas migrate new`, body drafted in
   the PR). In one transaction:
   1. **Check** that every existing row with an ID in a reserved range has
      the code this spec gives that ID, and that no listed code exists under
      another ID. Otherwise `RAISE EXCEPTION`, naming the rows. A database
      whose fixtures took ID 1 fails here; it is a local stack, and is
      recreated.
   2. **Insert** every listed country and area with `OVERRIDING SYSTEM
      VALUE … ON CONFLICT DO NOTHING`, with `trace_id` 32 zeros as the ELT
      uses. Existing rows keep their `public_id`.
   3. **Update** `name` on reserved rows to this spec's names, so every
      environment ends up the same. On a database the ELT loaded, this
      changes nothing.
   4. **Set** `country_id = 185` on areas 1–59. Any other area with no
      country fails the migration, naming it.
   5. **Insert** `country_names`.
   6. **Restart** the identity sequences: `countries` at 1000,
      `administrative_areas` at 10000, unless a row is already higher.
3. **Schema, second pass** (generated by `db:diff`):
   `administrative_areas.country_id` `NOT NULL`, and the unique index on
   `(country_id, code)`.

`db:validate` runs once over all three. The fixtures change in the same PR:
the `ZZ-FX` insert sets `country_id` from `ZZ`.

## Rollout

The ELT's `PopulateAdministrativeAreas` inserts areas without `country_id`,
which fails once migration 3 has run. The ELT stops calling
`PopulateCountries` and `PopulateAdministrativeAreas` (the rows now come
from the schema), and that ELT change runs against a database only after
the database has migrated, as with the bathrooms change. The hard-coded IDs
keep working, since they keep their numbers. Matching mailing countries
through `country_names` is a follow-up in the ELT repo.

## Out of scope

- Administrative areas outside the US.
- A public API to list or search countries and areas.
- Checking, in the writer, that an address's administrative area belongs to
  its country.
- Non-ISO names seen in real addresses, beyond the lists above.
- Changing the ELT, beyond the rollout note.

## Acceptance criteria

1. A freshly migrated database holds 249 countries and 59 areas, with the
   IDs, codes and names above, and `country_id` 185 on every area.
2. Migrating a database holding the ELT's 194 countries and 59 areas adds
   the 55 missing countries and the names, keeps every existing `public_id`,
   and duplicates nothing.
3. Migrating a database where a reserved ID holds a different code fails,
   and changes nothing.
4. After migrating, a row inserted without an ID takes 1000 (countries) or
   10000 (areas) or above.
5. A second country or area with an existing code (in the same country) is
   rejected by the unique indexes.
6. Each of these finds the listed country through `country_names`,
   case-insensitively and ignoring punctuation: "Hong Kong", "Puerto Rico",
   "Bermuda", "Cayman Islands", "Curaçao" and "Curacao", "Czech Republic",
   "Russian Federation", "Korea, Republic of", "Taiwan, Province of China",
   "Cote d'Ivoire".
7. No two countries share a normalized name.
8. The fixtures load: `ZZ` and `ZZ-FX` take IDs 1000 and 10000, and the
   integration and e2e tests pass unchanged.

Criteria 1–7 are integration tests against migrated databases; 2 and 3
start from a database holding the ELT's rows (or a broken copy of them)
before the data migration runs.

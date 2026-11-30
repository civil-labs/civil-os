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
| How Atlas carries the data | **A data migration**: a versioned migration of plain `INSERT`s and checks, between two schema migrations (see [Migrations](#migrations)). The owner creates the file with `atlas migrate new`, since agents never write in `database/migrations`, and pastes in the SQL that the plan's PR drafts. It runs under `dev/migrate.sh` and `testutil.ExecFiles` unchanged. |
| Where alternative names live | **A table, `core.country_names`**: one row per name, with its source, and unique on the normalized name across all countries. An array column couldn't enforce that a name finds only one country. |
| Which alternative names | Where they differ from `name`, the ISO short name and the ISO official name; former ISO short names of codes still assigned (listed below); and an ASCII spelling of every name with accents. Other names seen in real addresses are added later, one migration at a time. |
| Puerto Rico and the other territories | **Both forms are allowed, and each resolves as written.** See [US territories have two forms](#us-territories-have-two-forms). |
| Unique `code` | **`countries.code` is unique.** Administrative areas get a **`country_id`** column, `NOT NULL` and referencing `countries`, and `(country_id, code)` is unique, so a later Canadian `ON` can't clash with anything in the US. |
| The fixtures' IDs | **Generated**, so they land at 1000 and 10000 after the restart and never take a reserved ID. The fixtures already look up their rows by code. `ZZ-FX` gets the `country_id` of `ZZ`. |
| Where the reads live | **`AddressesService`**, since `Country` and `AdministrativeArea` are messages in `civil.public.addresses.v1`. The mesh RPCs go on `AddressesReadService`. |

## The rows

### Countries

All 249 ISO 3166-1 alpha-2 entries, as published in Debian `iso-codes` 4.16
(`iso_3166-1.json`). The data migration names the source and version in a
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
| `country_name_id` | `bigint` identity | primary key |
| `country_id` | `bigint` | `NOT NULL`, references `countries`, `ON DELETE CASCADE`, indexed |
| `name` | `varchar(200)` | `NOT NULL` |
| `source` | `varchar(20)` | `NOT NULL`, one of `name`, `iso_short`, `iso_official`, `iso_former`, `ascii` |
| `trace_id` | `varchar(32)` | `NOT NULL` |

A unique index on `core.search_normalize(name)` means a normalized name finds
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

## Migrations

Three versioned migrations, in this order, in one PR:

1. **Schema, first pass** (generated by `db:diff`): `country_names`, the
   unique index on `countries.code`, and `administrative_areas.country_id`
   as a nullable column with its foreign key and index.
2. **Data** (created by the owner with `atlas migrate new`, with its body
   drafted in the PR). In one transaction:
   1. **Check** that every existing row with an ID in a reserved range has
      the code this spec gives that ID, and that no listed code exists under
      another ID. Otherwise `RAISE EXCEPTION`, naming the rows. A local
      database whose fixtures took ID 1 fails here, and is recreated.
   2. **Insert** every listed country and area with `OVERRIDING SYSTEM
      VALUE … ON CONFLICT DO NOTHING`, with a `trace_id` of 32 zeros.
      Existing rows keep their `public_id`.
   3. **Update** `name` on reserved rows to this spec's names, so every
      environment ends up the same.
   4. **Set** `country_id = 185` on areas 1–59. If any other area has no
      country, the migration fails, naming it.
   5. **Insert** `country_names`.
   6. **Restart** the identity sequences: `countries` at 1000 and
      `administrative_areas` at 10000, unless a row is already higher.
3. **Schema, second pass** (generated by `db:diff`):
   `administrative_areas.country_id` becomes `NOT NULL`, with the unique
   index on `(country_id, code)`.

`db:validate` runs once over all three. The fixtures change in the same PR:
the `ZZ-FX` insert sets `country_id` from `ZZ`.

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

```proto
// Every country, keyed by `id`.
rpc GetCountries(GetCountriesRequest) returns (GetCountriesResponse);

// One country's administrative areas, keyed by `id`.
rpc GetAdministrativeAreas(GetAdministrativeAreasRequest) returns (GetAdministrativeAreasResponse);

// Countries found by the names addresses use, keyed by the name as sent.
rpc GetCountriesByName(GetCountriesByNameRequest) returns (GetCountriesByNameResponse);

message GetCountriesRequest {}
message GetCountriesResponse {
  map<string, Country> countries = 1;
}

message GetAdministrativeAreasRequest {
  // The country whose areas to return. Required.
  string country_id = 1;            // uuid
}
message GetAdministrativeAreasResponse {
  map<string, AdministrativeArea> administrative_areas = 1;
}

message GetCountriesByNameRequest {
  repeated string names = 1;        // 1–100 items, each 1–200 characters, unique
}
message GetCountriesByNameResponse {
  // Each matched name, as sent, to its country. Unmatched names are absent.
  map<string, Country> countries = 1;
}
```

- **`AdministrativeArea`** gains `string country_id = 4`, the UUID of its
  country.
- **`GetAdministrativeAreas` takes a required country and isn't paginated.**
  - *Why the country is required:* worldwide, ISO 3166-2 has about 5,000
    subdivisions, which is too many for one unpaginated response. Per
    country, it is at most 221 (`GB`, counting every level). A client
    always picks or resolves an area within a known country.
  - *Why no pagination:* the bound is enough. Paging would make a client
    loop for what is nearly always one page.
  - *Why decide now:* adding pagination or a required filter to the call
    later would break clients.
  - *Errors:* a missing `country_id` is `InvalidArgument`, and one that
    names no country is `NotFound`. A country with no areas returns an
    empty map.
- **`GetCountriesByName`** matches through `country_names`, as in the query
  above: case, punctuation and spacing don't matter. "korea, republic of"
  and "Korea Republic Of" both find `KR`. A name that is an ISO code, such
  as "US", matches only if it is also a listed name.
- **Validation** is protovalidate rules on the public messages: `country_id`
  is required and a UUID, and `names` has the limits above.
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

Criteria 1–7 are integration tests against migrated databases. Criteria 2
and 3 start from a database that holds countries 1–194 and areas 1–59 (or a
broken copy of them) before the data migration runs. Criteria 8 and 9 are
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

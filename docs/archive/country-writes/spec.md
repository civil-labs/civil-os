# Spec: country write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-04 |
| **Status** | Draft. Decisions made by the owner in the brainstorm and review of 2026-12-04. Accepted when merged. |
| **Intent** | None. This spec was written without one. |

This spec adds APIs that create, correct and delete countries, and add and
remove the names that find them. The order of the work goes in `plan.md`.

## Background

- `core.countries` has an identity ID, a `public_id`, a unique `code`
  (`varchar(2)`), a `name` (`varchar(100)`), `system_updated_at` and
  `trace_id`. `core.country_names` holds the names that
  `GetCountriesByName` matches, one row per name, unique on
  `core.search_normalize(name)`, `ON DELETE CASCADE` from `countries`
  ([`../countries-and-administrative-areas/spec.md`](../countries-and-administrative-areas/spec.md#schema)).
- Neither table has legal time, voiding or a history twin. A `BEFORE UPDATE`
  trigger, `core.touch_system_updated_at()`, moves `system_updated_at` on
  every update.
- `address_attributes` and `administrative_areas` reference `countries`
  with `ON DELETE RESTRICT`. `address_attributes_history` holds a
  `country_id` with no foreign key.
- Only loaders write these tables today, by SQL. The public API reads them
  through `GetCountries`, `GetAdministrativeAreas` and `GetCountriesByName`
  on `AddressesService`. No API lists a country's names.
- The default policy lets any authenticated caller call anything outside
  `admin_services`, which lists whole services.

## Decisions

| Question | Decision |
|---|---|
| Scope | **Countries and their names.** Administrative areas follow later, on the same pattern. |
| Callers | **An admin frontend**, for occasional fixes. Loaders keep using SQL, so no batch writes. |
| Placement | **`AddressesService`**, by the RPC placement rule. The writes go on the mesh `AddressesWriteService`, and `GetCountryNames` on `AddressesReadService`. |
| Authorization | **The default policy allows any authenticated caller.** A deployment that wants only admins to edit reference data says so in its own policy, by method. This spec doesn't change `admin.rego`. |
| Verbs | **`CreateCountry`, `CorrectCountry`, `DeleteCountry`, `AddCountryName`, `RemoveCountryName`.** With no legal time, only the system-time verbs apply. Without voiding, removal deletes the row; see [DeleteCountry](#deletecountry). |
| History | **None.** The schema doesn't change. A correction overwrites the old value; `trace_id` and the gateway's request log say who made the last write. |
| Code edits | **`code` is correctable**, like `name`. |
| Code format | **`^[A-Z]{2}$`**, the ISO 3166-1 alpha-2 shape, user-assigned codes included. It isn't checked against the ISO list. Rows already stored aren't revalidated unless a correction names `code`. |
| Names | **One row at a time**, added and removed by its own RPC, plus a read, `GetCountryNames`. |
| The country's own name | **The writer keeps it in `country_names`.** Creating a country lists its name; renaming lists the new one. `RemoveCountryName` refuses to remove it. **No column marks it:** `country_names` gets no new column, and `own` in the API is worked out when read (see [Own name](#own-name)). |
| The old name on a rename | **Kept, as an alternative name**, so addresses written with it still resolve. The caller can remove it afterwards. |
| Concurrency | **An optional `etag` on `Country`**, encoding `system_updated_at`, checked by `CorrectCountry` and `DeleteCountry`. Name rows have no etag: they're only added and removed, and a stale removal is `NotFound` anyway. |

## RPCs

Added to `civil.public.addresses.v1.AddressesService`:

```proto
// Lists a country's names: the names GetCountriesByName matches it by.
rpc GetCountryNames(GetCountryNamesRequest) returns (GetCountryNamesResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
}
rpc CreateCountry(CreateCountryRequest) returns (CreateCountryResponse) {}
rpc CorrectCountry(CorrectCountryRequest) returns (CorrectCountryResponse) {}
rpc DeleteCountry(DeleteCountryRequest) returns (DeleteCountryResponse) {}
rpc AddCountryName(AddCountryNameRequest) returns (AddCountryNameResponse) {}
rpc RemoveCountryName(RemoveCountryNameRequest) returns (RemoveCountryNameResponse) {}
```

### Messages

```proto
// Existing message; gains `etag`.
message Country {
  string code = 1;
  string name = 2;
  string id = 3;
  // Opaque. Send it back on CorrectCountry or DeleteCountry to fail if the
  // country has changed since it was read.
  string etag = 4;
}

// A name that finds a country in GetCountriesByName.
message CountryName {
  // The name's UUID, to send to RemoveCountryName.
  string id = 1;
  // As stored. Case, punctuation and spacing don't matter when matching.
  string name = 2;
  // The `id` of the country it finds.
  string country_id = 3;
  // True for the country's own `name`. Not stored: true when this name
  // normalizes to the country's `name`. The writer keeps that row in step
  // with the country, and RemoveCountryName refuses it.
  bool own = 4;
}

// The writable fields of a country.
message CountryFields {
  optional string code = 1; // ^[A-Z]{2}$
  optional string name = 2; // 1 to 100 characters
}

message GetCountryNamesRequest {
  string country_id = 1; // required, UUID
}

message GetCountryNamesResponse {
  // Keyed by each name's own `id`. Map order means nothing.
  map<string, CountryName> names = 1;
}

message CreateCountryRequest {
  CountryFields fields = 1; // code and name required
}

message CreateCountryResponse {
  Country country = 1;
}

message CorrectCountryRequest {
  string country_id = 1;                     // required, UUID
  CountryFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required: "code", "name" or both
  optional string etag = 4;
}

message CorrectCountryResponse {
  Country country = 1;
}

message DeleteCountryRequest {
  string country_id = 1; // required, UUID
  optional string etag = 2;
}

message DeleteCountryResponse {}

message AddCountryNameRequest {
  string country_id = 1; // required, UUID
  string name = 2;       // 1 to 200 characters
}

message AddCountryNameResponse {
  CountryName name = 1;
}

message RemoveCountryNameRequest {
  string country_name_id = 1; // required, UUID
}

message RemoveCountryNameResponse {}
```

`GetCountries`, `GetCountriesByName` and an address's `country` return the
etag too. `GetCountryNames` returns no `Country`, so it has none. The mesh messages mirror the public ones without validation rules.

**Validation.** As well as the rules in the comments:
- `CorrectCountry`'s mask may name only `code` and `name`. Both are
  `NOT NULL`, so a masked path left unset is `InvalidArgument`, not a
  clear.
- Strings are stored as sent, not trimmed.
- A name, of a country or in `country_names`, that `core.search_normalize`
  reduces to `""`, such as `"!!"`, is `InvalidArgument`: no lookup could
  find it. The writer checks this in SQL.

### Own name

`own` is **not a column**. `country_names` keeps the columns it has today.
A row is the country's **own** when its normalized name equals the
normalized `countries.name`. The reader and writer compare the two each
time, so rows loaders inserted need no backfill.

When `CreateCountry` writes a name, or `CorrectCountry`'s mask names
`name`, the writer, in the same transaction:
- **adopts** the row if a name of this country already normalizes to the
  new name (for example renaming "Turkiye" to "Türkiye");
- otherwise **inserts** one.

The old own name stays, as an alternative. A rename whose new name
normalizes to a name of **another** country fails with `AlreadyExists`,
naming that country's code, and changes nothing.

A country a loader inserted without its own name gains it the next time a
correction names `name`. Until then, `own` is false on every row, and
`RemoveCountryName` can remove any of them.

### Etag

The token encodes the country's `system_updated_at`; the ID is in the
request. The reader and writer share its encoding with the address etag's
package. When sent, the writer locks the row (`SELECT … FOR UPDATE`) and
compares. If it differs, the write fails with `Aborted` and changes
nothing. Without one, the last write wins.

Adding or removing a name doesn't change the country's `system_updated_at`,
so it doesn't make the country's etag stale. A rename's own-name insert
does nothing to it either, beyond the rename itself.

### CreateCountry

Inserts a `countries` row and its own name. Returns the country.
- A code already in use: `AlreadyExists`, naming it.
- A name that normalizes to a name of another country: `AlreadyExists`,
  naming that country's code.

Not safe to retry blindly, but a repeat fails with `AlreadyExists` on the
code, which the caller can treat as success.

### CorrectCountry

Rewrites the masked fields. Returns the country.
- Unknown country: `NotFound`.
- A code in use by another country: `AlreadyExists`.
- Renaming applies [Own name](#own-name).
- Correcting `code` updates only the `countries` row. Addresses store the
  country's ID, and the built `formatted_address` doesn't include the
  country, so nothing built from the code goes stale. The intent in #143
  would add the country to the formatted address. If it does, this no
  longer holds.

### DeleteCountry

Deletes the country. Its names go by `ON DELETE CASCADE`.

Fails with `FailedPrecondition` while anything refers to it, naming up to
10 of each:
- an administrative area;
- an address attribute row, at any legal time, voided address or not;
- an address attribute history row. These have no foreign key, so without
  this check an old version of an address would point at a country that no
  longer exists.

The database's `RESTRICT` covers the first two anyway. The writer checks
first so the error can say what refers to it.

Unknown country: `NotFound`, so a repeated delete fails that way.

### AddCountryName

Inserts a name for the country. Returns it.
- Unknown country: `NotFound`.
- A name that normalizes to one already listed, for this country or
  another: `AlreadyExists`, naming the country that has it.

### RemoveCountryName

Deletes the name.
- Unknown name: `NotFound`.
- The country's own name: `FailedPrecondition`. To change it, rename the
  country, then remove the old name.

### GetCountryNames

Returns every name of one country, each with `own` set as in
[Own name](#own-name). Without `country_id`, or not a UUID:
`InvalidArgument`. An unknown country: `NotFound`. Unpaginated: a country
has a handful of names.

### Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; the mask is missing, empty, names a path other than `code` or `name`, or names one left unset; a name normalizes to `""`. |
| `NotFound` | The country or name is unknown. |
| `AlreadyExists` | A code in use, or a name that normalizes to a listed one. |
| `Aborted` | The `etag` doesn't match the country's current version. |
| `FailedPrecondition` | Deleting a country something refers to; removing a country's own name. |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else. The cause is logged, not returned. |

The writer maps the unique violations on `idx_countries_code` and the
normalized-name index to `AlreadyExists`, by constraint name, as it does
for `idx_addresses_legacy_id`.

## Mesh, writer, reader and gateway

- **Mesh:** the five writes on `civil.mesh.addresses.v1.AddressesWriteService`,
  and `GetCountryNames` on `AddressesReadService`.
- **Writer:** a new `countries.go` with the five handlers on the existing
  address server. Each write runs in one transaction and sets `trace_id` on
  every row it writes, as the address writes do.
- **Reader:** `GetCountryNames`, and the etag on every `Country` it returns.
- **Gateway:** the six handlers in `countries.go`; the writes need the
  writer client, as the address writes do.
- **Schema:** no change. No index covers `country_id` on the address tables,
  so a delete that succeeds scans them; the owner accepted that
  ([`plan.md`](plan.md), decision 1).
- **Deployments** must grant the writer's database role `INSERT`, `UPDATE`
  and `DELETE` on `countries` and `country_names`, and `SELECT` on
  `administrative_areas` and `address_attributes_history`. The reader needs
  nothing new. The implementation PR's body says so.

## Documentation

- `api/proto/public/README.md`: the six RPCs in the services table, and a
  line in "Writes" that reference data has only system-time verbs.
- `docs/architecture.md`: the writer also writes countries.
- The archived countries spec's "Out of scope" line on API writes points
  here.

## Release

`feat: add country write APIs`. Every public change is additive, so `buf
breaking` passes and it's a minor release of the public API.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), on the fixtures' `ZZ`
"Testland", with names "Testland" and "Republic of Testland":

1. `CreateCountry` with `ZY` "Otherland" returns it with an ID and an etag,
   and `GetCountriesByName` then finds it by "otherland". A second `ZY`, or
   a name that normalizes to "Testland", is `AlreadyExists`, and nothing is
   written.
2. A code of `zy`, `Z`, `ZZZ` or `Z1`, a missing code or name, or a name of
   `"!!"` is `InvalidArgument`.
3. `CorrectCountry` of `ZZ`'s name to "New Testland" leaves three names,
   "New Testland" with `own` true, and "Testland" and "Republic of
   Testland" with `own` false. Correcting it to "republic of testland"
   adopts that row and adds none. Correcting it to "Otherland" is
   `AlreadyExists`.
4. `CorrectCountry` of `code` alone changes only the code, and addresses in
   `ZZ` read back with the new code. A code in use is `AlreadyExists`. A
   mask with `name` left unset, or with any path but `code` and `name`, is
   `InvalidArgument`.
5. An etag read before a correction is `Aborted` after it, on both
   `CorrectCountry` and `DeleteCountry`, and nothing changes. Adding a name
   doesn't make it stale. No etag succeeds.
6. `DeleteCountry` of `ZZ` is `FailedPrecondition`, naming `ZZ-FX` and
   fixture addresses. A created country with names and nothing else
   referring to it is deleted with its names. A country that only an
   address history row refers to is `FailedPrecondition`. A repeated
   delete is `NotFound`.
7. `AddCountryName` with "Testlandia" adds it; with "TESTLAND" or a name of
   another country it's `AlreadyExists`. `RemoveCountryName` removes
   "Republic of Testland", refuses "Testland" with `FailedPrecondition`,
   and a repeat is `NotFound`.
8. Every row written carries the request's `trace_id`, and
   `system_updated_at` moves on each correction.

And:

9. Reader integration tests: `GetCountryNames` for `ZZ` returns both names,
   "Testland" with `own` true; an unknown country is `NotFound`. Every
   `Country` read carries an etag that matches the writer's.
10. Gateway handler tests map each RPC, return `Unavailable` for the
    writes without a writer, and forward `traceparent`.
11. The e2e smoke tests create a country, add and remove a name, rename it,
    find it by its old and new names, and delete it, through the gateway.

## Out of scope

- Writes to administrative areas. A later spec, on this pattern:
  [`../../administrative-area-writes/spec.md`](../../administrative-area-writes/spec.md).
- History for these tables, voiding, and undeleting.
- Batch writes, and moving loaders onto the API.
- A default policy that restricts these writes to admins.
- Checking codes against the ISO 3166-1 list.
- Request IDs for safe retries ([`../../request-ids/intent.md`](../../request-ids/intent.md)).

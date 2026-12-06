# Spec: administrative area write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-06 |
| **Status** | Accepted in #149. Amended in the plan's review of 2026-12-06: etags name their row type. |
| **Intent** | None. This spec was written without one. |

This spec adds APIs that create, correct and delete administrative areas. It
follows the country writes
([`../archive/country-writes/spec.md`](../archive/country-writes/spec.md)),
which deferred areas to a later spec on the same pattern. The order of the
work goes in `plan.md`.

## Background

- `core.administrative_areas` has an identity ID, a `public_id`, a
  `country_id` (`NOT NULL`, referencing `countries`, `ON DELETE RESTRICT`),
  a `code` (`varchar(10)`), a `name` (`varchar(100)`),
  `system_updated_at` and `trace_id`. A code is unique within its country
  (`idx_administrative_areas_country_id_code`). Names aren't unique.
- Like `countries`, the table has no legal time, voiding or history twin.
  `core.touch_system_updated_at()` moves `system_updated_at` on every
  update.
- `address_attributes` references an area twice: `fk_administrative_area_id`,
  and `fk_country_id_administrative_area_id` on `(country_id,
  administrative_area_id)`, which makes an address's area belong to its
  country
  ([`../archive/address-area-country-constraint/spec.md`](../archive/address-area-country-constraint/spec.md)).
  Both are `ON DELETE RESTRICT`. `address_attributes_history` holds an
  `administrative_area_id` with no foreign key. No index covers
  `administrative_area_id` on either address table.
- **The area's code is in the built formatted address.** When a write
  leaves `formatted_address` unset, the writer builds `{lines}, {locality}
  {administrative area code} {postal code}`
  ([`../archive/address-writes/spec.md`](../archive/address-writes/spec.md#formatted-address)).
  The result is stored, and the writer can't tell a built string from one a
  caller sent. The country isn't in it, which is why the country writes
  could let `code` be corrected freely.
- Only loaders write the table today, by SQL. The public API reads it
  through `GetAdministrativeAreas` and an address's `administrative_area`.
- Areas have no names table. Addresses match an area by its code, and no
  API finds an area by name.

## Decisions

| Question | Decision |
|---|---|
| Scope | **Administrative areas only.** No names table and no aliases (such as "Fla."). |
| Callers | **An admin frontend**, for occasional fixes. Loaders keep using SQL, so no batch writes. |
| Placement | **`AddressesService`**, by the RPC placement rule. The writes go on the mesh `AddressesWriteService`. |
| Authorization | **The default policy allows any authenticated caller**, as for countries. This spec doesn't change `admin.rego`. |
| Verbs | **`CreateAdministrativeArea`, `CorrectAdministrativeArea`, `DeleteAdministrativeArea`.** With no legal time, only the system-time verbs apply. Without voiding, removal deletes the row. |
| History | **None.** The schema doesn't change. A correction overwrites the old value; `trace_id` and the gateway's request log say who made the last write. |
| Correctable fields | **`name` always. `code` and `country_id` only while the area is [unused](#unused).** A new code would leave stored formatted addresses built with the old one stale, and a new country would break the addresses' composite foreign key. Recoding or moving an area that addresses use stays a loader's job, in SQL. |
| Code format | **`^[A-Z0-9]+(-[A-Z0-9]+)*$`, 1 to 10 characters.** It takes USPS codes (`FL`, `AE`), ISO 3166-2 subdivision codes (`ON`, `13`, `ENG`) and the fixtures' `ZZ-FX`. It isn't checked against any list. Rows already stored aren't revalidated unless a correction names `code`. |
| Unknown country | **`InvalidArgument`**, as the address writes treat a referenced record that doesn't exist. |
| Concurrency | **An optional `etag` on `AdministrativeArea`**, encoding `system_updated_at`, checked by `CorrectAdministrativeArea` and `DeleteAdministrativeArea`. |
| Etag row type | **Every etag names the type of row it came from** (owner, in the plan's review). A token from another type of row is `InvalidArgument`, not compared. This covers address and country etags too; see [Etag](#etag). |
| US territories | **Out of scope.** An area `PR` under `US` and the country `PR` stay separate rows; nothing here ties them. |

## RPCs

Added to `civil.public.addresses.v1.AddressesService`:

```proto
rpc CreateAdministrativeArea(CreateAdministrativeAreaRequest) returns (CreateAdministrativeAreaResponse) {}
rpc CorrectAdministrativeArea(CorrectAdministrativeAreaRequest) returns (CorrectAdministrativeAreaResponse) {}
rpc DeleteAdministrativeArea(DeleteAdministrativeAreaRequest) returns (DeleteAdministrativeAreaResponse) {}
```

### Messages

```proto
// Existing message; gains `etag`.
message AdministrativeArea {
  string code = 1;
  string name = 2;
  string id = 3;
  string country_id = 4;
  // Opaque. Send it back on CorrectAdministrativeArea or
  // DeleteAdministrativeArea to fail if the area has changed since it was
  // read.
  string etag = 5;
}

// The writable fields of an administrative area.
message AdministrativeAreaFields {
  optional string code = 1;       // ^[A-Z0-9]+(-[A-Z0-9]+)*$, 1 to 10 characters
  optional string name = 2;       // 1 to 100 characters
  optional string country_id = 3; // UUID of a Country
}

message CreateAdministrativeAreaRequest {
  AdministrativeAreaFields fields = 1; // code, name and country_id required
}

message CreateAdministrativeAreaResponse {
  AdministrativeArea administrative_area = 1;
}

message CorrectAdministrativeAreaRequest {
  string administrative_area_id = 1;         // required, UUID
  AdministrativeAreaFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required: any of "code", "name", "country_id"
  optional string etag = 4;
}

message CorrectAdministrativeAreaResponse {
  AdministrativeArea administrative_area = 1;
}

message DeleteAdministrativeAreaRequest {
  string administrative_area_id = 1; // required, UUID
  optional string etag = 2;
}

message DeleteAdministrativeAreaResponse {}
```

`GetAdministrativeAreas` and an address's `administrative_area` return the
etag too. The mesh messages mirror the public ones without validation
rules.

The existing comment on `AdministrativeArea.country_id`, "Empty when no
country has been set for the area", is stale since `country_id` became
`NOT NULL`. This change drops it.

**Validation.** As well as the rules in the comments:
- `CorrectAdministrativeArea`'s mask may name only `code`, `name` and
  `country_id`. All three are `NOT NULL`, so a masked path left unset is
  `InvalidArgument`, not a clear.
- Strings are stored as sent, not trimmed.

### Unused

An area is **unused** when no row refers to it in:
- `address_attributes`, at any legal time, voided address or not;
- `address_attributes_history`. These rows have no foreign key, so without
  this check an old version of an address would point at an area that no
  longer exists, or one whose code or country has changed under it.

`DeleteAdministrativeArea`, and a correction that changes `code` or
`country_id`, run the same check. Each query stops at 10 rows, so a refusal
is quick. A check that passes scans both tables, as the country delete
does; the owner accepted that for countries
([`../archive/country-writes/plan.md`](../archive/country-writes/plan.md),
decision 1), and it holds here.

### Etag

The token encodes the area's `system_updated_at` and the type of row,
administrative area; the ID is in the request. When sent, the writer
locks the row (`SELECT … FOR UPDATE`) and compares. If it differs, the
write fails with `Aborted` and changes nothing. Without one, the last
write wins. Writes to the area's country don't make its etag stale.

**Etags name their row type.** Before this spec, a country's etag encoded
only a time, as an area's would. A country written in the same
transaction as an area, as the fixtures' `ZZ` and `ZZ-FX` are, would have
the same token, and either would pass the other's check. So the shared
etag format gains a row type, for every kind of etag:
- Tokens carry their type: address, country or administrative area.
  Every RPC that checks an etag fails one of another type with
  `InvalidArgument`, as it already does for an address etag sent to
  `CorrectCountry`.
- **The `v1.` format changes in place** (owner): civil-os is in alpha and
  no production workflow relies on etags yet. A token issued before the
  release is `InvalidArgument` afterwards; the caller reads the record
  again. Tokens are opaque, so `buf breaking` doesn't see the change.

### CreateAdministrativeArea

Inserts an `administrative_areas` row. Returns the area.
- An unknown `country_id`: `InvalidArgument`.
- A code already in use in that country: `AlreadyExists`, naming it. The
  same code in another country is fine.

Not safe to retry blindly, but a repeat fails with `AlreadyExists` on the
code, which the caller can treat as success.

### CorrectAdministrativeArea

Rewrites the masked fields. Returns the area.
- Unknown area: `NotFound`.
- A masked `code` or `country_id` that differs from the stored value,
  while the area isn't [unused](#unused): `FailedPrecondition`, naming up
  to 10 addresses of each kind that use it. Nothing changes, the `name` in
  the same request included. A masked value equal to the stored one isn't a
  change and skips the check, so a form that sends every field can still
  rename an area in use.
- An unknown `country_id`: `InvalidArgument`.
- A code in use by another area of the resulting country: `AlreadyExists`.
  That covers moving an area to a country that already has its code.
- Correcting `name` alone touches nothing else: the name isn't in the
  built formatted address.

### DeleteAdministrativeArea

Deletes the area.
- While it isn't [unused](#unused): `FailedPrecondition`, naming up to 10
  addresses of each kind. The database's `RESTRICT` covers
  `address_attributes` anyway; the writer checks first so the error can say
  what refers to it.
- Unknown area: `NotFound`, so a repeated delete fails that way.

### Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; the mask is missing, empty, names a path other than `code`, `name` or `country_id`, or names one left unset; the country doesn't exist; the etag isn't an administrative area's. |
| `NotFound` | The area is unknown. |
| `AlreadyExists` | A code in use in the area's country. |
| `Aborted` | The `etag` doesn't match the area's current version. |
| `FailedPrecondition` | Deleting an area, or changing its `code` or `country_id`, while an address refers to it. |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else. The cause is logged, not returned. |

The writer maps a unique violation on
`idx_administrative_areas_country_id_code` to `AlreadyExists`, by
constraint name, as it does for `idx_countries_code`. It maps a foreign-key
violation on `administrative_areas`' `fk_country_id` to `InvalidArgument`,
in case the country is deleted between the check and the write.

## Mesh, writer, reader and gateway

- **Mesh:** the three writes on `civil.mesh.addresses.v1.AddressesWriteService`.
- **Writer:** a new `administrative_areas.go` with the three handlers on the
  existing address server, sharing the country writes' helpers for UUIDs,
  masks, etags and unique violations where they fit. Each write runs in one
  transaction and sets `trace_id` on the row it writes.
- **Reader:** the etag on every `AdministrativeArea` it returns, from
  `GetAdministrativeAreas` and the address row (`internal/addressrow`).
- **Gateway:** the three handlers in a new `administrative_areas.go`; they
  need the writer client, as the address and country writes do.
- **Schema:** no change.
- **Deployments** must grant the writer's database role `INSERT`, `UPDATE`
  and `DELETE` on `administrative_areas`, and `SELECT` on `countries`,
  `address_attributes` and `address_attributes_history`. The reader needs
  nothing new. The implementation PR's body says so.

## Documentation

- `api/proto/public/README.md`: the three RPCs in the services table. The
  line in "Writes" that reference data has only system-time verbs covers
  them.
- `docs/architecture.md`: the writer also writes administrative areas.
- The country writes spec's "Out of scope" line on area writes points here.

## Release

`feat: add administrative area write APIs`. Every public change is
additive, so `buf breaking` passes and it's a minor release of the public
API.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), on the fixtures' `ZZ`
"Testland", whose area `ZZ-FX` "Fixture Province" fixture addresses use,
and a second country `ZY` "Otherland" that the test creates:

1. `CreateAdministrativeArea` with `ZZ`, `NU` "Unused Province" returns it
   with an ID and an etag, and `GetAdministrativeAreas` for `ZZ` then lists
   it. A second `NU` in `ZZ` is `AlreadyExists`; `NU` in `ZY` succeeds.
2. A code of `nu`, `""`, `-NU`, `NU-`, `N--U`, `N U` or 11 characters, a
   missing code, name or country, a name over 100 characters, or an
   unknown `country_id` is `InvalidArgument`, and nothing is written.
3. `CorrectAdministrativeArea` of `ZZ-FX`'s `name` succeeds, and fixture
   addresses read back with the new name. A mask with `code: ZZ-FX` and
   `country_id` of `ZZ` along with the new name, all unchanged, succeeds
   too.
4. Correcting `ZZ-FX`'s `code` to `ZZ-FY`, or its `country_id` to `ZY`, is
   `FailedPrecondition` naming fixture addresses, and nothing changes, a
   name in the same request included.
5. Correcting the unused `NU`'s code to `NV` succeeds. Moving it to `ZY`,
   which has an `NV` of its own, is `AlreadyExists`; after deleting `ZY`'s
   `NV`, the move succeeds and the area reads back with `ZY`'s ID.
   (Corrected in the implementation, as the plan's finding 7 says: `ZY`'s
   `NU` couldn't clash once the area was recoded.)
6. An area that only an address history row refers to can't be recoded or
   deleted: `FailedPrecondition`.
7. A mask with a path left unset, or with any path but `code`, `name` and
   `country_id`, is `InvalidArgument`.
8. An etag read before a correction is `Aborted` after it, on both
   `CorrectAdministrativeArea` and `DeleteAdministrativeArea`, and nothing
   changes. Correcting the area's country doesn't make it stale. No etag
   succeeds. The etag of `ZZ`, written in the same transaction as
   `ZZ-FX`, is `InvalidArgument` on `ZZ-FX`, and so is an address's; an
   area's etag is `InvalidArgument` on `CorrectCountry`.
9. `DeleteAdministrativeArea` of `ZZ-FX` is `FailedPrecondition`. Deleting
   the unused area succeeds, and a repeat is `NotFound`.
10. Every row written carries the request's `trace_id`, and
    `system_updated_at` moves on each correction.

And:

11. Reader integration tests: every `AdministrativeArea` read, from
    `GetAdministrativeAreas` and from an address, carries an etag that
    matches the writer's.
12. Gateway handler tests map each RPC, return `Unavailable` for the
    writes without a writer, and forward `traceparent`.
13. The e2e smoke tests create an area in `ZZ`, rename and recode it,
    see it in `GetAdministrativeAreas`, and delete it, through the gateway.

## Out of scope

- Recoding or moving an area that addresses use, and rebuilding the
  formatted addresses that would need. A loader does it in SQL. The intent
  on the country in the formatted address
  ([`../formatted-address-country/intent.md`](../formatted-address-country/intent.md))
  faces the same stale-string question for countries; if it settles on a
  rebuild, this rule can be revisited.
- Alternative names for areas, and finding an area by name.
- Tying the US territories' area and country forms together.
- History for the table, voiding, and undeleting.
- Batch writes, and moving loaders onto the API.
- A default policy that restricts these writes to admins.
- Checking codes against ISO 3166-2 or USPS lists.
- Request IDs for safe retries ([`../request-ids/intent.md`](../request-ids/intent.md)).

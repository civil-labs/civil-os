# Spec: land use and land use type write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-07 |
| **Status** | Draft. Follows the owner's decisions on the intent (#162). Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) |
| **Template** | [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md) |

This spec adds APIs that create, correct and delete land uses and land use
types. It also adds `core.name_key`, the name key that the improvement type
and affordance type writes will reuse
([`../improvement-type-writes/intent.md`](../improvement-type-writes/intent.md),
[`../affordance-type-writes/intent.md`](../affordance-type-writes/intent.md)).
The order of the work goes in `plan.md`.

## Background

- `core.land_uses` has `land_use_id` (identity), `public_id`, `legacy_id`,
  `land_use_type_id`, `code`, `name`, `description`, `system_updated_at`
  and `trace_id`. Only `name` is `NOT NULL`. `public_id`, `legacy_id` and
  `name` have unique indexes (`idx_land_uses_public_id`,
  `idx_land_uses_legacy_id`, `idx_land_uses_name`). `code` has no index.
- `core.land_use_types` has the same columns without `land_use_type_id`,
  and the same three unique indexes (`idx_land_use_types_*`).
- Neither table has legal time, voiding or a history twin. A `BEFORE
  UPDATE` trigger, `core.touch_system_updated_at()`, moves
  `system_updated_at` on every update.
- `parcel_attributes.land_use_id` is `NOT NULL` and refers to `land_uses`
  with `ON DELETE RESTRICT`, indexed by `idx_parcel_attributes_land_use_id`.
  `land_uses.land_use_type_id` refers to `land_use_types` with `ON DELETE
  RESTRICT`, and has no index. `parcel_attributes_history.land_use_id` has
  no foreign key and no index.
- `LandUsesService` has `GetLandUses` and `GetLandUseTypes`, served by the
  reader's mesh `LandUsesReadService`. Each returns every row in a map keyed
  by `id`, with no etag. A null `code`, `description` or type reads as `""`.
- The parcel writes look a land use up by its `public_id`, and a parcel
  read joins the land use live. Nothing stores a copy of a land use's name
  or code.
- The writer already has `rowReferrers` and `referrerGroup`, which the
  country and administrative area deletes use to name up to 10 referrers
  of each kind.
- Only loaders write these tables today, by SQL.

## Decisions

| Question | Decision |
|---|---|
| Scope | **Both tables.** Six writes, plus etags on the two reads. |
| Placement | **`LandUsesService`**, by the RPC placement rule. The writes go on a new mesh `LandUsesWriteService`, served by the writer. |
| Verbs | **`Create…`, `Correct…`, `Delete…`** for each table. With no legal time, only the system-time verbs apply. |
| History | **None.** The schema gains no history tables. A correction overwrites; `trace_id` and the gateway's request log say who made the last write. |
| Names | **Unique within each table by `core.name_key(name)`**: lower-cased, with whitespace trimmed from both ends. Inner whitespace, accents and punctuation are kept (owner, 2026-12-07). See [Name key](#name-key). |
| Stored names | **As sent**, like country names. The key decides uniqueness; it doesn't rewrite what's stored. |
| Codes | **Not unique** (owner, 2026-12-07). |
| `legacy_id` | **Set on create only**, and not returned by the reads. |
| Clearing | **A masked, unset `code`, `description` or `land_use_type_id` clears it.** `name` can't be cleared. A set field must not be empty. |
| Concurrency | **An optional `etag` on `LandUse` and `LandUseType`**, encoding `system_updated_at`, checked by corrections and deletes. |
| Deletes | **Refused while anything refers to the row**, naming up to 10 referrers per kind, history rows included. |
| Authorization | **No change** (owner, 2026-12-07). The default policy allows any authenticated caller; a deployment can restrict these methods in its own policy. |

## Name key

A new SQL function, in `schema.pg.hcl` next to `core.search_normalize`:

```hcl
function "name_key" {
  schema     = schema.core
  lang       = "sql"
  arg "input" {
    type = text
  }
  return     = text
  volatility = IMMUTABLE
  strict     = true
  parallel   = SAFE
  as         = "SELECT pg_catalog.lower(pg_catalog.regexp_replace(input, '^[[:space:]]+|[[:space:]]+$', '', 'g'))"
}
```

- "Whitespace" is `[[:space:]]`: spaces, tabs and line breaks, not just
  the spaces `btrim` removes by default.
- `"Retail"`, `"retail"` and `"  RETAIL\t"` share a key. `"Retail"` and
  `"Retail."`, `"Café"` and `"Cafe"`, and `"Single family"` and
  `"Single  family"` don't.
- Unlike `core.search_normalize`, it's not for searching. It only decides
  when two names are the same name.

### Schema change

In each of `land_uses` and `land_use_types`, the unique index on `name` is
replaced by a unique expression index on the key:

```hcl
index "idx_land_uses_name_key" {
  unique = true
  on {
    expr = "core.name_key(name)"
  }
}
```

`idx_land_uses_name` and `idx_land_use_types_name` are dropped. The new
indexes are `idx_land_uses_name_key` and `idx_land_use_types_name_key`.

Atlas can't see the function inside `expr`, so the function gets its own
earlier migration, as `core.search_normalize` did
(`docs/archive/parcel-search/plan.md`, step 1.2). The agent changes the HCL;
the owner runs `mise run db:diff` and `db:validate`.

**Existing clashes.** A deployment whose names already share a key fails
the index migration. Before it's applied, this query lists them; an
operator renames one of each pair by SQL first:

```sql
SELECT 'land_uses' AS tbl, lower(regexp_replace(name, '^[[:space:]]+|[[:space:]]+$', '', 'g')) AS key,
       array_agg(public_id::text || ' ' || quote_literal(name)) AS rows
FROM core.land_uses GROUP BY 2 HAVING count(*) > 1
UNION ALL
SELECT 'land_use_types', lower(regexp_replace(name, '^[[:space:]]+|[[:space:]]+$', '', 'g')),
       array_agg(public_id::text || ' ' || quote_literal(name))
FROM core.land_use_types GROUP BY 2 HAVING count(*) > 1;
```

The implementation PR's body carries the query, and the release notes say
loaders that insert a name clashing by key now fail with a unique
violation, as they already did for an exact match.

## RPCs

Added to `civil.public.landuses.v1.LandUsesService`:

```proto
rpc CreateLandUse(CreateLandUseRequest) returns (CreateLandUseResponse) {}
rpc CorrectLandUse(CorrectLandUseRequest) returns (CorrectLandUseResponse) {}
rpc DeleteLandUse(DeleteLandUseRequest) returns (DeleteLandUseResponse) {}
rpc CreateLandUseType(CreateLandUseTypeRequest) returns (CreateLandUseTypeResponse) {}
rpc CorrectLandUseType(CorrectLandUseTypeRequest) returns (CorrectLandUseTypeResponse) {}
rpc DeleteLandUseType(DeleteLandUseTypeRequest) returns (DeleteLandUseTypeResponse) {}
```

### Messages

```proto
// Existing message; gains `etag`.
message LandUse {
  string id = 1;
  string name = 2;
  string code = 3;               // "" when unset
  string description = 4;        // "" when unset
  string land_use_type_id = 5;   // "" when unset
  string land_use_type_name = 6; // "" when unset
  // Opaque. Send it back on CorrectLandUse or DeleteLandUse to fail if the
  // land use has changed since it was read.
  string etag = 7;
}

// Existing message; gains `etag`.
message LandUseType {
  string id = 1;
  string name = 2;
  string code = 3;        // "" when unset
  string description = 4; // "" when unset
  // Opaque. Send it back on CorrectLandUseType or DeleteLandUseType.
  string etag = 5;
}

// The writable fields of a land use.
message LandUseFields {
  optional string name = 1;             // 1 to 200 characters, not only whitespace
  optional string code = 2;             // 1 to 50 characters
  optional string description = 3;      // 1 to 2000 characters
  optional string land_use_type_id = 4; // UUID of an existing land use type
}

// The writable fields of a land use type.
message LandUseTypeFields {
  optional string name = 1;        // 1 to 200 characters, not only whitespace
  optional string code = 2;        // 1 to 50 characters
  optional string description = 3; // 1 to 2000 characters
}

message CreateLandUseRequest {
  LandUseFields fields = 1;       // name required
  optional string legacy_id = 2;  // 1 to 1000 characters
}

message CreateLandUseResponse {
  LandUse land_use = 1;
}

message CorrectLandUseRequest {
  string land_use_id = 1;                    // required, UUID
  LandUseFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required; paths from LandUseFields
  optional string etag = 4;
}

message CorrectLandUseResponse {
  LandUse land_use = 1;
}

message DeleteLandUseRequest {
  string land_use_id = 1; // required, UUID
  optional string etag = 2;
}

message DeleteLandUseResponse {}

message CreateLandUseTypeRequest {
  LandUseTypeFields fields = 1;  // name required
  optional string legacy_id = 2; // 1 to 1000 characters
}

message CreateLandUseTypeResponse {
  LandUseType land_use_type = 1;
}

message CorrectLandUseTypeRequest {
  string land_use_type_id = 1;               // required, UUID
  LandUseTypeFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required; paths from LandUseTypeFields
  optional string etag = 4;
}

message CorrectLandUseTypeResponse {
  LandUseType land_use_type = 1;
}

message DeleteLandUseTypeRequest {
  string land_use_type_id = 1; // required, UUID
  optional string etag = 2;
}

message DeleteLandUseTypeResponse {}
```

The read messages keep their shapes, so `buf breaking` passes. The mesh
messages mirror the public ones without validation rules.

**Validation.** As well as the rules in the comments:
- A mask may name only the paths of its `Fields` message, each once.
  A masked `name` left unset is `InvalidArgument`; any other masked path
  left unset clears the column.
- A `name` whose key is `""` (only whitespace) is `InvalidArgument`. The
  length rules count the name as sent.
- On create, unset fields stay null.

### Etag

Two new kinds in `internal/etag`, `KindLandUse` and `KindLandUseType`,
encoded with `EncodeVersion` from `system_updated_at`, as countries are.
When an etag is sent, the writer locks the row (`SELECT … FOR UPDATE`) and
compares. A mismatch is `Aborted` and changes nothing. An etag of another
kind is `InvalidArgument`. Without one, the last write wins.

Correcting a land use type doesn't change its land uses'
`system_updated_at`, so it doesn't make their etags stale, though their
`land_use_type_name` changes.

### CreateLandUse

Inserts a `land_uses` row and returns it, with its type's name.
- `land_use_type_id` that names no type: `InvalidArgument`, naming it.
- A name whose key matches another land use's: `AlreadyExists`, naming
  that land use's `id` and name.
- A `legacy_id` in use: `AlreadyExists`.

Not safe to retry blindly, but a repeat fails with `AlreadyExists` on the
name, which the caller can treat as success.

### CorrectLandUse

Rewrites the masked fields and returns the land use.
- Unknown land use: `NotFound`.
- The same errors as create for the type and the name. Changing only a
  name's case or surrounding whitespace is allowed: the key is unchanged,
  and the row doesn't clash with itself.
- Nothing stores a copy of the name, code or type, so nothing else is
  rewritten. Parcels read the new values at once.

### DeleteLandUse

Deletes the land use. `FailedPrecondition` while anything refers to it,
naming up to 10 parcels for each:
- a parcel attribute row, at any legal time, voided parcel or not, found
  through `idx_parcel_attributes_land_use_id`;
- a parcel attribute history row. These have no foreign key, so without
  this check an old version of a parcel would point at a land use that no
  longer exists.

The `RESTRICT` foreign key still covers a parcel row written after the
check: its violation maps to `FailedPrecondition` too. Unknown land use:
`NotFound`, so a repeated delete fails that way.

`parcel_attributes_history.land_use_id` has no index, so the history check
scans the table when nothing refers to the land use. Deletes are rare, so
this spec adds no index ([decision for the owner](#decisions-for-the-owner), 1).

### CreateLandUseType, CorrectLandUseType, DeleteLandUseType

As the land use RPCs, on `land_use_types`. Correcting a type's name changes
the `land_use_type_name` its land uses read back. Deleting a type is
`FailedPrecondition` while any land use has it, naming up to 10 land uses;
the `RESTRICT` foreign key covers one created after the check.

### Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; the mask is missing, empty, repeats a path or names an unknown one; a masked `name` is unset or keys to `""`; the type doesn't exist; an etag of the wrong kind. |
| `NotFound` | The land use or type is unknown. |
| `AlreadyExists` | A name whose key is in use; a `legacy_id` in use. |
| `Aborted` | The `etag` doesn't match the row's current version. |
| `FailedPrecondition` | Deleting a row something refers to. |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else. The cause is logged, not returned. |

The writer maps unique violations by constraint name
(`idx_land_uses_name_key`, `idx_land_uses_legacy_id` and the type
equivalents) to `AlreadyExists`, and foreign-key violations on delete to
`FailedPrecondition`, as the country writes do.

## Mesh, writer, reader and gateway

- **Mesh:** a new `civil.mesh.landuses.v1.LandUsesWriteService` with the six
  writes. `TestMeshServiceNames` accepts it by the naming rule.
- **Writer:** a new `land_uses.go` with a `LandUseServer`, registered in
  `newHandler`. Each write runs in one transaction and sets `trace_id`, as
  the other writes do. Deletes reuse `rowReferrers`.
- **Reader:** `GetLandUses` and `GetLandUseTypes` return the etag. Their
  queries gain `system_updated_at`; nothing else changes.
- **Gateway:** the six handlers in `land_uses.go`, which need the writer
  client and return `Unavailable` without one, as the other writes do.
- **Deployments** must grant the writer's database role `INSERT`, `UPDATE`
  and `DELETE` on `land_uses` and `land_use_types`, and `SELECT` on
  `parcel_attributes_history` if it lacks it. The reader needs nothing new.
  The implementation PR's body says so.

## Documentation

- `api/proto/public/README.md`: the six writes in the services table, and
  land uses in the "Writes" line on reference data with only system-time
  verbs. It explains the name key.
- `docs/architecture.md`: the writer also writes land uses.
- The improvement type and affordance type intents name `core.name_key` as
  the key they reuse once this spec merges; their specs cite this one.

## Release

`feat: add land use write APIs`. Every public change is additive, so `buf
breaking` passes and it's a minor release of the public API. The release
notes carry the clash query under the schema change.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), on the fixture types
Residential, Commercial and Vacant, and land uses Single family (`R100`),
Retail (`C200`) and Vacant lot (`V000`), which the fixture parcels use:

1. `CreateLandUse` "Mixed use" with type Commercial and code `M300` returns
   it with an ID, the type's name and an etag, and `GetLandUses` lists it.
   Without a type or code, those read as `""`.
2. Names `"retail"`, `" Retail "` and `"RETAIL\n"` are `AlreadyExists`,
   naming Retail. `"Retail."` and `"Retail  store"` are created. A name of
   `"   "`, or a missing name, is `InvalidArgument`, and so is a set but
   empty `code`.
3. An unknown `land_use_type_id` is `InvalidArgument`. A repeated
   `legacy_id` is `AlreadyExists`.
4. `CorrectLandUse` of Retail's name to `"RETAIL"` succeeds. Its name to
   `"single family"` is `AlreadyExists`. Masking `code` and
   `land_use_type_id` unset clears both. A mask with `name` unset, an
   unknown path or a repeated path is `InvalidArgument`.
5. An etag read before a correction is `Aborted` after it, on correct and
   delete, and nothing changes. A land use type's etag sent to a land use
   write is `InvalidArgument`. Without an etag, the write succeeds.
6. `DeleteLandUse` of Single family is `FailedPrecondition`, naming fixture
   parcels. A new land use given to a parcel by `CorrectParcel`, and then
   corrected away again, so that only a history row refers to it, is
   `FailedPrecondition` naming that parcel. A land use nothing refers to is
   deleted, and a repeat is `NotFound`.
7. The same for types: create, name-key clash, correction, etag, and
   delete. Deleting Residential is `FailedPrecondition`, naming Single
   family. A type nothing refers to is deleted.
8. Correcting Commercial's name changes the `land_use_type_name` that
   `GetLandUses` returns for Retail, without changing Retail's etag.
9. Every row written carries the request's `trace_id`, and
   `system_updated_at` moves on each correction.

And:

10. Migration test: after the migrations, `core.name_key` returns
    `"retail"` for `"  Retail\t"`, and inserting a land use named `"RETAIL"`
    by SQL fails on `idx_land_uses_name_key`.
11. Reader integration tests: every `LandUse` and `LandUseType` carries an
    etag that matches the writer's.
12. Gateway handler tests map each RPC, return `Unavailable` without a
    writer, and forward `traceparent`.
13. The e2e smoke tests create a land use type and a land use under it,
    correct both, read them back, and delete the land use and then the type,
    through the gateway.

## Out of scope

- Writes to improvement types and affordance types: their own specs, on
  this pattern and key.
- Merging land uses or repointing parcels from one to another.
- History, voiding and undeleting.
- Unique codes.
- Returning `legacy_id` from the reads, pagination, and single-item reads.
- Batch writes, and moving loaders onto the API.
- A default policy that restricts these writes.
- Request IDs for safe retries ([`../request-ids/intent.md`](../request-ids/intent.md)).

## Decisions for the owner

1. **No index for the history check.** A `DeleteLandUse` that succeeds
   scans `parcel_attributes_history`. The alternative is an index on
   `parcel_attributes_history.land_use_id`, which every parcel write then
   maintains. This spec proposes no index, as the country writes accepted.
2. **Length limits.** 200 characters for names, 50 for codes, 2000 for
   descriptions, and 1000 for `legacy_id` (as parcels use). The columns are
   `text`, so these limit only the API. Loader data longer than a limit
   still reads, but a correction must shorten it if the mask names it.
3. **Names stored as sent.** `" Retail "` is stored with its spaces. The
   alternative is trimming on write, which changes what the caller sent.

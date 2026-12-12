# Spec: affordance type write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. The [owner decisions](#owner-decisions) need the owner's answer first. |
| **Intent** | [`intent.md`](intent.md), as amended in #189 |
| **Template** | [`../archive/improvement-type-writes/spec.md`](../archive/improvement-type-writes/spec.md), which follows [`../archive/land-use-writes/spec.md`](../archive/land-use-writes/spec.md). This spec follows both except where it says otherwise |

This spec adds a new `AffordancesService` that reads, creates, corrects and
deletes affordance types. It replaces the check that makes type 1 the
zoning type with a property of each type. It reuses the land use writes'
name normalization, field rules, etags, error mapping and writer code, and
sets out only what differs. The order of the work goes in `plan.md`.

## Background

- `core.affordance_types` has `affordance_type_id` (identity, `GENERATED
  ALWAYS`), `public_id`, `name`, `system_updated_at` and `trace_id`. Only
  `public_id` has a unique index (`idx_affordance_types_public_id`). There
  is no `legacy_id`, `code` or `description`, and `name` has no index. The
  `BEFORE UPDATE` trigger `touch_affordance_types_system_updated_at` moves
  `system_updated_at`.
- `core.parcel_affordances` has `parcel_id`, a nullable `zoning_id`,
  `affordance_type_id`, legal time and a history twin, written by the
  `BEFORE UPDATE OR DELETE` trigger `record_parcel_affordances_history`.
  `fk_affordance_type_id` refers to `affordance_types` with `ON DELETE
  RESTRICT`. It is indexed by `parcel_id` only, not by type.
- `chk_require_origin` on `parcel_affordances` is
  `zoning_id IS NOT NULL OR affordance_type_id != 1`. The history table has
  no such check.
- `parcel_affordances_history.affordance_type_id` has no foreign key and no
  index. The history table is indexed by `parcel_affordance_id` and
  `parcel_id`.
- No RPC returns affordance types. `ParcelsService` returns a parcel's
  zoning IDs (`PARCEL_ATTRIBUTE_ZONING_ID`), joined through
  `parcel_affordances` without looking at the type.
- The writer's shared reference table code is in
  `services/database-writer/lookup_tables.go`: `lookupTable` with `create`,
  `correct` and `delete`, and `lookupFields` (`name`, `code`,
  `description`, and a land use's type). `create` always writes
  `legacy_id`. Constraint violations map through `lookupConstraintRules` in
  `errors.go`.
- Only `core.history_*` trigger functions may be `SECURITY DEFINER`:
  `TestDefinerFunctions` fails on any other.
- The fixtures have two types, prefix `41000000`: "Base zoning" (inserted
  first, so ID 1) and "Overlay". Every fixture affordance has Base zoning
  and a zoning.

## Decisions

| Question | Decision |
|---|---|
| Scope | **`GetAffordanceTypes` and three writes** on a new `AffordancesService`, and the schema change below. |
| Placement | **A new public package `civil.public.affordances.v1`** with `AffordancesService`, and mesh `civil.mesh.affordances.v1` with `AffordancesReadService` (reader) and `AffordancesWriteService` (writer). Parcel affordance reads and writes can join it later. |
| Verbs, history, clearing, concurrency, authorization | **As the land use writes:** `Create…`, `Correct…`, `Delete…`; no history; a masked, unset `code` or `description` clears it, `name` can't be cleared, and a set string must not be empty; an optional etag on corrections and deletes; no policy change. |
| Names | **Unique by `core.normalize_name(name)`, trimmed on write by `core.trim_space`**, as land uses and improvement types. Accents and punctuation count. |
| More columns | **Add `legacy_id`, `code` and `description`** (owner decision 1), as the other lookup tables have, with the same limits: 1000, 50 and 2000 characters. `legacy_id` is unique and set on create only; `code` isn't unique. The shared writer code then works unchanged. |
| The zoning type | **A new column, `requires_zoning boolean NOT NULL DEFAULT false`**, replaces `chk_require_origin`. Writable on create and correct, returned by the read. More than one type may set it. |
| Enforcement | **Two plain (`SECURITY INVOKER`) triggers** and a transaction-scoped advisory lock per type (owner decision 2). See [Enforcing requires_zoning](#enforcing-requires_zoning). |
| Backfill | **The migration sets `requires_zoning` on type 1 where it exists** (owner decision 3). |
| Type 1 | **No longer special.** It deletes like any other type. |
| Explicit IDs | **The writer moves the identity past the table's largest ID before each create** (owner decision 4). See [CreateAffordanceType](#createaffordancetype). |
| Deletes | **Refused while any affordance row refers to the type**, current or history, voided parcel or not, naming up to 10 parcels per kind. |
| Indexes for the checks | **None** (owner decision 5), as for land uses and improvement types. |
| Releases | **One.** The name functions shipped in v0.10.0, so the clash query runs on the release a deployment has now. |

## Schema change

### `affordance_types`

Four columns and two indexes:

```hcl
column "legacy_id" {
  type = text
  null = true
}
column "code" {
  type = text
  null = true
}
column "description" {
  type = text
  null = true
}
column "requires_zoning" {
  type    = boolean
  null    = false
  default = false
}

index "idx_affordance_types_legacy_id" {
  unique  = true
  columns = [column.legacy_id]
}
index "idx_affordance_types_name_unique" {
  unique = true
  on {
    expr = "core.normalize_name(name)"
  }
}
```

The columns go after `name`, as in the other lookup tables. Adding a
nullable column, or a `NOT NULL` one with a constant default, doesn't
rewrite the table.

### `parcel_affordances`

`chk_require_origin` is dropped. In its place, a trigger:

```hcl
trigger "check_parcel_affordances_requires_zoning" {
  on = table.parcel_affordances
  before {
    insert = true
    update = true
    delete = false
  }
  for = ROW
  execute {
    function = function.check_affordance_requires_zoning
  }
}
```

and on `affordance_types`:

```hcl
trigger "check_affordance_types_requires_zoning" {
  on = table.affordance_types
  before {
    insert = false
    update = true
    delete = false
  }
  for = ROW
  execute {
    function = function.check_affordance_type_requires_zoning
  }
}
```

Both functions are `plpgsql`, `SECURITY INVOKER`, in `core`, and qualify
every name they use, as the history functions do. They are described in
the next section.

### Enforcing `requires_zoning`

**On an affordance row** (`core.check_affordance_requires_zoning`), on
insert, and on update when `zoning_id` or `affordance_type_id` changes:

1. If `NEW.zoning_id` is set, return `NEW`.
2. Take `pg_catalog.pg_advisory_xact_lock_shared(<class>, NEW.affordance_type_id::int)`.
3. Read the type's `requires_zoning`. If true, raise `check_violation`
   with `CONSTRAINT = 'chk_affordance_requires_zoning'`,
   `TABLE = 'parcel_affordances'`, `SCHEMA = 'core'`, and a message naming
   the type. Otherwise return `NEW`.

**On a type** (`core.check_affordance_type_requires_zoning`), on update
when `requires_zoning` turns from false to true:

1. Take `pg_catalog.pg_advisory_xact_lock(<class>, NEW.affordance_type_id::int)`.
2. If any `parcel_affordances` row has the type and no zoning, raise
   `check_violation` with `CONSTRAINT = 'chk_affordance_type_requires_zoning'`,
   `TABLE = 'affordance_types'`, `SCHEMA = 'core'`.

`<class>` is one fixed integer, named in a comment on both functions. No
other code in civil-os takes advisory locks. Type IDs fit in `int`: a
type table with two billion rows isn't a case to design for, and the cast
fails loudly if it ever does.

**Why the lock.** Without it, a type turned to require a zoning and an
affordance row of that type without one could each commit after checking
the other. The shared lock lets affordance writes run together; the
exclusive one waits for them and makes them wait. Each check is its own
statement after the lock, so under `READ COMMITTED`, Postgres's default and
what the writer uses, it sees what the other committed. Under
`REPEATABLE READ` or `SERIALIZABLE` a check can miss a concurrent commit;
the spec doesn't guard that, and the function comments say so.

**Why not a row lock or a definer function.** Locking the type row with
`FOR SHARE` needs `UPDATE` on `affordance_types` for every role that
writes affordances. A `SECURITY DEFINER` function avoids the grant but adds
a definer function outside `core.history_*`, which `TestDefinerFunctions`
refuses. Advisory locks need no grant.

**Why not a composite foreign key** (copying `requires_zoning` onto each
affordance with `ON UPDATE CASCADE`). Turning a type's property on would
update every affordance row of the type, and each update writes a history
row and moves `system_updated_at`. A correction of a lookup table
shouldn't rewrite parcel history.

**What stays the same.** Every row `chk_require_origin` accepts or refuses
today is accepted or refused afterwards, once type 1 requires a zoning.
The history table, which never had the check, still doesn't.
`no_overlapping_zoning_affordance` is unchanged.

### Ordering and backfill

Atlas creates the new functions before the triggers that execute them.
`plpgsql` bodies aren't checked against tables when created, so the
order of the functions and the new columns doesn't matter.
`idx_affordance_types_name_unique` calls a function from an earlier
migration, so needs no `depends_on`.

The backfill isn't something Atlas can generate from HCL:

```sql
UPDATE core.affordance_types SET requires_zoning = true WHERE affordance_type_id = 1;
```

**The owner adds it by hand** to the generated migration, right after the
`ALTER TABLE` that adds the column, and rehashes (owner decision 3); the
agent never writes in `database/migrations`. The file runs in one
transaction (`atlas migrate apply`, `dev/migrate.sh` and
`testutil.ExecFiles` all do), so no committed state has
`chk_require_origin` dropped and type 1 unmarked. Placed there, the
`UPDATE` runs before `check_affordance_types_requires_zoning` exists, and
couldn't fail anyway: `chk_require_origin` guarantees every type 1 row has
a zoning. It fires `touch_affordance_types_system_updated_at`, so type 1's
etag changes.

**Existing clashes.** A deployment whose type names already normalize
alike fails the migration. This lists them, on any release from v0.10.0;
an operator renames one of each pair by SQL first:

```sql
SELECT core.normalize_name(name) AS normalized,
       array_agg(public_id::text || ' ' || quote_literal(name)) AS rows
FROM core.affordance_types GROUP BY 1 HAVING count(*) > 1;
```

## RPCs

New file `api/proto/public/civil/public/affordances/v1/affordances.proto`:

```proto
service AffordancesService {
  rpc GetAffordanceTypes(GetAffordanceTypesRequest) returns (GetAffordanceTypesResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }
  rpc CreateAffordanceType(CreateAffordanceTypeRequest) returns (CreateAffordanceTypeResponse) {}
  rpc CorrectAffordanceType(CorrectAffordanceTypeRequest) returns (CorrectAffordanceTypeResponse) {}
  rpc DeleteAffordanceType(DeleteAffordanceTypeRequest) returns (DeleteAffordanceTypeResponse) {}
}
```

### Messages

```proto
message AffordanceType {
  string id = 1;
  string name = 2;
  string code = 3;        // "" when unset
  string description = 4; // "" when unset
  // Whether an affordance of this type must name a zoning. A base zoning
  // type sets it; overlays and deed restrictions usually don't.
  bool requires_zoning = 5;
  // Opaque. Send it back on CorrectAffordanceType or DeleteAffordanceType
  // to fail if the type has changed since it was read.
  string etag = 6;
}

message GetAffordanceTypesRequest {}

message GetAffordanceTypesResponse {
  map<string, AffordanceType> affordance_types = 1; // keyed by id
}

// The writable fields of an affordance type.
message AffordanceTypeFields {
  optional string name = 1;        // 1 to 200 characters, not only whitespace
  optional string code = 2;        // 1 to 50 characters
  optional string description = 3; // 1 to 2000 characters
  optional bool requires_zoning = 4;
}

message CreateAffordanceTypeRequest {
  AffordanceTypeFields fields = 1; // required; name required
  optional string legacy_id = 2;   // 1 to 1000 characters
}

message CreateAffordanceTypeResponse {
  AffordanceType affordance_type = 1;
}

message CorrectAffordanceTypeRequest {
  string affordance_type_id = 1;             // required, UUID
  AffordanceTypeFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required; paths from AffordanceTypeFields
  optional string etag = 4;
}

message CorrectAffordanceTypeResponse {
  AffordanceType affordance_type = 1;
}

message DeleteAffordanceTypeRequest {
  string affordance_type_id = 1; // required, UUID
  optional string etag = 2;
}

message DeleteAffordanceTypeResponse {}
```

The map, as `GetLandUseTypes` and `GetImprovementTypes` return, has no
pagination: the table holds a handful of rows. The mesh package mirrors the
messages without validation rules. Everything is new, so `buf breaking`
passes.

Validation is the land use spec's, plus: a masked `requires_zoning` left
unset is `InvalidArgument` ("requires_zoning can't be cleared"); on create,
an unset `requires_zoning` is false.

### Etag

A new kind, `KindAffordanceType` (9), encoded with `EncodeVersion` from
`system_updated_at`, checked as for land uses. The migration's backfill
moves type 1's etag once.

### GetAffordanceTypes

Served by the reader's `AffordancesReadService`. Selects every row with
`COALESCE(code, '')`, `COALESCE(description, '')`, `requires_zoning` and
`system_updated_at`. `legacy_id` isn't returned.

### CreateAffordanceType

Inserts a row and returns it. In the transaction, before the insert, the
writer:

1. Locks the table: `LOCK TABLE core.affordance_types IN SHARE ROW
   EXCLUSIVE MODE`. That serializes creates with each other and with any
   other insert, update or delete of a type, but not with reads or foreign
   key checks from `parcel_affordances`.
2. Moves the identity past the largest ID when it's behind:

   ```sql
   SELECT pg_catalog.setval(pg_catalog.pg_get_serial_sequence('core.affordance_types', 'affordance_type_id'), m)
   FROM (SELECT max(affordance_type_id) AS m FROM core.affordance_types) t
   WHERE m >= (SELECT last_value FROM core.affordance_types_affordance_type_id_seq);
   ```

   (`setval` isn't rolled back with the transaction. Moving forward is
   harmless.)

A row inserted at an explicit ID (`OVERRIDING SYSTEM VALUE`) leaves the
identity behind it; without this step, the next create fails on the
primary key. Loaders can insert that way at any time, so the writer checks
on every create rather than once in the migration.

A name that normalizes like another type's is `AlreadyExists`, naming that
type. A `legacy_id` in use is `AlreadyExists`.

### CorrectAffordanceType

Rewrites the masked fields and returns the type. An unknown type is
`NotFound`. A name clash is as on create.

Turning `requires_zoning` on while any `parcel_affordances` row of the type
has no zoning is `FailedPrecondition`, naming up to 10 such parcels. The
writer checks first, after taking the type's exclusive advisory lock, so
it can name them; `chk_affordance_type_requires_zoning` is the backstop.
Turning it off always succeeds. Only current rows count: the history table
never had the rule.

### DeleteAffordanceType

Deletes the type. `FailedPrecondition` while anything refers to it, naming
up to 10 parcels for each kind of referrer:

- **a parcel affordance**: a `parcel_affordances` row has the type, at any
  legal time, voided parcel or not;
- **an old version of a parcel affordance**: a `parcel_affordances_history`
  row has it. Each parcel is probed through
  `idx_parcel_affordances_history_parcel_id`, stopping at 11.

Neither has an index on the type, so a delete reads the whole table or
every parcel (owner decision 5). The `RESTRICT` foreign key covers an
affordance written after the check. An unknown type is `NotFound`. Type 1
is deleted like any other.

### Errors

As the land use spec's table, for one table, with these rows in
`lookupConstraintRules`:

| SQLSTATE | Table | Constraint | Code |
|---|---|---|---|
| 23505 | | `idx_affordance_types_name_unique` | `AlreadyExists` |
| 23505 | | `idx_affordance_types_legacy_id` | `AlreadyExists` |
| 23503 | `parcel_affordances` | `fk_affordance_type_id` | `FailedPrecondition` |
| 23514 | `affordance_types` | `chk_affordance_type_requires_zoning` | `FailedPrecondition` |

`chk_affordance_requires_zoning` isn't mapped: no API writes affordances
yet.

## Mesh, writer, reader and gateway

- **Mesh:** `AffordancesReadService` (`GetAffordanceTypes`) and
  `AffordancesWriteService` (the three writes). `TestMeshServiceNames`
  accepts both.
- **Writer:**
  - `lookupFields` gains `requiresZoning *bool`, handled in `masked`,
    `columns`, `setNames`, and the column lists of `create` and `correct`.
    Land uses and improvement types never set it.
  - `lookupTable` gains an optional `beforeCreate` hook (the lock and
    identity step) and `beforeCorrect` hook (the `requires_zoning` check).
    Other tables leave them nil.
  - A new `affordance_types.go` defines the table, an `AffordanceServer`
    with the three handlers, and `readAffordanceType`, registered in
    `newHandler`.
- **Reader:** a new `affordances.go` with `AffordanceServer` and
  `GetAffordanceTypes`.
- **Gateway:** a new `AffordanceServer` with the reader client, and the
  writer client when `DBWriterHost` is set; the writes through
  `forwardWrite`. `TestPublicRPCs` covers the four RPCs.
- **Deployments** grant the writer's role `INSERT`, `UPDATE` and `DELETE`
  on `core.affordance_types`; `SELECT` and `UPDATE` on
  `core.affordance_types_affordance_type_id_seq` (for `setval`); and
  `SELECT` on `core.parcels`, `core.parcel_affordances` and
  `core.parcel_affordances_history`. The reader needs `SELECT` on
  `core.affordance_types`, which it may already have. The triggers run as
  the caller, so any role that writes `parcel_affordances` without a
  zoning needs `SELECT` on `core.affordance_types`, and any role that
  turns a type's `requires_zoning` on needs `SELECT` on
  `core.parcel_affordances`. The foreign key's own check runs as the
  table owner and doesn't imply either. Advisory locks need no grant. The
  implementation PR's body and the release notes list them.

## Fixtures

"Base zoning" is inserted with `requires_zoning = true`, and the comment
about ID 1 goes. "Overlay" keeps the default.

## Documentation

- `api/proto/public/README.md`: a row for `civil.public.affordances.v1`
  `AffordancesService`, and affordance types in the bullet on reference
  data with only system-time writes, noting `requires_zoning`.
- `docs/architecture.md`: the reader serves `AffordancesReadService` and
  the writer `AffordancesWriteService`.

## Release

`feat: add affordance type write APIs`. Every public change is additive.
The release notes carry:

- the clash query;
- that `chk_require_origin` is gone, and type 1 keeps the rule through
  `requires_zoning`;
- that a loader which creates the zoning type must set
  `requires_zoning = true`, or its affordances lose the check;
- that a loader inserting a name that normalizes like an existing one now
  fails with a unique violation.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), on the fixture types
Base zoning and Overlay:

1. `CreateAffordanceType` "Variance" with code `VAR` returns it with an
   ID, `requires_zoning` false and an etag, and `GetAffordanceTypes` lists
   it. Without a code or description, those read as `""`.
2. Names `"base ZONING"`, `" Base zoning "` and `"Base zoning"` followed by
   a no-break space are `AlreadyExists`, naming Base zoning. `"Base
   zoning."` is created. A name of `"   "`, or a missing name, is
   `InvalidArgument`. A repeated `legacy_id` is `AlreadyExists`.
3. After a type is inserted by SQL with `OVERRIDING SYSTEM VALUE` at an ID
   above the identity, `CreateAffordanceType` succeeds.
4. `CorrectAffordanceType` renames Overlay, and the read shows the new name
   and etag. Masking `code` and `description` unset clears both. A masked,
   unset `name` or `requires_zoning`, an unknown path or a repeated path is
   `InvalidArgument`.
5. Turning `requires_zoning` on for Overlay while a fixture parcel has an
   Overlay affordance with no zoning (inserted by SQL) is
   `FailedPrecondition` naming that parcel, and changes nothing. With every
   Overlay affordance zoned, it succeeds.
6. A stale etag is `Aborted` on correct and delete, and nothing changes. A
   land use type's etag is `InvalidArgument`.
7. `DeleteAffordanceType` of Base zoning is `FailedPrecondition`, naming
   fixture parcels. A type referred to only by a history row (given to an
   affordance by SQL and then moved back) is `FailedPrecondition` naming
   that parcel. A type nothing refers to is deleted, and a repeat is
   `NotFound`. A type 1 that nothing refers to is deleted.
8. Every row written carries the request's `trace_id`.
9. The land use and improvement type writer tests pass unchanged.

Migration and schema tests:

10. Inserting a `parcel_affordances` row with no zoning by SQL fails with
    `chk_affordance_requires_zoning` when its type requires a zoning,
    whatever the type's ID, and succeeds when it doesn't, including for
    type 1 once it doesn't.
11. Updating a type's `requires_zoning` to true by SQL fails with
    `chk_affordance_type_requires_zoning` while an affordance of it has no
    zoning.
12. Concurrency: with one transaction holding an uncommitted zoning-less
    affordance of a type, a second that turns the type's
    `requires_zoning` on waits, and fails once the first commits.
13. On a database migrated to the release before this one, with "Base
    zoning" at ID 1 and a zoning-less affordance of another type, the new
    migration leaves type 1 with `requires_zoning` true and the other
    false, and inserting a zoning-less affordance of type 1 still fails.
14. Inserting an affordance type named `"BASE ZONING"` by SQL fails on
    `idx_affordance_types_name_unique`.
15. `TestDefinerFunctions` passes: neither new function is a definer.

And:

16. Reader integration tests: `GetAffordanceTypes` returns both fixture
    types with `requires_zoning` and an etag that matches the writer's.
17. Gateway handler tests map each RPC, return `Unavailable` for writes
    without a writer, forward `traceparent`, and reject invalid requests
    before the mesh.
18. The e2e smoke tests list, create, correct, read back and delete an
    affordance type through the gateway.

## Out of scope

- Reads and writes of parcel affordances.
- Returning affordance types from parcel reads.
- Merging types, or repointing affordances.
- History, voiding and undeleting types.
- Unique codes.
- Moving the identity of other lookup tables after explicit-ID inserts.
- Guarding `requires_zoning` under `REPEATABLE READ` or `SERIALIZABLE`.
- A default policy that restricts these writes.

## Owner decisions

To be answered by the owner before this spec merges.

1. **Add `legacy_id`, `code` and `description` now.** The migration happens
   anyway, the other lookup tables have them, and the shared `create`
   writes `legacy_id` unconditionally. The alternative is a fourth
   variant of the shared code for a table without them.
2. **Triggers with an advisory lock**, not a row lock (needs a grant on
   every affordance writer), a definer function (breaks
   `TestDefinerFunctions`), a composite foreign key (rewrites parcel
   history on a type correction) or no enforcement (the intent's
   fallback).
3. **The owner hand-adds the backfill `UPDATE` to the generated
   migration** and rehashes. The alternative, an operator step in the
   release notes, leaves type 1 unchecked between the migration and that
   step, which breaks the intent's constraint that no deployment loses the
   rule in the migration.
4. **The writer moves the identity on every create, under a table lock.**
   It needs `UPDATE` on the sequence. Moving it once in the migration
   would miss later explicit-ID inserts.
5. **No index on `affordance_type_id`** in `parcel_affordances` or its
   history. Deletes and turning `requires_zoning` on read the table; both
   are rare. Every affordance write would maintain an index.

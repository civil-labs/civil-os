# Spec: neighborhood write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Decisions were made by the owner in the brainstorms and question rounds of 2026-12-14, except those marked *proposed*, which the owner reviews in this PR. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md), as amended 2026-12-14 |
| **Templates** | [`../archive/land-use-writes/spec.md`](../archive/land-use-writes/spec.md) for neighborhoods and definitions; [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md#the-write-pattern) for assignments |
| **Supersedes** | The closed spec PR #209, written before the intent made neighborhoods legal-only |

This spec makes every neighborhood definition legal, ties each
neighborhood to one definition, and adds write APIs for neighborhoods,
definitions and the assignments that put a parcel in a neighborhood.
Neighborhoods and definitions have no legal time, so they follow the
system-time pattern of the land use writes. Assignments follow the
legal-time write pattern. Rules those templates state aren't repeated
here. The order of the work goes in `plan.md`.

## Background

- **`core.neighborhoods`:** `public_id`, a unique optional `legacy_id`, and
  a `NOT NULL` `name` that's unique by exact match (`idx_neighborhoods_name`).
  No link to a definition: any definition can use any neighborhood.
- **`core.neighborhood_definitions`:** the same columns, plus `is_legal`.
  Its unique index on `(neighborhood_definition_id, is_legal)` is the
  target of the assignments' composite foreign key.
- **`core.parcel_neighborhood_definitions`:** each row puts a parcel in a
  neighborhood under a definition.
  - **Columns:** `parcel_id`, `neighborhood_id`, `neighborhood_definition_id`,
    `is_legal` and a nullable `legal_valid_range`.
  - **Constraints:** `chk_legal_must_have_time`; an exclusion constraint
    against overlapping legal rows per parcel and definition;
    `idx_unique_non_legal_parcel_neighborhood`; `ON DELETE RESTRICT`
    foreign keys, one of them on `(neighborhood_definition_id, is_legal)`.
- **History:** all three tables have history twins, and triggers that copy
  every updated or deleted row. The twins of definitions and assignments
  copy `is_legal`. The twins have no foreign keys.
- **Reads:**
  - `GetNeighborhoodDefinitions` returns `is_legal`.
    `GetNeighborhoods` returns, for each neighborhood,
    `neighborhood_definition_ids`: the definitions that assign a
    non-voided parcel to it. Its definition filter matches on that list.
    Neither returns an etag.
  - A parcel read returns `neighborhood_id` under a requested definition:
    the row whose range contains `legal_as_of`, or has none.
- **The parcel cascade** (`parcel_cascade.go`) trims a parcel's assignment
  rows with `is_legal` set, out of the time a parcel retire or boundary
  move removes.
- **Fixtures:** definition 1, 'Fixture districts', is legal, with North
  Fixture (parcels 1–9, and 10 from 2023) and South Fixture (11–20, and 10
  until 2023). Definition 2, 'Fixture market areas', isn't legal. Unused
  Fixture has no assignment. Parcel 1's life starts in 2024, parcel 20 is
  voided and parcel 21 has no assignment.

## Decisions

| Question | Decision |
|---|---|
| Kinds of definition | **Legal only.** `is_legal` goes from definitions, assignments and their history twins. Every assignment has a `legal_valid_range`, history rows too. |
| Non-legal data | **Dropped**, history rows included, before the migration ([Migration](#migration)). Assessment neighborhoods become modeling input sets ([`../modeling-runs/intent.md`](../modeling-runs/intent.md)). |
| Neighborhoods and definitions | **A neighborhood belongs to one definition**, set on create and never changed. Every assignment's neighborhood belongs to the assignment's definition, which the database enforces. |
| The assignment table | **Renamed `core.parcel_neighborhoods`**, with its history twin, columns and constraints to match. It keeps `neighborhood_definition_id`, a copy of its neighborhood's definition that the composite foreign key keeps true: the exclusion constraint needs it to allow one neighborhood per parcel and definition at a time. |
| Getting existing rows linked | **One release, with a reload.** Before migrating, operators delete every assignment and neighborhood and every non-legal definition. The migration adds the link `NOT NULL`, and loaders reload, keeping public_ids. |
| Names | **Unique by `core.normalize_name`**: a neighborhood's within its definition, a definition's across all definitions. Stored trimmed by `core.trim_space`, 1 to 200 characters, as in the land use writes. |
| A definition code | **None.** The job that packages a definition as a modeling input set is given its column name. |
| `Neighborhood.neighborhood_definition_ids` | **Replaced by a single `neighborhood_definition_id`.** |
| Removed fields' numbers | **Reused, not reserved.** The API is alpha, so a client built against the old messages misreading fields 3 is accepted. |
| An assignment recorded in error | **Deleted, not voided.** The history trigger keeps copies. No voiding migration. |
| Assign by polygon | **Out of scope**, in [`../neighborhood-polygon-assignment/intent.md`](../neighborhood-polygon-assignment/intent.md). |
| Full coverage | **Not required.** A parcel may have no neighborhood under a definition. |
| Deletes | **Refused while anything refers to the row.** A definition, while it has neighborhoods. A neighborhood, while a current assignment row refers to it, naming up to 10 parcels. History rows don't count: an old assignment finds a deleted neighborhood in `core.neighborhoods_history` (owner, 2026-12-15). |
| Live references | **An assignment's parcel must exist and not be voided** (`NotFound` otherwise), and a write that adds legal time must keep it inside the parcel's life. |
| `legacy_id` | **Set on create only**, at most 1,000 characters, `AlreadyExists` when in use. Not returned by reads. |
| Etags | **Three new kinds:** `neighborhood` and `neighborhood_definition`, encoding `system_updated_at` as the land use etags do; `parcel_neighborhood`, encoding the row's legal start and version as the legal-time etags do. |
| Authorization | **No change.** The default policy allows any authenticated caller to write. |
| Release | **`feat!`.** `is_legal` and the definition list leave the public API. |
| Assignment field mask | *Proposed:* **none.** An assignment row has one value, `neighborhood_id`, which is always required. A mask would only ever name that one field. |
| Naming the definition on create | *Proposed:* **`CreateParcelNeighborhood` names the neighborhood only.** The neighborhood fixes the definition. The other assignment writes name the timeline, parcel and definition, and take a neighborhood where they set one, which must belong to that definition. |
| Creating where rows exist | *Proposed:* **`AlreadyExists`.** `CreateParcelNeighborhood` starts a timeline. If the parcel already has a row under the definition, the caller uses `Change`. |
| Existing rows outside a parcel's life | *Proposed:* **not checked until a write adds time around them**, as the party writes do. |
| Locks | *Proposed:* **an assignment write locks the parcel's identity row `FOR UPDATE`**, so it serializes with every parcel write, the cascade included, and the neighborhood `FOR KEY SHARE`, so a delete of it waits. |

## RPCs

Added to `civil.public.neighborhoods.v1.NeighborhoodsService`:

```proto
// Neighborhoods and definitions: system time only.
rpc CreateNeighborhood(CreateNeighborhoodRequest) returns (CreateNeighborhoodResponse) {}
rpc CorrectNeighborhood(CorrectNeighborhoodRequest) returns (CorrectNeighborhoodResponse) {}
rpc DeleteNeighborhood(DeleteNeighborhoodRequest) returns (DeleteNeighborhoodResponse) {}
rpc CreateNeighborhoodDefinition(CreateNeighborhoodDefinitionRequest) returns (CreateNeighborhoodDefinitionResponse) {}
rpc CorrectNeighborhoodDefinition(CorrectNeighborhoodDefinitionRequest) returns (CorrectNeighborhoodDefinitionResponse) {}
rpc DeleteNeighborhoodDefinition(DeleteNeighborhoodDefinitionRequest) returns (DeleteNeighborhoodDefinitionResponse) {}

// Assignments: one parcel's timeline under one definition.
rpc GetParcelNeighborhoodsByParcelId(GetParcelNeighborhoodsByParcelIdRequest) returns (GetParcelNeighborhoodsByParcelIdResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
}
rpc CreateParcelNeighborhood(CreateParcelNeighborhoodRequest) returns (CreateParcelNeighborhoodResponse) {}
rpc CorrectParcelNeighborhood(CorrectParcelNeighborhoodRequest) returns (CorrectParcelNeighborhoodResponse) {}
rpc ChangeParcelNeighborhood(ChangeParcelNeighborhoodRequest) returns (ChangeParcelNeighborhoodResponse) {}
rpc RetireParcelNeighborhood(RetireParcelNeighborhoodRequest) returns (RetireParcelNeighborhoodResponse) {}
rpc DeleteParcelNeighborhood(DeleteParcelNeighborhoodRequest) returns (DeleteParcelNeighborhoodResponse) {}
rpc MoveParcelNeighborhoodBoundary(MoveParcelNeighborhoodBoundaryRequest) returns (MoveParcelNeighborhoodBoundaryResponse) {}
rpc RemoveParcelNeighborhoodBoundary(RemoveParcelNeighborhoodBoundaryRequest) returns (RemoveParcelNeighborhoodBoundaryResponse) {}
```

**Placement.** The assignment RPCs name a parcel and return assignment
rows. By the RPC placement rule
(`docs/archive/reverse-lookups-by-returned-type/spec.md`), a link record
belongs to the side the request doesn't name, so they live on
`NeighborhoodsService`, not `ParcelsService`.

### Messages

```proto
// Changed messages. Removed fields' numbers are reused, not reserved.
message NeighborhoodDefinition {
  string id = 1;
  string name = 2;
  string etag = 3;  // was is_legal
}
message Neighborhood {
  string id = 1;
  string name = 2;
  string neighborhood_definition_id = 3;  // was the repeated neighborhood_definition_ids
  string etag = 4;
}

message NeighborhoodFields {
  optional string name = 1;  // 1 to 200 characters after trimming
}

message NeighborhoodDefinitionFields {
  optional string name = 1;  // 1 to 200 characters after trimming
}

message CreateNeighborhoodRequest {
  string neighborhood_definition_id = 1; // required; fixed for the neighborhood's life
  NeighborhoodFields fields = 2;         // name required
  optional string legacy_id = 3;         // at most 1,000 characters
}
message CreateNeighborhoodResponse { Neighborhood neighborhood = 1; }

message CorrectNeighborhoodRequest {
  string neighborhood_id = 1;
  NeighborhoodFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required, non-empty
  optional string etag = 4;
}
message CorrectNeighborhoodResponse { Neighborhood neighborhood = 1; }

message DeleteNeighborhoodRequest {
  string neighborhood_id = 1;
  optional string etag = 2;
}
message DeleteNeighborhoodResponse {}

// CreateNeighborhoodDefinitionRequest (fields = 1, legacy_id = 2),
// CorrectNeighborhoodDefinitionRequest and DeleteNeighborhoodDefinitionRequest,
// with their responses, mirror the neighborhood messages with
// NeighborhoodDefinitionFields.

// One assignment row: a parcel in a neighborhood under a definition.
message ParcelNeighborhood {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;
  string etag = 4;  // parcel_neighborhood
  optional google.protobuf.Timestamp legal_valid_from = 5; // unset: unbounded below
  optional google.protobuf.Timestamp legal_valid_to = 6;   // unset: open
}

message GetParcelNeighborhoodsByParcelIdRequest {
  repeated string parcel_ids = 1;                    // 1 to 100 unique UUIDs
  optional string neighborhood_definition_id = 2;    // every definition when unset
  optional google.protobuf.Timestamp legal_as_of = 3; // defaults to now
}
message GetParcelNeighborhoodsByParcelIdResponse {
  // The rows that apply at legal_as_of, ordered by parcel_id, then
  // neighborhood_definition_id. Unknown and voided parcels are left out.
  repeated ParcelNeighborhood parcel_neighborhoods = 1;
}

message CreateParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_id = 2;                   // fixes the definition
  google.protobuf.Timestamp effective_from = 3; // required; the row runs from it, open
}

message CorrectParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;                         // the corrected value
  optional google.protobuf.Timestamp legal_as_of = 4; // defaults to now
  optional string etag = 5;
}

message ChangeParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;
  google.protobuf.Timestamp effective_from = 4; // required
  optional string etag = 5;
}

message RetireParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  google.protobuf.Timestamp effective_to = 3;   // required
  optional string etag = 4;
}

message DeleteParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  optional string etag = 3; // kind checked, row ignored
}

message MoveParcelNeighborhoodBoundaryRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  google.protobuf.Timestamp boundary = 3;  // required
  google.protobuf.Timestamp move_to = 4;   // required
  optional string etag = 5;
}

message RemoveParcelNeighborhoodBoundaryRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  google.protobuf.Timestamp boundary = 3;  // required
  Keep keep = 4;
  optional string etag = 5;
}

// Whose neighborhood spans the range when two adjacent rows merge.
enum Keep {
  KEEP_UNSPECIFIED = 0;
  KEEP_EARLIER = 1;
  KEEP_LATER = 2;
}

message CreateParcelNeighborhoodResponse  { ParcelNeighborhood parcel_neighborhood = 1; }
message CorrectParcelNeighborhoodResponse { ParcelNeighborhood parcel_neighborhood = 1; } // the corrected row
message ChangeParcelNeighborhoodResponse  { ParcelNeighborhood parcel_neighborhood = 1; } // the new row from T
message RetireParcelNeighborhoodResponse  { ParcelNeighborhood parcel_neighborhood = 1; } // the row that now ends at T
message DeleteParcelNeighborhoodResponse {}
message MoveParcelNeighborhoodBoundaryResponse   { repeated ParcelNeighborhood parcel_neighborhoods = 1; } // ordered by legal_valid_from
message RemoveParcelNeighborhoodBoundaryResponse { ParcelNeighborhood parcel_neighborhood = 1; }
```

A write's `ParcelNeighborhood` is read at a time inside the written row:
its `legal_valid_from`, or for a row unbounded below, the request's legal
time.

### Validation

protovalidate: UUIDs on every ID; legal times bounded as in the reads;
names 1 to 200 characters; `legacy_id` at most 1,000; etags at most 1,000;
`keep` a defined value. The mesh messages mirror the public ones without
validation rules.

In the writer:

- Names are trimmed by `core.trim_space` and must still be 1 to 200
  characters. A masked `name` left unset is `InvalidArgument`.
- A mask may name only its `Fields` message's paths, each once.

## Neighborhoods and definitions

These six writes follow `CreateLandUse`, `CorrectLandUse` and
`DeleteLandUse`.

- **Create** inserts the row and returns it with its etag.
  - A name that normalizes like another row's is `AlreadyExists`, naming
    that row's `id` and name. For a neighborhood, only rows in the same
    definition count: two definitions can each have a "North Fixture".
  - A `legacy_id` in use is `AlreadyExists`.
  - A neighborhood's unknown definition is `InvalidArgument`.
- **Correct** rewrites the masked fields.
  - A change of case only is allowed: a row doesn't clash with itself.
  - Nothing stores a copy of a name, so nothing else is rewritten.
  - A neighborhood's definition isn't a field, so it can't be corrected.
- **Delete** removes the row.
  - A definition is `FailedPrecondition` while it has neighborhoods,
    naming up to 10. Their assignments all belong to it, so they need no
    check of their own.
  - A neighborhood is `FailedPrecondition` while a current assignment row
    refers to it, voided parcel or not, naming up to 10 parcels.
  - Assignment history rows don't block a delete. They keep the deleted
    neighborhood's ID, and the neighborhood's own history twin keeps its
    row, so an old record finds its reference there. That is what the
    history tables are for (owner, 2026-12-15).
  - The `RESTRICT` foreign keys cover a row added after the check.

## Assignments

An assignment timeline is the rows of one parcel under one definition.
Every verb is the address template's, over that timeline:

| RPC | Template |
|---|---|
| `CreateParcelNeighborhood` | one open row from `effective_from`, as `CreateAddress` |
| `CorrectParcelNeighborhood` | rewrites the row at `legal_as_of`, as `CorrectAddress` |
| `ChangeParcelNeighborhood` | splits or reopens, as `ChangeAddress` |
| `RetireParcelNeighborhood` | ends the row containing T, as `RetireAddress` steps 1–3 and 5 |
| `DeleteParcelNeighborhood` | deletes every row of the timeline |
| `MoveParcelNeighborhoodBoundary` | as `MoveAddressBoundary` |
| `RemoveParcelNeighborhoodBoundary` | as `RemoveAddressBoundary` |

### Rules

- **The parcel:** unknown or voided is `NotFound`.
- **The definition:** unknown is `NotFound`.
- **The neighborhood:** unknown is `InvalidArgument`. On `Correct` and
  `Change`, one that belongs to another definition is `InvalidArgument`,
  naming its definition. The composite foreign key backs this up.
- **Inside the parcel's life:** where a write adds legal time, the
  parcel's attribute rows must cover it, checked with `uncovered` as a
  parcel geometry row is. Otherwise `FailedPrecondition`, naming the first
  interval outside the parcel's life. The writes that add time are:
  - a create, over `[effective_from, ∞)`;
  - a reopening change, over the new row;
  - a boundary move, over the time a row gains;
  - a boundary removal, over the time the kept row gains.

  A correction and a split change no bounds, so they aren't checked.
- **No ownership-style check on shrinking.** Nothing depends on an
  assignment's legal time, so a retire, delete or boundary move that
  uncovers time is never refused for it.
- **The first start:** removing a timeline's first start is
  `FailedPrecondition`, as for addresses: move it instead.
- **Delete:** deletes every row of the timeline in one statement. The
  history trigger copies each one. A timeline with no rows is `NotFound`,
  so a repeated delete fails that way.
- **The parcel cascade is unchanged** except for its `is_legal` filter,
  which goes: it now trims every assignment row.

### Reads

- **`GetParcelNeighborhoodsByParcelId`** returns, for each requested
  parcel that exists and isn't voided, the row under each definition (or
  the one requested) whose range contains `legal_as_of`. A definition the
  parcel has no row under at that time is left out. Served by the reader's
  `NeighborhoodsReadService`.
- **`GetNeighborhoodDefinitions`** gains `etag` and loses `is_legal`.
- **`GetNeighborhoods`** gains `etag` and `neighborhood_definition_id`, and
  loses `neighborhood_definition_ids`. Its filter returns the
  definition's neighborhoods, used or not, where it used to return the
  ones the definition had assigned a parcel to.
- **Parcel reads** drop the `legal_valid_range IS NULL` branch of their
  neighborhood join, and their field descriptions stop distinguishing
  legal definitions.

### Etags

- **`neighborhood` and `neighborhood_definition`:** `EncodeVersion` from
  `system_updated_at`, checked under `SELECT … FOR UPDATE` as the land use
  writes do. A mismatch is `Aborted`.
- **`parcel_neighborhood`:** `Encode` from the row's legal start and
  `system_updated_at`, checked by the shared timeline code as the address
  template says.
- **`DeleteParcelNeighborhood`** checks the etag's kind and ignores its
  row, as `VoidParty` does.
- **Kinds:** an etag of another kind is `InvalidArgument`.

### Concurrency

Every assignment write locks the parcel's identity row `FOR UPDATE`, and
the neighborhood `FOR KEY SHARE` (*proposed*, see [Decisions](#decisions)).

- **Parcel writes:** they lock the parcel row too, so a parcel retire
  can't cut the life an assignment write just checked.
- **Neighborhood deletes** wait for any assignment write in progress. A
  definition delete is refused while the neighborhood exists, so the
  definition needs no lock of its own.

### Retries

As in the templates. `CreateNeighborhood`, `CreateNeighborhoodDefinition`
and `CreateParcelNeighborhood` aren't safe to retry blindly. A repeat
fails with `AlreadyExists`, which the caller can treat as success.

## Schema

In `database/schema/schema.pg.hcl`:

- **`core.neighborhood_definitions`** and its twin lose `is_legal`, and
  the definitions table loses `idx_neighborhood_definitions_id_is_legal`.
  `idx_neighborhood_definitions_name` is replaced by
  `idx_neighborhood_definitions_name_unique` on
  `core.normalize_name(name)`.
- **`core.neighborhoods`** gains `neighborhood_definition_id bigint NOT
  NULL`, with an `ON DELETE RESTRICT` foreign key to the definitions and
  an index. `idx_neighborhoods_name` is replaced by
  `idx_neighborhoods_definition_name_unique` on
  `(neighborhood_definition_id, core.normalize_name(name))`. A unique
  index on `(neighborhood_id, neighborhood_definition_id)` is the target
  of the assignments' composite key.
- **`core.neighborhoods_history`** gains `neighborhood_definition_id`,
  **nullable**: rows copied before this change have none. The history
  trigger copies it.
- **`core.parcel_neighborhood_definitions` is renamed
  `core.parcel_neighborhoods`**, and its twin
  `core.parcel_neighborhoods_history`. Atlas generates this as a drop of
  the old tables and a create of the new ones, so every assignment and its
  history is lost. The owner accepted that on 2026-12-15: the API is alpha,
  and no deployment's data needs keeping. With the tables:
  - the identity columns become `parcel_neighborhood_id` and
    `parcel_neighborhood_history_id`;
  - the indexes, constraints, trigger and history function named after
    the table take its new name, and the exclusion constraint becomes
    `no_overlapping_parcel_neighborhoods`;
  - `history_immutable` lists the renamed twin.

  The changes below use the new names.
- **`core.parcel_neighborhoods`:**
  - `is_legal` goes, with `chk_legal_must_have_time`,
    `idx_unique_non_legal_parcel_neighborhood` and the composite foreign
    key to the definitions.
  - `legal_valid_range` becomes `NOT NULL`. The exclusion constraint loses
    its `WHERE`.
  - The plain foreign key on `neighborhood_id` becomes a composite one on
    `(neighborhood_id, neighborhood_definition_id)` to the neighborhoods.
    The foreign key on `neighborhood_definition_id` alone stays, as does
    the column: the exclusion constraint on `(parcel_id,
    neighborhood_definition_id, legal_valid_range)` can't look through to
    the neighborhood.
- **`core.parcel_neighborhoods_history`** has no `is_legal`, and its
  `legal_valid_range` is `NOT NULL`.
- **The history trigger functions** of definitions and assignments stop
  copying `is_legal`, and the neighborhoods' starts copying
  `neighborhood_definition_id`.

`core.normalize_name` already exists. The owner generates the migration.
Agents don't run Atlas.

## Migration

The change is two generated migrations, applied in order, each in its own
transaction:

1. **Drop** the old assignment tables and their history function. It
   comes first because the old table's composite foreign key uses
   `neighborhood_definitions.is_legal`, which the second drops.
2. **Everything else:** definitions, neighborhoods, and the new assignment
   tables.

They take no data steps. Before them, operators clear the rows the second
can't take, and the loaders reload afterwards. Where a step is skipped,
the second migration fails and changes nothing. The first has already
applied by then, and the deployment stays between them until the step is
done and the migrations are run again:

| Left behind | The second migration fails on |
|---|---|
| any neighborhood | `ADD COLUMN … NOT NULL` on `core.neighborhoods` |
| two definitions whose names normalize alike | `idx_neighborhood_definitions_name_unique` |

A non-legal definition would pass the migration silently and become
legal. The script deletes them by `is_legal`, before the column goes.

**Before migrating**, in one transaction, as the database owner. The
script uses the old schema's names, and runs before the first migration:

```sql
BEGIN;
-- Assignments first: they refer to neighborhoods. The first migration
-- drops their tables, history included.
DELETE FROM core.parcel_neighborhood_definitions;
DELETE FROM core.neighborhoods;
DELETE FROM core.neighborhood_definitions WHERE NOT is_legal;
-- Non-legal definition history, including copies the delete above made.
-- history_immutable refuses every delete, so it's off for this one.
ALTER TABLE core.neighborhood_definitions_history DISABLE TRIGGER history_immutable;
DELETE FROM core.neighborhood_definitions_history WHERE NOT is_legal;
ALTER TABLE core.neighborhood_definitions_history ENABLE TRIGGER history_immutable;
COMMIT;
```

The script must be run by the owner of the definitions' history table,
the only role that can turn its trigger off.

On a deployment where the first migration has already applied, the first
`DELETE` names a table that's gone: leave it out.

Then this lists definition names that would clash, and an operator renames
one of each pair first:

```sql
SELECT core.normalize_name(name) AS normalized,
       array_agg(public_id::text || ' ' || quote_literal(name)) AS rows
FROM core.neighborhood_definitions GROUP BY 1 HAVING count(*) > 1;
```

**After migrating**, loaders insert neighborhoods with their definition,
then assignments, each with a range. They reuse the neighborhoods' public
IDs, so clients' references keep working. Legal definitions keep theirs.

The release notes and the implementing PR's body carry both scripts.

## Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; a bad mask; a masked `name` left unset; a name that trims to nothing; an etag of the wrong kind; an unknown neighborhood on an assignment write, or one in another definition; an unknown definition on `CreateNeighborhood`; `move_to` equals `boundary`; `keep` missing where required or given where not allowed. |
| `NotFound` | An unknown neighborhood or definition on its own writes; an unknown or voided parcel, or an unknown definition, on an assignment write; a delete of a timeline with no rows. |
| `AlreadyExists` | A name that normalizes like another in its scope; a `legacy_id` in use; creating an assignment where the timeline has rows. |
| `Aborted` | The `etag` doesn't match. |
| `FailedPrecondition` | Deleting a definition with neighborhoods, or a neighborhood in use; a row outside the parcel's life; the address template's timeline cases (no row at T, T at a row's start, a later row, emptying a row, the first start). |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else, logged and not returned. |

The writer maps unique violations on the two `name_unique` indexes and the
two `legacy_id` indexes to `AlreadyExists`, and `RESTRICT` violations on
delete to `FailedPrecondition`, as the land use writes do.

## Mesh, reader, writer and gateway

- **Mesh:**
  - The mesh `Neighborhood` and `NeighborhoodDefinition` follow the public
    changes.
  - `NeighborhoodsReadService` gains `GetParcelNeighborhoodsByParcelId`.
  - A new `NeighborhoodsWriteService` serves the thirteen writes.
    `TestMeshServiceNames` accepts it by the naming rule.
- **Reader:** the changed reads and the new one.
- **Writer:**
  - **Neighborhoods and definitions:** a new `neighborhoods.go`.
  - **Assignments:** a new `parcel_neighborhoods.go`, using the shared
    timeline code over the rows of one parcel and one definition.
  - **Shared code:** the timeline keys a record's rows by one owner column
    today, and gains a way to key them by two. The plan says how.
  - **The cascade:** its `is_legal` filter goes, and its table entry
    takes the new names.
- **Every query** on the old table names, in the reader, the parcel row
  code, the cascade, the fixtures and the tests, takes the new ones.
- **Gateway:** the fourteen new handlers. The writes go through
  `forwardWrite`.
- **Grants:** beyond what the writer has, its role needs:
  - `INSERT`, `UPDATE` and `DELETE` on `core.neighborhoods`,
    `core.neighborhood_definitions` and `core.parcel_neighborhoods`;
  - `SELECT` on `core.parcel_neighborhoods_history`.

  The migration drops the old tables and creates new ones, so grants on
  the old tables don't carry over. Unless a deployment's default
  privileges cover new tables, the reader needs `SELECT` on both new
  tables, and the writer `SELECT` and `UPDATE` on `core.parcel_neighborhoods`
  for the parcel cascade, granted again after the migration.

  The implementation PRs list them.
- **Fixtures** (`database/fixtures/synthetic.sql`, `internal/testutil`):
  - Definition 2 becomes 'Fixture wards'.
  - Its neighborhoods are Fixture Ward A (the old Fixture Market Area,
    same public ID) and a new North Fixture (5), which shares its name with
    definition 1's.
  - Unused Fixture belongs to definition 1.
  - Definition 2 puts parcels 1–5 in Fixture Ward A from 2020, parcel 6 in
    it over `[2020, 2023)`, and parcel 7 in its North Fixture from 2020.
  - Definition 1 is unchanged.

## Documentation

- `api/proto/public/README.md`:
  - the services table row for `NeighborhoodsService`, without `is_legal`;
  - the neighborhoods walk-through: every definition is dated, and a
    neighborhood belongs to one definition;
  - a "Writes" entry: neighborhoods and definitions follow the land use
    pattern, and assignments the legal-time pattern.
- `docs/architecture.md`: the writer's neighborhood writes.

## Release

`feat!`. `buf breaking` flags the removed and reused fields of
`NeighborhoodDefinition` and `Neighborhood`, and nothing else. The breaking PR's body
carries a `BEGIN_COMMIT_OVERRIDE` block, since squash merges drop
footers, and the migration scripts above.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), each checking the
history rows and `trace_id` of what it writes:

1. **Create a neighborhood.** `CreateNeighborhood` "East Fixture" under
   definition 1 returns it with its definition and an etag, and
   `GetNeighborhoods` lists it.
   - `"  north fixture "` under definition 1 is `AlreadyExists`, naming
     definition 1's North Fixture.
   - `"South Fixture"` under definition 2 succeeds.
   - `" West Fixture\t"` is stored as `"West Fixture"`.
   - A name of spaces is `InvalidArgument`, as is an unknown definition.
   - A repeated `legacy_id` is `AlreadyExists`.
2. **Correct a neighborhood.** Correcting definition 1's North Fixture to
   `"NORTH FIXTURE"` succeeds.
   - To `"south fixture"` is `AlreadyExists`.
   - To `"Fixture Ward A"`, a name only definition 2 uses, succeeds.
   - An etag read before the correction is `Aborted`, and nothing changes.
   - A definition etag is `InvalidArgument`.
3. **Delete a neighborhood.**
   - Deleting definition 1's North Fixture is `FailedPrecondition`, naming
     parcels.
   - Unused Fixture is deleted, and a repeat is `NotFound`.
   - A new neighborhood that only a history row refers to is deleted, and
     `core.neighborhoods_history` keeps it. To set that up, a parcel is
     assigned to it and then corrected away.
4. **Definitions.**
   - Create "Fixture school zones"; `"fixture districts"` is
     `AlreadyExists`.
   - Deleting definition 1 is `FailedPrecondition`, naming its
     neighborhoods. The new definition, with none, is deleted.
5. **Create an assignment.**
   - Parcel 21 in definition 1's Unused Fixture from 2021 gives one row
     `[2021, ∞)` under definition 1 with an etag; a second create is
     `AlreadyExists`.
   - From 2019 is `FailedPrecondition`, naming `[2019, 2020)`, outside
     parcel 21's life.
   - Voided parcel 20 is `NotFound`, and an unknown neighborhood is
     `InvalidArgument`.
6. **Correct an assignment.** Correcting parcel 10 under definition 1 at
   2021 to Unused Fixture rewrites only `[2020, 2023)`. Correcting it to
   Fixture Ward A is `InvalidArgument`, naming definition 2.
7. **Change an assignment.** Changing parcel 3 under definition 1 at 2024
   to South Fixture gives North Fixture over `[2020, 2024)` and South
   Fixture from 2024. Parcel 3's row under definition 2 is untouched.
8. **Retire and reopen.**
   - Retiring parcel 3 under definition 1 at 2025 ends the row, and the
     new read at 2025 returns only its definition 2 row.
   - A change at 2026 reopens it.
9. **Boundaries.**
   - Moving parcel 10's 2023 boundary to 2022 moves both rows.
   - Removing it with `KEEP_LATER` leaves one row, North Fixture, from 2020.
   - Moving parcel 21's first start from 2021 to 2019, after criterion 5,
     is `FailedPrecondition`, naming `[2019, 2020)`.
10. **Delete an assignment.**
    - Deleting parcel 10's timeline under definition 1 deletes both rows,
      and history keeps both.
    - A parcel read under definition 1 then has no `neighborhood_id`.
    - A repeat is `NotFound`.
11. **The parcel cascade.** `RetireParcel` of parcel 21 at 2026 ends the
    assignment from criterion 5 at 2026. `RetireParcel` of parcel 7 trims
    its definition 2 row too.
12. **Etags.** A parcel etag sent to an assignment write is
    `InvalidArgument`. The template's stale-token and wrong-row cases hold.
13. **Migration tests.**
    - By SQL: a neighborhood without a definition, an assignment without a
      range, an assignment to a neighborhood of another definition, a
      second `"NORTH FIXTURE"` in definition 1, and a definition named
      `"FIXTURE DISTRICTS"` each fail.
    - A `"North Fixture"` inserted in a new definition succeeds.
    - The pre-migration script, run on the old schema with the old
      fixtures, leaves no row the migration fails on. *(How this runs
      against the old schema is the plan's question.)*
14. **Reader integration tests.**
    - Every `Neighborhood` and `NeighborhoodDefinition` carries an etag
      that matches the writer's, and every `Neighborhood` its definition.
    - `GetNeighborhoods` filtered by definition 1 includes Unused Fixture,
      and filtered by definition 2 gives its two neighborhoods.
    - `GetParcelNeighborhoodsByParcelId` for parcels 6, 10 and 20:
      - at 2022, it gives parcel 6 under both definitions and parcel 10
        South Fixture `[2020, 2023)`;
      - at 2024, it gives parcel 6 only under definition 1 and parcel 10
        North Fixture;
      - parcel 20 is left out;
      - filtering by definition 2 gives only definition 2's rows.
15. **Gateway handler tests.** They map each RPC, return `Unavailable`
    without a writer, forward `traceparent`, and check that the public and
    mesh `Keep` match.
16. **e2e smoke test.** It moves a parcel to another neighborhood with
    `ChangeParcelNeighborhood` and reads both versions back. It creates,
    corrects and deletes a neighborhood and a definition.

## Out of scope

- Assigning by polygon
  ([`../neighborhood-polygon-assignment/intent.md`](../neighborhood-polygon-assignment/intent.md)).
- Assessment neighborhoods and packaging definitions as input sets
  ([`../modeling-runs/intent.md`](../modeling-runs/intent.md)).
- Neighborhood geometry, nesting and a definition code.
- Moving a neighborhood to another definition.
- Requiring every parcel to have a neighborhood under a definition.
- Voiding assignments, neighborhoods or definitions.
- Batch writes and re-drawing a definition, which stay loads.
- Returning `legacy_id` from reads, and pagination.
- Authorization policy changes.

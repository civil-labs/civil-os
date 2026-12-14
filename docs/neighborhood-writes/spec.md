# Spec: neighborhood write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Decisions were made by the owner in the brainstorm of 2026-12-14, except those marked *proposed*, which the owner reviews in this PR. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) |
| **Templates** | [`../archive/land-use-writes/spec.md`](../archive/land-use-writes/spec.md) for neighborhoods and definitions; [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md#the-write-pattern) for legal assignments |

This spec adds write APIs for neighborhoods, neighborhood definitions, and
the assignments that put a parcel in a neighborhood under a definition.
Neighborhoods and definitions have no legal time, so they follow the
system-time pattern of the land use writes. Assignments under a legal
definition follow the legal-time write pattern. Rules those templates
state aren't repeated here. The order of the work goes in `plan.md`.

## Background

- **`core.neighborhoods`:** `public_id`, a unique optional `legacy_id`, and
  a `NOT NULL` `name` that's unique by exact match (`idx_neighborhoods_name`).
- **`core.neighborhood_definitions`:** the same columns, plus `is_legal`.
  Its unique index on `(neighborhood_definition_id, is_legal)` is the
  target of the assignments' composite foreign key. `name` has the same
  exact-match unique index (`idx_neighborhood_definitions_name`).
- **`core.parcel_neighborhood_definitions`:** each row puts a parcel in a
  neighborhood under a definition.
  - **Columns:** `parcel_id`, `neighborhood_id`, `neighborhood_definition_id`,
    `is_legal` and a nullable `legal_valid_range`.
  - **Constraints:**
    - `chk_legal_must_have_time` requires a range when `is_legal`.
    - An exclusion constraint stops a parcel's legal rows under one
      definition from overlapping.
    - `idx_unique_non_legal_parcel_neighborhood` allows one non-legal row
      per parcel and definition.
    - Every foreign key is `ON DELETE RESTRICT`. The one on
      `(neighborhood_definition_id, is_legal)` keeps each row's flag equal
      to its definition's.
- **History:** all three tables have history twins, and triggers that copy
  every updated or deleted row and move `system_updated_at`. The twins
  have no foreign keys.
- **Reads:**
  - **Reads that change:** `NeighborhoodsService` has
    `GetNeighborhoodDefinitions` and `GetNeighborhoods`, without etags.
    `Neighborhood.neighborhood_definition_ids` lists the definitions that
    assign a non-voided parcel to it.
  - **Reads that stay:** a parcel read returns `neighborhood_id` under a
    requested definition. A row applies at `t` when its range contains
    `t` or is null, so a non-legal row with a range is honoured like a
    legal one (`docs/archive/neighborhoods-api-fixes/spec.md`). Nothing
    returns an assignment's bounds or an etag.
- **The parcel cascade:** `RetireParcel` and `MoveParcelBoundary` trim a
  parcel's legal assignments out of the time they remove, and refuse when
  a row would be emptied or split.
- **Fixtures:**
  - Neighborhoods: North Fixture (1), South Fixture (2), Fixture Market
    Area (3) and Unused Fixture (4).
  - Definition 1, 'Fixture districts', is legal. It puts parcels 1–9 in
    North Fixture and 11–20 in South Fixture from 2020. Parcel 10 is in
    South Fixture until 2023 and in North Fixture from then.
  - Definition 2, 'Fixture market areas', isn't legal. It puts parcels 1–5
    in neighborhood 3 with no range, parcel 6 in neighborhood 3 over
    `[2020, 2023)`, and parcel 7 in North Fixture.
  - Parcel 1's life starts in 2024. Parcel 20 is voided. Parcel 21 has no
    assignment.

## Decisions

| Question | Decision |
|---|---|
| Are neighborhoods per definition? | **No: they stay shared.** Any definition can use any neighborhood, as today. A neighborhood-to-definition link would need existing rows backfilled, which an HCL-only migration can't do. Schemes that want the same label use distinct names. |
| Names | **Unique by `core.normalize_name`**, across all neighborhoods and across all definitions, replacing the exact-match indexes. Stored trimmed by `core.trim_space`, 1 to 200 characters, as in the land use writes. |
| A legal assignment recorded in error | **Deleted, not voided.** `DeleteParcelNeighborhood` deletes the parcel's rows under the definition, and the history trigger keeps copies. No voiding migration. Assignments are link rows with no identity row, like ownership. |
| Assignment API shape | **One verb set for both kinds of definition**, on the timeline of one parcel under one definition. A non-legal definition accepts only the verbs without legal time ([Assignments](#assignments)). |
| Assign by polygon | **Out of scope**, in its own intent, [`../neighborhood-polygon-assignment/intent.md`](../neighborhood-polygon-assignment/intent.md). |
| Full coverage | **Not required.** A parcel may have no neighborhood under a definition, as the constraints allow. |
| `is_legal` | **Correctable only while the definition has no assignments.** The composite foreign key refuses a flip otherwise; the writer checks first and reports `FailedPrecondition`. |
| Deletes | **Refused while anything refers to the row**, in a current or a history assignment row, voided parcel or not, naming up to 10 parcels. |
| Live references | **An assignment's parcel must exist and not be voided** (`NotFound` otherwise), and a legal row must lie inside the parcel's life where a write adds legal time. |
| `legacy_id` | **Set on create only**, at most 1,000 characters, `AlreadyExists` when in use. Not returned by reads. |
| Etags | **Three new kinds:** `neighborhood` and `neighborhood_definition`, encoding `system_updated_at` as the land use etags do; `parcel_neighborhood`, encoding the row's legal start and version as the legal-time etags do. |
| Authorization | **No change.** The default policy allows any authenticated caller to write. |
| Assignment field mask | *Proposed:* **none.** An assignment row has one value, `neighborhood_id`, which is always required: an assignment is ended by `Retire` or `Delete`, never by clearing it. A mask would only ever name that one field. |
| Creating where rows exist | *Proposed:* **`AlreadyExists`.** `CreateParcelNeighborhood` starts a timeline. If the parcel already has a row under the definition, the caller uses `Change` (legal) or `Correct` (non-legal). |
| Existing rows outside a parcel's life | *Proposed:* **not checked until a write adds time around them**, as the party writes do. Fixture parcel 1's district row starts in 2020, before the parcel, and stays readable. |
| Locks | *Proposed:* **an assignment write locks the parcel's identity row `FOR UPDATE`**, so it serializes with every parcel write, the cascade included. It locks the definition and the neighborhood `FOR KEY SHARE`, so a delete of either, or an `is_legal` flip, waits for it. |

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
// Existing messages; each gains an etag (system time).
message NeighborhoodDefinition { /* id = 1, name = 2, is_legal = 3 */ string etag = 4; }
message Neighborhood { /* id = 1, name = 2, neighborhood_definition_ids = 3 */ string etag = 4; }

message NeighborhoodFields {
  optional string name = 1;  // 1 to 200 characters after trimming
}

message NeighborhoodDefinitionFields {
  optional string name = 1;  // 1 to 200 characters after trimming
  optional bool is_legal = 2; // false when unset on create
}

message CreateNeighborhoodRequest {
  NeighborhoodFields fields = 1;  // name required
  optional string legacy_id = 2;  // at most 1,000 characters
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

// CreateNeighborhoodDefinitionRequest, CorrectNeighborhoodDefinitionRequest
// and DeleteNeighborhoodDefinitionRequest, with their responses, mirror the
// neighborhood messages with NeighborhoodDefinitionFields.

// One assignment row: a parcel in a neighborhood under a definition.
message ParcelNeighborhood {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;
  string etag = 4;  // parcel_neighborhood
  // The row's bounds. Both unset for a row with no range, which applies at
  // every time: the usual non-legal row.
  optional google.protobuf.Timestamp legal_valid_from = 5;
  optional google.protobuf.Timestamp legal_valid_to = 6;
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
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;
  // Required for a legal definition: the row runs from it, open. Must be
  // unset for a non-legal one: the row has no range.
  optional google.protobuf.Timestamp effective_from = 4;
}

message CorrectParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;                         // the corrected value
  optional google.protobuf.Timestamp legal_as_of = 4; // legal: defaults to now; non-legal: must be unset
  optional string etag = 5;
}

message ChangeParcelNeighborhoodRequest {   // legal definitions only
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  string neighborhood_id = 3;
  google.protobuf.Timestamp effective_from = 4; // required
  optional string etag = 5;
}

message RetireParcelNeighborhoodRequest {   // legal definitions only
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  google.protobuf.Timestamp effective_to = 3;   // required
  optional string etag = 4;
}

message DeleteParcelNeighborhoodRequest {
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  optional string etag = 3; // non-legal: the row's; legal: kind checked, row ignored
}

message MoveParcelNeighborhoodBoundaryRequest {   // legal definitions only
  string parcel_id = 1;
  string neighborhood_definition_id = 2;
  google.protobuf.Timestamp boundary = 3;  // required
  google.protobuf.Timestamp move_to = 4;   // required
  optional string etag = 5;
}

message RemoveParcelNeighborhoodBoundaryRequest { // legal definitions only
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
time. A non-legal row is read as it is.

### Validation

protovalidate: UUIDs on every ID; legal times bounded as in the reads;
names 1 to 200 characters; `legacy_id` at most 1,000; etags at most 1,000;
`keep` a defined value. The mesh messages mirror the public ones without
validation rules.

In the writer:

- Names are trimmed by `core.trim_space` and must still be 1 to 200
  characters. A masked `name` left unset is `InvalidArgument`.
- A masked `is_legal` left unset is `InvalidArgument`: it can't be null.
- A mask may name only its `Fields` message's paths, each once.

## Neighborhoods and definitions

These six writes follow `CreateLandUse`, `CorrectLandUse` and
`DeleteLandUse`.

- **Create** inserts the row and returns it with its etag.
  - A name that normalizes like another row's in the same table is
    `AlreadyExists`, naming that row's `id` and name.
  - A `legacy_id` in use is `AlreadyExists`.
  - A definition's `is_legal` defaults to false.
- **Correct** rewrites the masked fields.
  - A change of case only is allowed: a row doesn't clash with itself.
  - Masking `is_legal` with a different value is `FailedPrecondition`
    while the definition has any current assignment row, naming up to 10
    of their parcels. With no assignments, the flip is allowed.
  - Nothing stores a copy of a name, so nothing else is rewritten.
- **Delete** removes the row. It's `FailedPrecondition` while an assignment
  row refers to it, current or in history, voided parcel or not, naming up
  to 10 parcels. The `RESTRICT` foreign keys cover a row added after the
  check.
  - The history twin has no index on `neighborhood_id` or
    `neighborhood_definition_id`, so a delete that succeeds scans it.
    Deletes are rare. Like the land use writes, this spec adds no index.

## Assignments

An assignment timeline is the rows of one parcel under one definition. The
writes name the parcel and the definition, and act on that timeline.

### Kinds

| RPC | Legal definition | Non-legal definition |
|---|---|---|
| `CreateParcelNeighborhood` | needs `effective_from`; one open row from it | needs no `effective_from`; one row with no range |
| `CorrectParcelNeighborhood` | rewrites the row at `legal_as_of` | rewrites the one row, whatever its range; `legal_as_of` must be unset |
| `ChangeParcelNeighborhood` | splits or reopens, as `ChangeAddress` | `FailedPrecondition` |
| `RetireParcelNeighborhood` | ends the row containing T, as `RetireAddress` steps 1–3 and 5 | `FailedPrecondition` |
| `DeleteParcelNeighborhood` | deletes every row of the timeline | deletes the row |
| `MoveParcelNeighborhoodBoundary` | as `MoveAddressBoundary` | `FailedPrecondition` |
| `RemoveParcelNeighborhoodBoundary` | as `RemoveAddressBoundary` | `FailedPrecondition` |

- **Wrong kind of definition:** a legal-time verb on a non-legal
  definition is `FailedPrecondition` ("definition … isn't legal").
- **Legal-time fields:** a legal-time field sent where the definition's
  kind forbids it, or left out where it requires it, is `InvalidArgument`.
- **Existing non-legal ranges:** the API never writes a range on a
  non-legal row. A row a loader wrote with a range keeps it through
  `Correct`, and `Delete` removes it.

### Rules

- **The parcel:** unknown or voided is `NotFound`.
- **The definition:** unknown is `NotFound`.
- **The neighborhood:** unknown is `InvalidArgument`.
- **Inside the parcel's life:** where a write adds legal time to a legal
  timeline, the parcel's attribute rows must cover it, checked with
  `uncovered` as a parcel geometry row is. Otherwise `FailedPrecondition`,
  naming the first interval outside the parcel's life. The writes that add
  time are:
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
- **The parcel cascade is unchanged.** Rows these writes create are trimmed
  by `RetireParcel` and `MoveParcelBoundary` like any other legal
  assignment.

### Reads

`GetParcelNeighborhoodsByParcelId` returns, for each requested parcel that
exists and isn't voided, the row under each definition (or the one
requested) that applies at `legal_as_of`, by the parcel reads' rule: its
range contains `legal_as_of`, or it has none. A definition the parcel has
no row under at that time is left out. Served by the reader's
`NeighborhoodsReadService`.

`GetNeighborhoods` and `GetNeighborhoodDefinitions` gain `etag`. Nothing
else about them changes.

### Etags

- **`neighborhood` and `neighborhood_definition`:** `EncodeVersion` from
  `system_updated_at`, checked under `SELECT … FOR UPDATE` as the land use
  writes do. A mismatch is `Aborted`.
- **`parcel_neighborhood`:** `Encode` from the row's legal start (nil for a
  row with no range) and `system_updated_at`, checked by the shared
  timeline code as the address template says. A non-legal row is matched
  by its version alone.
- **`DeleteParcelNeighborhood`:** on a legal timeline, it checks the
  etag's kind and ignores its row, as `VoidParty` does.
- **Kinds:** an etag of another kind is `InvalidArgument`.

### Concurrency

Every assignment write locks the parcel's identity row `FOR UPDATE`, and
the definition and the neighborhood `FOR KEY SHARE` (*proposed*, see
[Decisions](#decisions)).
- **Parcel writes:** they lock the parcel row too, so a parcel retire
  can't cut the life an assignment write just checked.
- **Deletes and `is_legal` flips:** these update or delete the definition
  or neighborhood row, so they wait for any assignment write in progress.
  `is_legal` is in a unique index, so a flip conflicts with `FOR KEY
  SHARE`.

### Retries

As in the templates. `CreateNeighborhood`, `CreateNeighborhoodDefinition`
and `CreateParcelNeighborhood` aren't safe to retry blindly. A repeat
fails with `AlreadyExists`, which the caller can treat as success.

## Schema

In `database/schema/schema.pg.hcl`:

- `idx_neighborhoods_name` is replaced by `idx_neighborhoods_name_unique` on
  `core.normalize_name(name)`.
- `idx_neighborhood_definitions_name` is replaced by
  `idx_neighborhood_definitions_name_unique` on the same expression.

`core.normalize_name` already exists, so no function migration is needed.
The owner generates the migration. Agents don't run Atlas.

**Existing clashes.** A deployment whose names already normalize alike fails
the migration. This query lists them, and an operator renames one of each
pair by SQL first:

```sql
SELECT 'neighborhoods' AS tbl, core.normalize_name(name) AS normalized,
       array_agg(public_id::text || ' ' || quote_literal(name)) AS rows
FROM core.neighborhoods GROUP BY 2 HAVING count(*) > 1
UNION ALL
SELECT 'neighborhood_definitions', core.normalize_name(name),
       array_agg(public_id::text || ' ' || quote_literal(name))
FROM core.neighborhood_definitions GROUP BY 2 HAVING count(*) > 1;
```

The implementation PR's body carries the query. Loaders that insert a name
that normalizes like an existing one now fail with a unique violation, as
they already did for an exact match.

## Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; a bad mask; a masked `name` or `is_legal` left unset; a name that trims to nothing; an etag of the wrong kind; an unknown neighborhood; a legal-time field sent or missing against the definition's kind; `move_to` equals `boundary`; `keep` missing where required or given where not allowed. |
| `NotFound` | An unknown neighborhood or definition on its own writes; an unknown or voided parcel, or an unknown definition, on an assignment write; a delete of a timeline with no rows. |
| `AlreadyExists` | A name that normalizes like another in its table; a `legacy_id` in use; creating an assignment where the timeline has rows. |
| `Aborted` | The `etag` doesn't match. |
| `FailedPrecondition` | Deleting a neighborhood or definition in use; flipping `is_legal` on a definition with assignments; a legal-time verb on a non-legal definition; a legal row outside the parcel's life; the address template's timeline cases (no row at T, T at a row's start, a later row, emptying a row, the first start). |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else, logged and not returned. |

The writer maps unique violations on the two `name_unique` indexes and the
two `legacy_id` indexes to `AlreadyExists`, and `RESTRICT` violations on
delete to `FailedPrecondition`, as the land use writes do.

## Mesh, reader, writer and gateway

- **Mesh:**
  - `NeighborhoodsReadService` gains `GetParcelNeighborhoodsByParcelId`.
  - A new `NeighborhoodsWriteService` serves the thirteen writes.
  - `TestMeshServiceNames` accepts it by the naming rule.
- **Reader:** the etags on the two reads, and the new read.
- **Writer:**
  - **Neighborhoods and definitions:** a new `neighborhoods.go`.
  - **Assignments:** a new `parcel_neighborhoods.go`, using the shared
    timeline code over the rows of one parcel and one definition.
  - **Shared code:** the timeline currently keys a record's rows by one
    owner column, and gains a way to key them by two. The plan says how.
- **Gateway:** the fourteen handlers. The writes go through `forwardWrite`.
- **Grants:** beyond what the writer has, its role needs:
  - `INSERT`, `UPDATE` and `DELETE` on `core.neighborhoods`,
    `core.neighborhood_definitions` and `core.parcel_neighborhood_definitions`;
  - `SELECT` on `core.parcel_neighborhood_definitions_history`.

  The implementation PRs list them.

## Documentation

- `api/proto/public/README.md`:
  - the new RPCs in the services table;
  - a "Writes" entry: neighborhoods and definitions follow the land use
    pattern, and assignments follow the legal-time pattern on a legal
    definition, or create, correct and delete on a non-legal one.
- `docs/architecture.md`: the writer's neighborhood writes.

## Release

`feat:` PRs. Every public change is additive, so `buf breaking` passes. The
release notes carry the clash query.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), each checking the
history rows and `trace_id` of what it writes:

1. **Create a neighborhood.** `CreateNeighborhood` "East Fixture" returns
   it with an etag, and `GetNeighborhoods` lists it.
   - `"  north fixture "` is `AlreadyExists`, naming North Fixture.
   - `" West Fixture\t"` is stored as `"West Fixture"`.
   - A name of spaces is `InvalidArgument`.
   - A repeated `legacy_id` is `AlreadyExists`.
2. **Correct a neighborhood.** `CorrectNeighborhood` of North Fixture to
   `"NORTH FIXTURE"` succeeds.
   - To `"south fixture"` is `AlreadyExists`.
   - An etag read before the correction is `Aborted`, and nothing changes.
   - A definition etag is `InvalidArgument`.
3. **Delete a neighborhood.**
   - `DeleteNeighborhood` of North Fixture is `FailedPrecondition`, naming
     parcels.
   - Unused Fixture is deleted, and a repeat is `NotFound`.
   - A new neighborhood that only a history row refers to is
     `FailedPrecondition`, naming the parcel. To set that up, a parcel is
     assigned to it and then corrected away.
4. **Definitions.**
   - Create "Fixture school zones", non-legal by default; a clash with
     `"fixture districts"` is `AlreadyExists`.
   - Masking `is_legal` true on definition 2 is `FailedPrecondition`,
     naming parcels. On the new definition, which has no assignments, the
     flip succeeds.
   - `DeleteNeighborhoodDefinition` of definition 1 is
     `FailedPrecondition`; the new definition is deleted.
5. **Create an assignment.**
   - Parcel 21 under definition 1, in Unused Fixture from 2021, gives one
     row `[2021, ∞)` with an etag; a second create is `AlreadyExists`.
   - From 2019 is `FailedPrecondition`, naming `[2019, 2020)`, outside
     parcel 21's life.
   - Parcel 8 under definition 2 gives a row with no range; with
     `effective_from` it's `InvalidArgument`.
   - Voided parcel 20 is `NotFound`, and an unknown neighborhood is
     `InvalidArgument`.
6. **Correct an assignment.** `CorrectParcelNeighborhood` of parcel 10
   under definition 1 at 2021, to Unused Fixture, rewrites only
   `[2020, 2023)`. Parcel 6 under definition 2 keeps its range
   `[2020, 2023)` when corrected to North Fixture.
7. **Change an assignment.**
   - `ChangeParcelNeighborhood` of parcel 3 under definition 1 at 2024, to
     South Fixture, gives North Fixture over `[2020, 2024)` and South
     Fixture from 2024.
   - The same on definition 2 is `FailedPrecondition`.
8. **Retire and reopen.**
   - `RetireParcelNeighborhood` of parcel 3 at 2025 ends the row, and the
     new read at 2025 returns no row under definition 1.
   - A change at 2026 reopens it.
9. **Boundaries.**
   - Moving parcel 10's 2023 boundary to 2022 moves both rows.
   - Removing it with `KEEP_LATER` leaves one row, North Fixture, from 2020.
   - Moving parcel 21's first start from 2021 to 2019, after criterion 5,
     is `FailedPrecondition`, naming `[2019, 2020)`.
10. **Delete an assignment.**
    - `DeleteParcelNeighborhood` of parcel 10 under definition 1 deletes
      both rows, and history keeps both.
    - A parcel read under definition 1 then has no `neighborhood_id`.
    - A repeat is `NotFound`.
11. **The parcel cascade.** `RetireParcel` of parcel 21 at 2026 ends the
    assignment from criterion 5 at 2026.
12. **Etags.** A parcel etag sent to an assignment write is
    `InvalidArgument`. The template's stale-token and wrong-row cases hold.
13. **Migration test.** Inserting a neighborhood named `"NORTH FIXTURE"` by
    SQL, or a definition named `"FIXTURE DISTRICTS"`, fails on the new
    unique index.
14. **Reader integration tests.**
    - Every `Neighborhood` and `NeighborhoodDefinition` carries an etag
      that matches the writer's.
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
- Neighborhoods per definition, and neighborhood geometry.
- Requiring every parcel to have a neighborhood under a definition.
- Voiding assignments, neighborhoods or definitions.
- Batch writes and re-drawing a definition, which stay loads.
- Returning `legacy_id` from reads, and pagination.
- Authorization policy changes.

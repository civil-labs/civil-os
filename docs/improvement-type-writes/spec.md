# Spec: improvement type write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft. Follows the owner's decisions of 2026-12-08 on the intent (#163). Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) |
| **Template** | [`../land-use-writes/spec.md`](../land-use-writes/spec.md), which this spec follows except where it says otherwise |

This spec adds APIs that create, correct and delete improvement types. It
reuses the land use writes' name normalization, field rules, etags and error
mapping, and their writer code. It sets out only what differs. The order of
the work goes in `plan.md`.

The land use spec is cited at `docs/land-use-writes/spec.md`. When that
feature is archived it moves to `docs/archive/land-use-writes/spec.md`, and
this spec's links move with it.

## Background

- `core.improvement_types` has `improvement_type_id` (identity),
  `public_id`, `legacy_id`, `code`, `name`, `description`,
  `system_updated_at` and `trace_id`. Only `name` is `NOT NULL`.
  `public_id`, `legacy_id` and `name` have unique indexes
  (`idx_improvement_types_public_id`, `idx_improvement_types_legacy_id`,
  `idx_improvement_types_name`). `code` has no index.
- It has no legal time, voiding or history twin. The `BEFORE UPDATE`
  trigger `touch_improvement_types_system_updated_at` moves
  `system_updated_at` on every update.
- `improvement_attributes.improvement_type_id` is `NOT NULL` and refers to
  `improvement_types` with `ON DELETE RESTRICT`, indexed by
  `idx_improvement_attributes_improvement_type_id`.
  `improvement_attributes_history.improvement_type_id` has no foreign key
  and no index. The history table is indexed by `improvement_id`
  (`idx_improvement_attributes_history_improvement_id`).
- `ImprovementsService.GetImprovementTypes`, served by the reader's mesh
  `ImprovementsReadService`, returns every type in a map keyed by `id`, with
  no etag. A null `code` or `description` reads as `""`.
- Parcel reads (the improvement summaries, `GetPrimaryImprovementTypeIdBy…`
  and the comparables) return only a type's `id`. Clients get its name and
  code from `GetImprovementTypes`. Nothing stores a copy of a type's name or
  code.
- `core.normalize_name` and `core.trim_space` exist since civil-os v0.10.0
  (#169). The land use writes (#171) add the writer's generic code for
  reference tables without history: `lookupTable` and its create, correct
  and delete, in `services/database-writer/land_uses.go`.
- Improvements have no write APIs yet. Only loaders write this table, by
  SQL.
- The fixtures have two types, "Single family dwelling" (`SFD`) and "Retail
  building" (`RTL`), prefix `50000000`. Every fixture improvement has one of
  them.

## Decisions

| Question | Decision |
|---|---|
| Scope | **Three writes**, plus an etag on `GetImprovementTypes`. |
| Placement | **`ImprovementsService`**, by the RPC placement rule. The writes go on a new mesh `ImprovementsWriteService`, served by the writer. Improvement writes join it later. |
| Verbs, history, clearing, concurrency, authorization | **As the land use writes:** `Create…`, `Correct…`, `Delete…`; no history; a masked, unset `code` or `description` clears it, `name` can't be cleared, and a set field must not be empty; an optional etag on corrections and deletes; no policy change. |
| Names | **Unique by `core.normalize_name(name)`, and trimmed on write with `core.trim_space`**, as land uses (owner, 2026-12-08). This replaces the intent's "lower-cased" key: `lower` depends on the database's locale, while `casefold` under `pg_unicode_fast` doesn't ([land use spec, Normalized names](../land-use-writes/spec.md#normalized-names)). Accents and punctuation still count. |
| Codes | **Not unique.** |
| `legacy_id` | **Set on create only**, and not returned by the reads. |
| Limits | **The land use limits:** 200 characters for names (trimmed), 50 for codes, 2000 for descriptions, 1000 for `legacy_id`. |
| Releases | **One** (owner, 2026-12-08). The normalization functions already shipped in v0.10.0, so a deployment can run the clash query on the release it runs now, before upgrading. One migration swaps the index. |
| Deletes | **Refused while any improvement row refers to the type**, current or history, voided improvement or not, naming up to 10 improvements per kind. |
| History check | **No new index** (owner, 2026-12-08), as for land uses. |
| Writer code | **Shared with the land uses** (owner, 2026-12-08). `lookupTable` and its helpers move to a file of their own, and both features use them. |

## Schema change

In `improvement_types`, `idx_improvement_types_name` on `(name)` is
replaced by:

```hcl
index "idx_improvement_types_name_unique" {
  unique = true
  on {
    expr = "core.normalize_name(name)"
  }
}
```

No column is added, and no `depends_on` is needed: the function is in an
earlier migration. The agent changes the HCL; the owner runs `mise run
db:diff` and `db:validate`. The migration drops one index and creates one.
The `CREATE UNIQUE INDEX` briefly blocks writes to a small table.

**Existing clashes.** A deployment whose type names already normalize alike
fails the migration. On any release from v0.10.0, this lists them; an
operator renames one of each pair by SQL before upgrading:

```sql
SELECT core.normalize_name(name) AS normalized,
       array_agg(public_id::text || ' ' || quote_literal(name)) AS rows
FROM core.improvement_types GROUP BY 1 HAVING count(*) > 1;
```

The implementation PR's body carries the query for the release notes,
which also say that a loader inserting a name that normalizes like an
existing one now fails with a unique violation.

## RPCs

Added to `civil.public.improvements.v1.ImprovementsService`:

```proto
rpc CreateImprovementType(CreateImprovementTypeRequest) returns (CreateImprovementTypeResponse) {}
rpc CorrectImprovementType(CorrectImprovementTypeRequest) returns (CorrectImprovementTypeResponse) {}
rpc DeleteImprovementType(DeleteImprovementTypeRequest) returns (DeleteImprovementTypeResponse) {}
```

### Messages

```proto
// Existing message; gains `etag`.
message ImprovementType {
  string id = 1;
  string name = 2;
  string code = 3;        // "" when unset
  string description = 4; // "" when unset
  // Opaque. Send it back on CorrectImprovementType or DeleteImprovementType
  // to fail if the type has changed since it was read.
  string etag = 5;
}

// The writable fields of an improvement type.
message ImprovementTypeFields {
  optional string name = 1;        // 1 to 200 characters, not only whitespace
  optional string code = 2;        // 1 to 50 characters
  optional string description = 3; // 1 to 2000 characters
}

message CreateImprovementTypeRequest {
  ImprovementTypeFields fields = 1; // required; name required
  optional string legacy_id = 2;    // 1 to 1000 characters
}

message CreateImprovementTypeResponse {
  ImprovementType improvement_type = 1;
}

message CorrectImprovementTypeRequest {
  string improvement_type_id = 1;            // required, UUID
  ImprovementTypeFields fields = 2;
  google.protobuf.FieldMask update_mask = 3; // required; paths from ImprovementTypeFields
  optional string etag = 4;
}

message CorrectImprovementTypeResponse {
  ImprovementType improvement_type = 1;
}

message DeleteImprovementTypeRequest {
  string improvement_type_id = 1; // required, UUID
  optional string etag = 2;
}

message DeleteImprovementTypeResponse {}
```

The read message keeps its shape, so `buf breaking` passes. The mesh
messages mirror the public ones without validation rules, and the mesh
`ImprovementType` gains `etag = 5` too. `improvements.v1` gains an import of
`google/protobuf/field_mask.proto`.

Validation is the land use spec's: a mask names only `ImprovementTypeFields`
paths, each once; a masked `name` left unset is `InvalidArgument`; other
masked paths left unset clear the column; the writer trims `name` and checks
the trimmed length; a name that trims to `""` is `InvalidArgument`; on
create, unset fields stay null.

### Etag

A new kind in `internal/etag`, `KindImprovementType` (8), encoded with
`EncodeVersion` from `system_updated_at`. The reader's `GetImprovementTypes`
selects `system_updated_at` and sets it. The writer checks it as for land
uses: a mismatch is `Aborted` and changes nothing, an etag of another kind
is `InvalidArgument`, and without one the last write wins.

### CreateImprovementType

Inserts a row and returns it. A name that normalizes like another type's is
`AlreadyExists`, naming that type's `id` and name. A `legacy_id` in use is
`AlreadyExists`. Not safe to retry blindly, but a repeat fails with
`AlreadyExists` on the name.

### CorrectImprovementType

Rewrites the masked fields and returns the type. An unknown type is
`NotFound`. A name clash is as on create. Changing only a name's case is
allowed. Parcel reads return only the type's `id`, so nothing else changes:
clients see the new name the next time they read `GetImprovementTypes`.

### DeleteImprovementType

Deletes the type. `FailedPrecondition` while anything refers to it, naming
up to 10 improvements for each kind of referrer:

- **an improvement**: an `improvement_attributes` row has the type, at any
  legal time, voided improvement or not, found through
  `idx_improvement_attributes_improvement_type_id`;
- **an old version of an improvement**: an `improvement_attributes_history`
  row has it. These rows have no foreign key, so without this check an old
  version of an improvement would point at a type that no longer exists.
  Each improvement is probed through
  `idx_improvement_attributes_history_improvement_id`, stopping at 11. When
  nothing refers to the type, this reads every improvement
  ([owner decision](#owner-decisions) 1).

The `RESTRICT` foreign key covers an improvement row written after the
check: its violation maps to `FailedPrecondition`. An unknown type is
`NotFound`, so a repeated delete fails that way.

### Errors

As the land use spec's table, for one table. The writer maps unique
violations on `idx_improvement_types_name_unique` and
`idx_improvement_types_legacy_id` to `AlreadyExists`, and a violation of
`fk_improvement_type_id` on `improvement_attributes` to
`FailedPrecondition`. It checks the table as well as the constraint name,
since constraint names are unique only per table.

## Mesh, writer, reader and gateway

- **Mesh:** a new `civil.mesh.improvements.v1.ImprovementsWriteService` with
  the three writes. `TestMeshServiceNames` accepts it by the naming rule.
- **Writer:**
  - `lookupTable` (its create, correct, delete, lock, etag and name
    checks), `lookupFields`, `checkPaths`, `masked`, `checkFields`,
    `trimName` and the length limits move from `land_uses.go` to
    `lookup_tables.go`, unchanged in behaviour. `land_uses.go` keeps
    `LandUseServer` and the two land use tables' definitions.
  - The constraint mapping becomes a table of (table, constraint) → code and
    message in `errors.go`, so each feature adds rows instead of a
    function.
  - A new `improvement_types.go` defines the improvement types'
    `lookupTable` and an `ImprovementServer` with the three handlers,
    registered in `newHandler`. Improvement writes extend that server later.
- **Reader:** `GetImprovementTypes` returns the etag. Nothing else changes.
- **Gateway:** `ImprovementServer` gains the writer client, set when
  `DBWriterHost` is, and the three handlers through `forwardWrite`.
- **Deployments** must grant the writer's database role `INSERT`, `UPDATE`
  and `DELETE` on `core.improvement_types`, and `SELECT` on
  `core.improvements`, `core.improvement_attributes` and
  `core.improvement_attributes_history`. The reader needs nothing new. The
  implementation PR's body says so.

## Documentation

- `api/proto/public/README.md`: the three writes in the `ImprovementsService`
  row, and improvement types in the bullet on reference data with only
  system-time writes, pointing at the land use bullet for how names are
  normalized.
- `docs/architecture.md`: the writer also serves `ImprovementsWriteService`.
- `docs/affordance-type-writes/intent.md` gains nothing; its spec will cite
  both.

## Release

`feat: add improvement type write APIs`. Every public change is additive,
so `buf breaking` passes and it's a minor release of the public API. The
release notes carry the clash query.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), on the fixture types
Single family dwelling (`SFD`) and Retail building (`RTL`):

1. `CreateImprovementType` "Detached garage" with code `GAR` returns it with
   an ID and an etag, and `GetImprovementTypes` lists it. Without a code or
   description, those read as `""`.
2. Names `"retail BUILDING"`, `" Retail building "` and `"Retail building"`
   followed by a no-break space are `AlreadyExists`, naming Retail
   building. `"Retail building."` is created. `"  Barn\t"` is stored as
   `"Barn"`. A name of `"   "`, or a missing name, is `InvalidArgument`,
   and so is a set but empty `code`. A repeated `legacy_id` is
   `AlreadyExists`.
3. `CorrectImprovementType` of Retail building's name to `"RETAIL
   BUILDING"` succeeds, and `GetImprovementTypes` returns the new name with
   a new etag. Its name to
   `"single family dwelling"` is `AlreadyExists`. Masking `code` and
   `description` unset clears both. A mask with `name` unset, an unknown
   path or a repeated path is `InvalidArgument`.
4. An etag read before a correction is `Aborted` after it, on correct and
   delete, and nothing changes. A land use type's etag is
   `InvalidArgument`. Without an etag, the write succeeds.
5. `DeleteImprovementType` of Single family dwelling is
   `FailedPrecondition`, naming fixture improvements. A new type given to an
   improvement by SQL and then moved back by SQL, so that only a history row
   refers to it, is `FailedPrecondition` naming that improvement (no
   improvement write API exists yet). A type nothing refers to is deleted,
   and a repeat is `NotFound`.
6. Every row written carries the request's `trace_id`, and
   `system_updated_at` moves on each correction.
7. The land use writer tests still pass, unchanged, after the shared code
   moves.

And:

8. Migration test: inserting an improvement type named `"RETAIL BUILDING"`
   by SQL fails on `idx_improvement_types_name_unique`.
9. Reader integration tests: every `ImprovementType` carries an etag that
   matches the writer's.
10. Gateway handler tests map each RPC, return `Unavailable` without a
    writer, forward `traceparent`, and reject invalid requests before the
    mesh.
11. The e2e smoke tests create, correct, read back and delete an
    improvement type through the gateway.

## Out of scope

- Writes to improvements, improvement conditions and qualities (the last
  two have legal time and history), and to affordance types (their own
  spec).
- Merging types, or repointing improvements from one type to another.
- History, voiding and undeleting.
- Unique codes.
- Returning `legacy_id` from the reads, pagination, and single-item reads.
- Reverse lookups by type ([`../reference-reverse-lookups/intent.md`](../reference-reverse-lookups/intent.md)).
- Batch writes, and moving loaders onto the API.
- A default policy that restricts these writes.

## Owner decisions

All were accepted by the owner on 2026-12-08.

1. **No index for the history check.** A `DeleteImprovementType` that
   succeeds probes every improvement's history, as the land use deletes do.
   An index on `improvement_attributes_history.improvement_type_id` would
   have every improvement write maintain it for a rare delete.
2. **One release.** The functions shipped in v0.10.0, so no release is
   needed between them and the index.
3. **Shared writer code**, moved in this feature's implementation PR. That
   PR branches from `main` after the land use writes (#171) merge.
4. **Normalization as land uses**, replacing the intent's "lower-cased".

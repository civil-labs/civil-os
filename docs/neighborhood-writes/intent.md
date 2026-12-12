# Intent: write APIs for neighborhoods

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md) for neighborhoods and definitions, which have no legal time; [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md) for legal assignments |
| **Siblings** | [`../archive/parcel-writes/spec.md`](../archive/parcel-writes/spec.md), which left neighborhood assignments out of scope |

## Problem

Neighborhoods, the schemes that group them, and which parcel falls in
which can only be changed by SQL. An appraiser redrawing market areas for
a new model, or a clerk fixing a parcel filed in the wrong neighborhood,
has no API.

The tables today:

- `core.neighborhoods`: a required, case-sensitively unique `name` and a
  unique optional `legacy_id`.
- `core.neighborhood_definitions`: a scheme of neighborhoods (such as
  market areas or school zones), with a unique `name` and an `is_legal`
  flag.
- `core.parcel_neighborhood_definitions` puts a parcel in a neighborhood
  under a definition. A legal definition's assignments have a
  `legal_valid_range`, with no overlap per parcel and definition. A
  non-legal one's have no range, and a parcel has at most one per
  definition. A composite foreign key on the definition's ID and
  `is_legal` keeps each assignment's flag equal to its definition's.
- All three have history twins and triggers. None has voiding.
- `NeighborhoodsService` lists definitions and neighborhoods, with no etag.
  Parcel reads return a parcel's neighborhoods.

## Proposed outcome

1. **Create, correct and delete** for neighborhoods and definitions on
   `NeighborhoodsService`, served by the writer through a new mesh
   `NeighborhoodsWriteService`. With no legal time, only system-time verbs
   apply, as for countries. History is kept by the existing triggers.
2. **Assignments get writes of their kind.** A non-legal assignment is
   set, moved to another neighborhood or removed, in system time. A legal
   one gets the legal-time verb set: create, correct, change, retire,
   void-or-delete and boundary moves.
3. **Names are unique by `core.normalize_name`** within each table,
   replacing the case-sensitive unique indexes.
4. **`is_legal` can't flip while a definition has assignments.** The
   composite foreign key already refuses it; the writer reports it as
   `FAILED_PRECONDITION`.
5. **Deletes refuse while anything refers to the row**: assignments for a
   neighborhood or definition, current or in history, naming up to 10
   parcels.
6. **References must be live.** An assignment's parcel must be non-voided,
   and a legal assignment must lie inside the parcel's life.
7. **Etags** on neighborhoods, definitions and assignments, each a kind of
   its own.
8. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **The write pattern** of the templates.
- **The parcel cascade keeps working.** Legal assignments these writes
  create are trimmed by parcel retires and boundary moves like any other.
- **Name keys need a migration**, which the owner runs. A deployment whose
  names already share a key would fail it, so the spec says how that's
  found and fixed first.
- **Loaders keep writing by SQL.** No batch writes; a whole re-drawing of
  a definition stays a load until there's a bulk API.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- An admin can create, correct and delete neighborhoods and definitions,
  and assign, move and unassign parcels under both kinds of definition,
  through the gateway.
- A stale etag is `ABORTED`, and the write changes nothing.
- Deleting a neighborhood or definition in use is refused and names the
  parcels. Flipping `is_legal` on a definition with assignments is refused.
- A legal assignment outside its parcel's life is refused.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test moves a parcel between neighborhoods.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Are neighborhoods per definition?** A neighborhood can be used by many
  definitions today, and its name is unique across all of them. Should
  names be unique only within a definition, which needs a
  neighborhood-to-definition link the schema lacks?
- **Geometry.** Neighborhoods have no shape; membership is by assignment
  only. Is assigning by polygon (every parcel whose geometry falls inside)
  in scope, or a later bulk feature?
- **Voiding legal assignments** needs a migration. Is a legal assignment
  recorded in error voided or deleted?
- **Every parcel in one neighborhood per definition** at a time is what the
  constraints give. Should the writer also require full coverage?

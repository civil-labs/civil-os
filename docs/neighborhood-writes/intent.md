# Intent: write APIs for neighborhoods

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12, amended 2026-12-14 (neighborhoods with legal standing only; assessment neighborhoods move to [`../modeling-runs/intent.md`](../modeling-runs/intent.md)) |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/land-use-writes/spec.md`](../archive/land-use-writes/spec.md) for neighborhoods and definitions, which have no legal time; [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md) for assignments |
| **Siblings** | [`../archive/parcel-writes/spec.md`](../archive/parcel-writes/spec.md), which left neighborhood assignments out of scope; [`../neighborhood-polygon-assignment/intent.md`](../neighborhood-polygon-assignment/intent.md) |

## Problem

Neighborhoods, the schemes that group them, and which parcel falls in
which can only be changed by SQL. A clerk fixing a parcel filed in the
wrong ward, or recording a redrawn planning district, has no API.

The tables also hold two different things:

- **Neighborhoods with legal standing**: wards, planning districts,
  school zones. They are named places, drawn by a public body, that
  change on known dates. A parcel's neighborhood depends on when you ask.
- **Assessment neighborhoods**: groups of parcels that market evidence
  shows trade as a unit. A modeler generates them with a tool, feeds them
  to one valuation run, and keeps them unchanged afterwards as evidence
  for the values in a roll. They rarely carry a name, and they are
  unlikely to be reused in another year or by another modeler.

`is_legal` keeps the two apart, at a cost. Every table carries both kinds,
the assignment table has two uniqueness rules and a composite foreign key
to keep its flag in step, and a write API would need two verb sets.
Assessment neighborhoods are files more than records: they belong with
the runs that use them ([`../modeling-runs/intent.md`](../modeling-runs/intent.md),
amended with this intent).

The tables today:

- `core.neighborhoods`: a required, case-sensitively unique `name` and a
  unique optional `legacy_id`. A neighborhood can be used by any number
  of definitions.
- `core.neighborhood_definitions`: a scheme of neighborhoods, with a
  unique `name` and an `is_legal` flag.
- `core.parcel_neighborhood_definitions` puts a parcel in a neighborhood
  under a definition. A legal definition's assignments have a
  `legal_valid_range`, with no overlap per parcel and definition. A
  non-legal one's have no range, and a parcel has at most one per
  definition. A composite foreign key on the definition's ID and
  `is_legal` keeps each assignment's flag equal to its definition's.
- All three have history twins and triggers. None has voiding.
- `NeighborhoodsService` lists definitions and neighborhoods, with no etag.
  Parcel reads return a parcel's neighborhood under a requested
  definition, at `legal_as_of` for a legal one.

## Proposed outcome

1. **Every definition and assignment has legal standing.** `is_legal`
   goes from definitions and assignments, with the non-legal unique index
   and the composite foreign key. Every assignment has a
   `legal_valid_range`, and the no-overlap rule covers all of them.
2. **Non-legal data is dropped, not converted.** Non-legal definitions
   and their assignments are deleted before the migration. Nothing moves
   them to the modeling side.
3. **A neighborhood belongs to one definition**, and its name is unique
   within that definition by `core.normalize_name`, replacing the global
   case-sensitive index. Two definitions can each have a "Downtown". An
   assignment's neighborhood must belong to the assignment's definition.
   A neighborhood can't move to another definition.
4. **Create, correct and delete** for neighborhoods and definitions on
   `NeighborhoodsService`, served by the writer through a new mesh
   `NeighborhoodsWriteService`. With no legal time on these rows, only
   system-time verbs apply, as for land uses. History is kept by the
   existing triggers.
5. **Assignments get the legal-time verb set**: create, correct, change,
   retire, delete and boundary moves, on the timeline of one parcel under
   one definition. An assignment recorded in error is deleted, not voided:
   the history trigger keeps copies.
6. **Deletes refuse while anything refers to the row**: a definition
   while it has neighborhoods, and a neighborhood while it has
   assignments, current or in history, naming up to 10 parcels.
7. **References must be live.** An assignment's parcel must be
   non-voided, and the assignment must lie inside the parcel's life.
8. **Etags** on neighborhoods, definitions and assignments, each a kind of
   its own.
9. **The public API changes, as a breaking change** (`feat!`).
   `NeighborhoodDefinition.is_legal` goes. `Neighborhood` carries its one
   definition instead of a list. Parcel reads always answer at
   `legal_as_of`.
10. **No authorization change.** The default policy lets any authenticated
    caller write.

## Constraints

- **The write pattern** of the templates.
- **The parcel cascade keeps working.** Assignments these writes create
  are trimmed by parcel retires and boundary moves like any other.
- **Migrations are generated from the HCL**, with no statements added by
  hand. Data steps (deleting non-legal rows, giving each neighborhood its
  definition, splitting a neighborhood that several definitions use,
  settling names that share a key) happen before a migration, outside it.
  A migration that meets data it can't take fails and changes nothing.
  The spec says how a deployment finds and fixes such data first, and the
  release notes say it too.
- **Loaders keep writing by SQL.** No batch writes; a whole redrawing of
  a definition stays a load until there's a bulk API or assignment by
  polygon.
- **Every commit builds**, and **synthetic data only**. The fixtures'
  non-legal definition is replaced.

## Success criteria

- An admin can create, correct and delete neighborhoods and definitions,
  and create, change, retire and delete parcels' assignments, through
  the gateway.
- A stale etag is `ABORTED`, and the write changes nothing.
- Deleting a definition with neighborhoods, or a neighborhood in use, is
  refused, and the second names the parcels.
- Two neighborhoods with the same name key in one definition are
  refused; the same name in two definitions is accepted.
- An assignment to a neighborhood of another definition, or outside its
  parcel's life, is refused.
- The migration fails on a database that still holds non-legal rows or
  a neighborhood without one definition, and succeeds once they're fixed.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test moves a parcel between neighborhoods.
- `buf breaking` flags only the intended changes, and the public README
  documents the writes.

## Open questions (carry into spec)

- **Migration steps.** Can the definition link land in one release
  (operators fix data first, the migration adds the column `NOT NULL`),
  or does it need two (a nullable column, a backfill, then `NOT NULL`)?
  An HCL-only migration can't fill the column itself.
- **History of non-legal rows.** Do the history twins' non-legal rows
  go with the current ones, or stay as they are, with no flag to mark
  them?
- **A definition code.** Packaging a definition as a modeling input set
  needs a stable column name. Is that a code on the definition, or
  something the packaging job is given?
- **The old list field.** Is `Neighborhood.neighborhood_definition_ids`
  removed, or kept deprecated beside the new single field?

## Out of scope

- **Assessment neighborhoods**, which become modeling input sets
  ([`../modeling-runs/intent.md`](../modeling-runs/intent.md)).
- **Assignment by polygon**
  ([`../neighborhood-polygon-assignment/intent.md`](../neighborhood-polygon-assignment/intent.md)).
- **Neighborhood geometry and nesting.** Membership stays by assignment,
  and neighborhoods stay flat.
- **Full coverage.** A parcel may have no neighborhood under a
  definition.

# Intent: write APIs for affordance types

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-07, amended 2026-12-12 (the zoning type) |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md), the write pattern for reference tables without history |
| **Siblings** | [`../archive/land-use-writes/intent.md`](../archive/land-use-writes/intent.md) and [`../archive/improvement-type-writes/intent.md`](../archive/improvement-type-writes/intent.md), the same pattern |

## Problem

Affordance types (the kinds of right a parcel has, such as its base zoning
or an overlay) can only be changed by SQL, and the public API can't read
them at all.

The table today:

- `core.affordance_types` has only an identity ID, a `public_id`, a
  required `name`, `system_updated_at` and `trace_id`. Unlike the other
  lookup tables it has no `legacy_id`, `code` or `description`, and its
  `name` isn't unique.
- It has no legal time, voiding or history twin. A `BEFORE UPDATE` trigger
  keeps `system_updated_at` current
  ([`../archive/lookup-system-updated-at/intent.md`](../archive/lookup-system-updated-at/intent.md)).
- `parcel_affordances.affordance_type_id` refers to it with `ON DELETE
  RESTRICT`. `parcel_affordances_history.affordance_type_id` has no foreign
  key.
- No public or mesh RPC returns affordance types. Parcel reads return the
  zoning IDs of a parcel's affordances, not their types.

### Type 1 is the zoning type, and nothing makes it so

`parcel_affordances` has the check `chk_require_origin`:
`zoning_id IS NOT NULL OR affordance_type_id != 1`. An affordance whose
type has identity ID 1 must name a zoning.

The check came with seed data. The early Atlas schema had a `data` block
that filled `affordance_types` with four rows at fixed IDs: base zoning
first (ID 1), then overlay, variance and deed restriction. Commit
`bd921dc` ("set postgis version, remove data") removed the seed rows, with
the countries seed, but the check stayed. Since then:

- **No migration puts the zoning type at ID 1.** Whatever row is inserted
  first gets it. The synthetic fixtures insert "Base zoning" first for that
  reason, and a comment says so. Any other loader has to know the same
  thing.
- **The write APIs would make this worse.** On a deployment with no types
  yet, an admin who creates "Overlay" first makes every overlay need a
  zoning, and nothing says why. Identity IDs are never reused, so if type 1
  were deleted, no later row could take its place.
- **Explicit IDs don't move the identity.** A row inserted at a fixed ID
  (`OVERRIDING SYSTEM VALUE`, which a seed at fixed IDs needs) leaves the
  identity's sequence where it was, so the next generated ID collides with
  the primary key. A deployment whose types were loaded that way would
  fail its first `CreateAffordanceType` until the sequence is moved past
  them.

So the rule "a base zoning affordance names a zoning" is tied to an
accident of insert order, and the API is about to let anyone change that
order.

## Proposed outcome

1. **A new public `AffordancesService`**, with mesh
   `AffordancesReadService` and `AffordancesWriteService` per the mesh
   naming rule. Reads and writes of parcel affordances can join it later.
2. **A read:** `GetAffordanceTypes` lists every type with its ID, name,
   whether it requires a zoning (outcome 7) and an `etag`. Without it, an
   admin frontend can't show what it's editing.
3. **`CreateAffordanceType`, `CorrectAffordanceType` and
   `DeleteAffordanceType`** on `AffordancesService`, served by the writer.
4. **No history.** A correction overwrites the type.
5. **Etags** encoding `system_updated_at`, with a kind of their own.
   Corrections and deletes accept one, and a stale one is `ABORTED`.
6. **Names are unique by `core.normalize_name`**, the key the land use
   spec defined and improvement types reuse
   ([`../archive/land-use-writes/spec.md`](../archive/land-use-writes/spec.md)):
   trimmed ends, case folded, inner spaces, accents and punctuation kept.
   This is a new constraint on this table, not a change to an existing
   one.
7. **The seed data doesn't come back, and the ID check goes.** Instead,
   each type says whether its affordances must name a zoning:
   - A new type property, `requires_zoning` (name for the spec), set on
     create and correct, false by default. More than one type may set it.
   - The database enforces it in place of `chk_require_origin`: an
     affordance of a type that requires a zoning must name one. Correcting
     a type to require a zoning while any of its affordance rows, at any
     legal time, has none is `FAILED_PRECONDITION`.
   - The migration sets it on type 1 where type 1 exists, so a deployment
     keeps the rule it has today. On a database with no types, nothing
     requires a zoning until a type says so.
   - Type 1 is no longer special: it can be deleted like any other type,
     under outcome 8.
   - Explicit-ID inserts can't break creates: before a create, or in the
     migration, the identity is kept past the largest ID in the table
     (mechanism for the spec).
8. **Deletes refuse while anything refers to the type**, with
   `FAILED_PRECONDITION` naming up to 10 parcels: their affordance rows at
   any legal time, voided parcels included, and history rows, which have no
   foreign key.
9. **No authorization change.** The default policy lets any authenticated
   caller write, as it does for country writes.
10. **A minor release:** `feat:`, not `feat!:`. No RPC or message changes
    shape. The release notes say that loaders which create the zoning type
    must now set the property, or its affordances lose the check.

### Why not bring the seed back

- **The vocabulary isn't universal.** Base zoning, overlay, variance and
  deed restriction suit some jurisdictions; others split or name them
  differently. A seed in the schema imposes one list on every deployment.
- **A seed guarantees nothing once there are writes.** The API can rename
  or delete seeded rows the day after the migration, so the check would
  still rest on an ID that only means "zoning" by convention.
- **Seeding at fixed IDs breaks creates** unless the migration also moves
  the identity, which is the problem above.
- **The old rows were codes, not names** (`BASE_ZONING`), and the table
  has no `code` column to hold them.

A seed would be the right answer if every deployment had to share the
same types. Nothing does today: parcel reads return zoning IDs, not types.

### Alternative: drop the check with nothing in its place

The smallest change. Base zoning without a zoning becomes a loader or API
rule, not a database one. It loses a guarantee that the database keeps
today, so this intent proposes the property instead; the spec may fall
back to this if the enforcement proves costly.

## Constraints

- **The write pattern** of
  [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md):
  no `Update` verbs, a field mask, an etag on the read message, and a
  response message per RPC.
- **The RPC placement rule.** An RPC lives on the service of the records it
  returns, so affordance types get a service of their own rather than
  joining `ZoningService`. The gateway's `TestMeshServiceNames` checks the
  mesh names.
- **No deployment loses the zoning rule in the migration.** Every affordance
  row that `chk_require_origin` accepts today is accepted afterwards, and
  every row it refuses is still refused.
- **Unique names and the new property need a migration**, which the owner
  runs. A deployment whose names already share a key would fail it, so the
  spec says how that's found and fixed first. Stored names aren't
  rewritten.
- **Loaders keep writing by SQL.** No batch writes. A loader that inserts
  types must set the property for its zoning type.
- **Every commit builds:** a proto change lands with its handlers and
  tests.
- **Synthetic data only.** The fixtures set the property on "Base zoning"
  rather than relying on its ID.

## Success criteria

- An admin can list, create, correct and delete affordance types through
  the gateway, and the read shows the result with a fresh etag and whether
  each type requires a zoning.
- A stale etag is `ABORTED`, and the write changes nothing.
- A name that matches another under `core.normalize_name` is
  `ALREADY_EXISTS`. Names that differ only by punctuation or accents are
  both accepted.
- An affordance of a type that requires a zoning, with no zoning, is
  refused by the database whatever the type's ID. One of a type that
  doesn't is accepted, including type 1 once it's corrected not to.
- Requiring a zoning on a type with zoning-less affordance rows is refused
  and changes nothing.
- On a database where type 1 exists, the migration leaves it requiring a
  zoning. On an empty one, no type does.
- A type inserted at an explicit ID doesn't make the next create fail.
- Deleting a type that any affordance row refers to, current, past, voided
  or only in history, is refused and names the parcels. Type 1 with nothing
  referring to it can be deleted.
- Reader and writer integration tests cover the read, each write and each
  error. Gateway tests map, forward `traceparent`, and return `UNAVAILABLE`
  without a writer. An e2e smoke test lists, creates, corrects and deletes
  a type.
- `buf breaking` passes, and the public README documents the read and the
  writes.

## Open questions (carry into spec)

- **Enforcement.** A `CHECK` can't read another table. A constraint trigger
  on `parcel_affordances` (plus one on `affordance_types` for corrections)
  is the obvious route; a composite foreign key carrying the property onto
  each affordance row is the other. The spec picks one and says how it
  interacts with legal-time writes and the history triggers.
- **More columns.** Should the table also gain `code`, `description` and
  `legacy_id`, to match the other lookup tables? It would let loaders key
  types by their source rather than by ID. The migration is already
  happening, which makes it cheaper now than later.
- **The identity after explicit-ID inserts.** Move it once in the migration,
  or have the writer guard every create? A loader can insert at fixed IDs
  again after the migration.
- **Shared code** with land uses and improvement types, in the writer's
  `lookup_tables.go`.

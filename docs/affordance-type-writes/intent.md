# Intent: write APIs for affordance types

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-07 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md), the write pattern for reference tables without history |
| **Siblings** | [`../land-use-writes/intent.md`](../land-use-writes/intent.md) and [`../improvement-type-writes/intent.md`](../improvement-type-writes/intent.md), the same pattern |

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
- **Type 1 is special.** `parcel_affordances` has the check
  `zoning_id IS NOT NULL OR affordance_type_id != 1`: an affordance of the
  row whose identity ID is 1 must name a zoning. The synthetic fixtures
  insert "Base zoning" first so that it gets ID 1. Identity IDs are never
  reused, so if that row were deleted, no later row could take its place.
- No public or mesh RPC returns affordance types. Parcel reads return the
  zoning IDs of a parcel's affordances, not their types.

## Proposed outcome

1. **A read:** affordance types, each with its ID, name and an `etag`,
   listed by a new RPC. Without one, an admin frontend can't show what
   it's editing.
2. **`CreateAffordanceType`, `CorrectAffordanceType` and
   `DeleteAffordanceType`**, on the same service as the read, served by the
   writer.
3. **No history.** A correction overwrites the name.
4. **Etags** encoding `system_updated_at`, with a kind of their own.
   Corrections and deletes accept one, and a stale one is `ABORTED`.
5. **Names are unique regardless of case**, as the owner decided for land
   uses. This is a new constraint on this table, not a change to an
   existing one.
6. **The zoning type can't be deleted.** Deleting type 1 is
   `FAILED_PRECONDITION`, whatever refers to it. Its name can be corrected.
7. **Other deletes refuse while anything refers to the type**, with
   `FAILED_PRECONDITION` naming up to 10 parcels: their affordance rows at
   any legal time, voided parcels included, and history rows, which have no
   foreign key.
8. **A minor release:** `feat:`, not `feat!:`.

## Constraints

- **The write pattern** of
  [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md):
  no `Update` verbs, a field mask, an etag on the read message, and a
  response message per RPC.
- **The RPC placement rule.** An RPC lives on the service of the records it
  returns. No public service holds affordances today, so the spec picks one
  or adds one, and the mesh naming rule follows from it.
- **The zoning check stays as it is.** Replacing the hard-coded ID with a
  flag or a code is a schema change with its own risks; this intent only
  stops the API from breaking it.
- **Unique names need a migration**, which the owner runs. A deployment
  whose names already clash, in any case, would fail it, so the spec says
  how that's found and fixed first.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds:** a proto change lands with its handlers and
  tests.
- **Synthetic data only.**

## Success criteria

- An admin can list, create, correct and delete affordance types through
  the gateway, and the read shows the result with a fresh etag.
- A stale etag is `ABORTED`, and the write changes nothing.
- A name that matches another in any case is `ALREADY_EXISTS`.
- Deleting type 1 is refused, even with nothing referring to it. Deleting
  another type that any affordance row refers to, current, past, voided or
  only in history, is refused and names the parcels.
- Reader and writer integration tests cover the read, each write and each
  error. Gateway tests map, forward `traceparent`, and return `UNAVAILABLE`
  without a writer. An e2e smoke test lists, creates, corrects and deletes
  a type.
- `buf breaking` passes, and the public README documents the read and the
  writes.

## Open questions (carry into spec)

- **Which service.** `ZoningService`, since the one special type is about
  zoning, or a new `AffordancesService`, which parcel affordance reads and
  writes could join later?
- **More columns.** Should the table gain `code`, `description` and
  `legacy_id`, to match the other lookup tables? It would let loaders key
  types by their source and make type 1 findable by code. It's a schema
  change, so it could also wait.
- **Marking the zoning type.** Should the read say which type is the zoning
  type, so that clients don't hard-code its public ID? A computed boolean,
  as `own` is for country names, needs no schema change.
- **How case-insensitive?** `lower(name)` or `core.search_normalize(name)`,
  the same as land uses and improvement types.
- **Authorization.** Open to any authenticated caller, as country writes
  are, with deployments restricting it by method?
- **Shared code** with land uses and improvement types.

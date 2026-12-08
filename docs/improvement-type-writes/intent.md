# Intent: write APIs for improvement types

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-07 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md), the write pattern for reference tables without history |
| **Sibling** | [`../archive/land-use-writes/intent.md`](../archive/land-use-writes/intent.md), the same pattern for land uses |

## Problem

Improvement types (the kind of building or structure an improvement is)
can only be changed by SQL. An admin frontend that fixes a misspelt type or
adds a new one has no API to call.

The table today:

- `core.improvement_types` has an identity ID, a `public_id`, an optional
  `legacy_id`, an optional `code`, a required `name` and an optional
  `description`. `name` and `legacy_id` are unique, but `name` only
  case-sensitively. `code` has no index.
- It has no legal time, voiding or history twin. A `BEFORE UPDATE` trigger
  keeps `system_updated_at` current
  ([`../archive/lookup-system-updated-at/intent.md`](../archive/lookup-system-updated-at/intent.md)).
- `improvement_attributes.improvement_type_id` refers to it with `ON DELETE
  RESTRICT`. `improvement_attributes_history.improvement_type_id` has no
  foreign key.
- `ImprovementsService.GetImprovementTypes` returns every type in an
  unpaginated map with no etag, and an unset `code` or `description` reads
  as `""`. Parcel reads and the comparables join the type by its ID.
- Improvements themselves have no write APIs yet.

## Proposed outcome

1. **`CreateImprovementType`, `CorrectImprovementType` and
   `DeleteImprovementType`** on `ImprovementsService`, served by the writer
   through a new mesh `ImprovementsWriteService`.
2. **No history.** A correction overwrites the old values. What a building
   was is recorded by which type each improvement row points to.
3. **Field masks with clearable fields**, over a new
   `ImprovementTypeFields` message whose `optional` fields let a masked
   `code` or `description` be cleared.
4. **Etags.** `ImprovementType` gains an `etag` encoding
   `system_updated_at`, with a kind of its own. Corrections and deletes
   accept one, and a stale one is `ABORTED`.
5. **Names are unique regardless of case and surrounding whitespace**,
   using the name key shared by the three lookup write features:
   lower-cased, with whitespace trimmed from its ends. Inner spaces,
   accents and punctuation are kept, because names can differ only by
   special characters. A clash is `ALREADY_EXISTS`, naming the type that
   holds the name. The schema's unique index on `name` becomes a unique
   index on the key.
6. **`code` stays non-unique.**
7. **`legacy_id` is set on create only.**
8. **Deletes refuse while anything refers to the type**, with
   `FAILED_PRECONDITION` naming up to 10 improvements: their attribute rows
   at any legal time, and their history rows, which have no foreign key.
9. **No authorization change.** The default policy lets any authenticated
   caller write, as it does for country writes.
10. **A minor release:** `feat:`, not `feat!:`.

## Constraints

- **The write pattern** of
  [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md):
  no `Update` verbs, a field mask, an etag on the read message, and a
  response message per RPC.
- **The read message doesn't change shape**, so `buf breaking` passes.
  Only the new `Fields` message has presence.
- **The name key needs a migration**, which the owner runs. A deployment
  whose names already share a key would fail it, so the spec says how
  that's found and fixed first. Stored names aren't rewritten.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds:** a proto change lands with its handlers and
  tests.
- **Synthetic data only.**

## Success criteria

- An admin can create, correct and delete improvement types through the
  gateway, and `GetImprovementTypes` shows the result with a fresh etag.
- A stale etag is `ABORTED`, and the write changes nothing.
- A name that matches another once lower-cased and trimmed is
  `ALREADY_EXISTS`. Names that differ only by punctuation or accents are
  both accepted.
- Deleting a type that any improvement row refers to, current, past or only
  in history, is `FAILED_PRECONDITION` and names the improvements.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test creates, corrects and deletes a type.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **The name key.** Whichever of the three lookup write features is specced
  first defines the key function. This one reuses it.
- **The mesh service.** `ImprovementsWriteService` would be new. When
  improvement writes come, they join it. Does anything about that later
  feature change how this one is laid out?
- **The other improvement lookups.** `improvement_conditions` and
  `improvement_qualities` have history tables and legal time, so they're
  not part of this intent.
- **Shared code** with land uses and affordance types.

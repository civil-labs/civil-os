# Intent: write APIs for land uses and land use types

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-07 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md), the write pattern for reference tables without history |

## Problem

Land uses and their types can only be changed by SQL. An admin frontend
that fixes a misspelt land use, adds a new one, or files one under a
different type has no API to call. A parcel's land use can be set through
`CreateParcel`, `CorrectParcel` and `ChangeParcel`, but only to a land use
that a loader already inserted.

The tables today:

- `core.land_uses` has an identity ID, a `public_id`, an optional
  `legacy_id`, an optional `land_use_type_id`, an optional `code`, a
  required `name` and an optional `description`. `name` and `legacy_id`
  are unique, but `name` only case-sensitively. `code` has no index.
- `core.land_use_types` has the same columns, without the type link.
- Neither table has legal time, voiding or a history twin. A `BEFORE
  UPDATE` trigger keeps `system_updated_at` current
  ([`../archive/lookup-system-updated-at/intent.md`](../archive/lookup-system-updated-at/intent.md)).
- `parcel_attributes.land_use_id` refers to `land_uses` with `ON DELETE
  RESTRICT`, and so does `land_uses.land_use_type_id` to
  `land_use_types`. `parcel_attributes_history.land_use_id` has no foreign
  key.
- `LandUsesService` has `GetLandUses` and `GetLandUseTypes`. Both return
  every row in an unpaginated map with no etag, and an unset `code` or
  `description` reads as `""`.

## Proposed outcome

1. **Create, correct and delete, for both tables:** `CreateLandUse`,
   `CorrectLandUse`, `DeleteLandUse`, `CreateLandUseType`,
   `CorrectLandUseType` and `DeleteLandUseType` on `LandUsesService`, served
   by the writer through a new mesh `LandUsesWriteService`. With no legal
   time, only the system-time verbs apply, as for countries.
2. **No history.** A correction overwrites the old values. A land use's
   meaning over time is recorded by which land use each parcel row points
   to, not by versions of the land use.
3. **Field masks with clearable fields.** Corrections take a field mask
   over new `LandUseFields` and `LandUseTypeFields` messages, whose
   `optional` fields let a masked `code`, `description` or type link be
   cleared. A land use's type must exist.
4. **Etags.** `LandUse` and `LandUseType` gain an `etag` encoding
   `system_updated_at`, with a kind of its own. Corrections and deletes
   accept one, and a stale one is `ABORTED`.
5. **Names are unique regardless of case**, within each table. A name
   that differs from another only in case is `ALREADY_EXISTS`, naming the
   row that holds it. The schema's unique index changes to match.
6. **`legacy_id` is set on create only.** It's the loaders' key, so the API
   doesn't rewrite it.
7. **Deletes refuse while anything refers to the row**, with
   `FAILED_PRECONDITION` naming up to 10 referrers. For a land use that's
   parcel attribute rows at any legal time, voided parcels included, and
   parcel attribute history rows, which have no foreign key. For a type,
   it's the land uses filed under it.
8. **A minor release.** Everything added is new RPCs, messages and fields,
   so the PRs are `feat:`, not `feat!:`.

## Constraints

- **The write pattern.** No `Update` verbs, a field mask, an etag on the
  read message, and a response message per RPC
  ([`../archive/address-writes/spec.md`](../archive/address-writes/spec.md)).
- **The read messages don't change shape.** Making `LandUse.code` and the
  like `optional` fails `buf breaking`. The reads keep returning `""` for
  unset values; only the new `Fields` messages have presence.
- **Case-insensitive names need a migration.** Agents change the HCL only,
  and the owner runs Atlas. A deployment whose names already clash by case
  would fail the migration, so the spec says how that's found and fixed
  first.
- **Loaders keep writing by SQL**, so the API adds no batch writes, and
  nothing in it may assume it's the only writer.
- **Every commit builds:** a proto change lands with its handlers and
  tests.
- **Synthetic data only.**

## Success criteria

- An admin can create, correct and delete land uses and land use types
  through the gateway, and the reads show the result with a fresh etag.
- A stale etag is `ABORTED`, and the write changes nothing.
- A name that matches another in any case is `ALREADY_EXISTS`, on create
  and on correction.
- Deleting a land use that any parcel row refers to, current, past,
  voided or only in history, is `FAILED_PRECONDITION` and names the
  parcels. Deleting a type that any land use has is refused the same way.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test creates, corrects and deletes one of each.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Is `code` unique?** If codes identify a land use, the way country
  codes do, a unique index makes sense. It's another migration, and
  existing codes may clash.
- **How case-insensitive?** `lower(name)`, or `core.search_normalize(name)`
  as country names use, which also folds accents and spacing.
- **Moving a land use to another type** is a correction of its type link.
  Does anything cached or derived from the type name need refreshing?
- **Merging two land uses**, by repointing their parcels, is a legal-time
  write on parcel rows. It's out of scope here unless the spec finds a
  reason it can't wait.
- **Authorization.** The default policy allows any authenticated caller.
  Should these writes stay open, as country writes do, leaving deployments
  to restrict them by method in their own policy?
- **Shared code.** Improvement types and affordance types get the same
  pattern in their own intents. The spec may factor the writer so they can
  reuse it.

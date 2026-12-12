# Intent: write APIs for zoning

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md), the write pattern for records with legal time |
| **Siblings** | [`../parcel-affordance-writes/intent.md`](../parcel-affordance-writes/intent.md), which writes the rows that put parcels in a zoning; [`../archive/affordance-type-writes/intent.md`](../archive/affordance-type-writes/intent.md) |

## Problem

Zoning districts can only be changed by SQL. A planning department that
adopts a new district, or amends a district's height limit, has no API to
record it, and an admin frontend can't fix a misspelt name.

The tables today:

- `core.zoning` is the record: an identity ID, a `public_id`, a unique
  optional `legacy_id`, and `is_voided` with `voided_at`.
- `core.zoning_attributes` holds its values over legal time: a required
  `name` and `code`, and optional `max_far`, `min_lot_size_sq_m`,
  `max_height_m`, `max_dwelling_units_per_hectare` and
  `max_lot_coverage_pct` (in `(0, 1]`). Nothing stops one zoning's rows
  from overlapping in legal time, unlike every other attribute table.
  Neither `name` nor `code` is unique.
- Both have history twins and history triggers.
- `parcel_affordances.zoning_id` refers to `zoning` with `ON DELETE
  RESTRICT`.
- `ZoningService.GetZoning` returns every non-voided zoning with its
  attribute row valid now, in feet and acres, in an unpaginated map. It has
  no `legal_as_of`, no legal bounds and no etag, and an unset limit reads
  as `0`.

## Proposed outcome

1. **The legal-time verb set** of the template, on `ZoningService`, served
   by the writer through a new mesh `ZoningWriteService`: `CreateZoning`,
   `CorrectZoning`, `ChangeZoning`, `RetireZoning`, `VoidZoning`,
   `MoveZoningBoundary` and `RemoveZoningBoundary`. A district amended by
   ordinance is a `Change` at the ordinance's effective date; a typo is a
   `Correct`.
2. **A read that can carry etags and bounds.** Either `GetZoning` gains
   `legal_as_of`, legal bounds and an `etag`, or a new paged read by ID
   does (the spec picks; `buf breaking` decides what `GetZoning` can
   gain).
3. **Feet and acres on writes**, to match reads. The writer converts to
   the stored metric units, as parcel writes do.
4. **Field masks with clearable limits.** A masked limit left unset clears
   it.
5. **No overlapping attribute rows.** The schema gains the exclusion
   constraint the other attribute tables have, so a zoning has one set of
   values at any legal time.
6. **Retire and void respect affordances.** Retiring a zoning that a
   parcel affordance row still refers to after the retire time is
   `FAILED_PRECONDITION`, naming up to 10 parcels; the affordances are
   ended first, through their own writes. Voiding a zoning that any
   affordance row refers to, at any legal time, is refused the same way.
7. **`legacy_id` is set on create only.**
8. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **The write pattern.** No `Update` verbs, a field mask, legal bounds
  and an etag on the read message, and a response message per RPC.
- **`GetZoning` doesn't change shape** in a way `buf breaking` refuses.
- **The exclusion constraint needs a migration**, which the owner runs. A
  deployment with overlapping rows would fail it, so the spec says how
  they're found and fixed first.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds:** a proto change lands with its handlers and
  tests.
- **Synthetic data only.**

## Success criteria

- An admin can create, correct, change, retire, void and move the
  boundaries of a zoning through the gateway, and a read shows the result
  with its bounds and a fresh etag.
- A stale etag is `ABORTED`, and the write changes nothing.
- A limit written in feet reads back in feet, within rounding.
- Overlapping attribute rows for one zoning are refused by the database.
- Retiring or voiding a zoning that affordances still name is refused and
  names the parcels.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test creates, changes and retires a zoning.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Unique names or codes.** Should `code` be unique among zonings live at
  the same legal time? Districts are usually known by code, but a renamed
  district can reuse an old one.
- **Precision.** The limits are `numeric(6,2)` in metric units. Converting
  from feet can round; does the writer refuse values that don't round-trip,
  or accept the rounding?
- **Unset limits on read.** They read as `0` today. Making them `optional`
  fails `buf breaking`; the new read, if there is one, can give them
  presence.
- **Rezoning a parcel** is a write on affordances, not on zoning. Does the
  spec need an atomic "replace this district with that one for these
  parcels" call, or is that a client loop?

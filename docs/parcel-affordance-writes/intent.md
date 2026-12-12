# Intent: write APIs for parcel affordances

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Depends on [`../archive/affordance-type-writes/intent.md`](../archive/affordance-type-writes/intent.md) for `AffordancesService` and the zoning-type property. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md), the write pattern for records with legal time |
| **Siblings** | [`../zoning-writes/intent.md`](../zoning-writes/intent.md); [`../archive/parcel-writes/spec.md`](../archive/parcel-writes/spec.md), which left affordance writes out of scope |

## Problem

A parcel's zoning, overlays and other rights can only be changed by SQL. A
rezoning, a granted variance or a recorded deed restriction has no API, and
the parcel writes' cascade can only end affordance rows, never create or
correct one.

The table today:

- `core.parcel_affordances` links a parcel to an affordance type and,
  optionally, a zoning, over a `legal_valid_range`. It also has a free-text
  `source`, a `precedence_rank` (default 100), and its own `max_far`,
  `min_lot_size_sq_m`, `max_height_m`, `max_dwelling_units_per_hectare`
  and `max_lot_coverage_pct`, which a variance or restriction can set
  without a zoning.
- `chk_require_origin` makes affordances of type ID 1 name a zoning; the
  affordance type intent replaces it with a per-type property.
- An exclusion constraint stops one parcel's rows for the same zoning
  overlapping in legal time. Rows without a zoning aren't constrained.
- It has a history twin and trigger. Parcel retires and boundary moves end
  or trim its rows.
- No read returns affordances. Parcel reads return the public IDs of the
  zonings a parcel's affordances name, at a legal time; types, ranks,
  sources and the row's own limits aren't visible.

## Proposed outcome

1. **A read:** `GetAffordancesByParcelId` on `AffordancesService`, returning
   each affordance row of up to 100 parcels at `legal_as_of`, with its type,
   zoning, source, rank, limits, legal bounds and an `etag`. Under the RPC
   placement rule it returns affordances, so it lives on
   `AffordancesService`, not `ParcelsService`.
2. **The legal-time verb set** on `AffordancesService`, served by the
   writer: `CreateAffordance`, `CorrectAffordance`, `ChangeAffordance`,
   `RetireAffordance`, `VoidAffordance`, `MoveAffordanceBoundary` and
   `RemoveAffordanceBoundary`. Each affordance row has a `public_id`, so an
   affordance is a record of its own whose rows are its timeline (or, if the
   spec finds that wrong, each row is the record; see open questions).
3. **References must exist and be live.** The parcel must be non-voided and
   live over the row's whole legal range. A named zoning must be
   non-voided, with attribute rows covering that range. The type must
   exist, and a type that requires a zoning needs one.
4. **Feet and acres on writes**, as for zoning.
5. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **The write pattern** of the template.
- **The parcel cascade keeps working.** Rows these writes create are ended
  and trimmed by parcel retires and boundary moves like any other.
- **The zoning-type rule is the database's**, from the affordance type
  intent; the writer maps its violation to `FAILED_PRECONDITION` rather
  than re-implementing it.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- An admin can read a parcel's affordances, and create, correct, change,
  retire, void and move the boundaries of one through the gateway.
- A stale etag is `ABORTED`, and the write changes nothing.
- A row outside its parcel's life, naming a voided or out-of-range zoning,
  or missing a required zoning, is refused and changes nothing.
- Two rows for the same parcel and zoning that overlap are refused.
- Writer and reader integration tests cover each RPC and error. Gateway
  tests map, forward `traceparent`, and return `UNAVAILABLE` without a
  writer. An e2e smoke test rezones a parcel.
- `buf breaking` passes, and the public README documents the read and the
  writes.

## Open questions (carry into spec)

- **What the record is.** Is an affordance a timeline of rows sharing an
  identity (needs a record table or a grouping column), or is each row its
  own record, with `Change` replaced by retire-and-create? The table has
  no parent today.
- **Precedence.** What does `precedence_rank` decide, and should reads
  resolve it (an "effective limits" read) or leave it to clients?
- **Overlap without a zoning.** Should two overlays or variances of the
  same type on one parcel be allowed to overlap?
- **Limits on the row versus the zoning.** Is a row limit an override of
  its zoning's, or a separate constraint? The answer decides what an
  effective-limits read returns.
- **`source`.** Free text, or a reference to a recording or ordinance?

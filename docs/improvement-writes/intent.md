# Intent: write APIs for improvements

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/parcel-writes/spec.md`](../archive/parcel-writes/spec.md), the write pattern for a composite record with attributes and geometry |
| **Siblings** | [`../archive/improvement-type-writes/`](../archive/improvement-type-writes/), [`../improvement-condition-writes/intent.md`](../improvement-condition-writes/intent.md), [`../improvement-quality-writes/intent.md`](../improvement-quality-writes/intent.md) |

## Problem

Buildings and other improvements can only be changed by SQL. A permit that
adds a garage, a field visit that recounts bedrooms, or a demolition has no
API to record it. Improvement types have writes; the improvements that use
them don't.

The tables today:

- `core.improvements` is the record: an identity ID, a `public_id`, a
  unique optional `legacy_id`, and `is_voided` with `voided_at`.
- `core.improvement_attributes` holds its values over legal time, with no
  overlap: a required `address_id` and `improvement_type_id`, an optional
  condition and quality, and optional `area_sq_m`, `full_bathrooms`,
  `half_bathrooms`, `bedrooms`, `units`, `year_built`,
  `effective_year_built`, two modifier overrides and a `properties` JSON
  object of at most 5000 bytes.
- `geo.improvement_geometry` holds its footprint over legal time, with no
  overlap: a required web geometry (`MultiPolygonZ`, EPSG:4326) and an
  optional legal geometry with its local SRID and vertical datum.
- `core.parcel_improvements` links it to a parcel over legal time, with an
  `is_primary` flag. One improvement sits on at most one parcel at a time,
  and a parcel has at most one primary improvement at a time.
- `improvement_parties`, `improvement_valuations` and
  `real_property_transfer_party_improvements` refer to it.
- Every table has a history twin and trigger.
- `ImprovementsService` reads improvements by ID, address and party, at a
  legal time, with their parcels, parties and values. They have no legal
  bounds or etag.

## Proposed outcome

1. **Two verb sets, as for parcels.** `CreateImprovement` writes the
   attributes, optional geometry and the first parcel link.
   `RetireImprovement` and `VoidImprovement` act on the whole improvement.
   `Correct`, `Change`, `Move…Boundary` and `Remove…Boundary` come for the
   attributes (`…Improvement`) and the geometry (`…ImprovementGeometry`),
   each with its own etag kind. All on `ImprovementsService`, served by the
   writer through `ImprovementsWriteService`.
2. **Parcel links get their own verbs**, since an improvement can move
   between parcels (a lot line adjustment) or gain a primary flag without
   any attribute changing. Names for the spec.
3. **Reads gain legal bounds and etags** for the attribute row, and a read
   of geometry rows, as `GetParcelGeometriesByParcelId` did for parcels.
4. **Square feet on writes**, to match reads.
5. **References must exist and be live.** The address must be live over
   the attribute row's legal range, as for parcels. The type, condition
   and quality must exist and, for conditions and qualities, be live over
   that range. Linked parcels must be non-voided and live over the link's
   range.
6. **The cascade.** Retiring an improvement, or moving its boundaries
   inward, ends or trims its geometry, parcel links, ownership and
   valuation rows, with the parcel writes' rules: a row that would be
   emptied or split is `FAILED_PRECONDITION`, and a transfer that names
   the improvement in uncovered time blocks it.
7. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **Improvements may span parcels in future.** The one-parcel rule will
  be relaxed. Link writes and their messages are lists and per-link
  records; nothing in the API may assume one parcel per improvement.
- **The write pattern** of the templates.
- **A parcel retire ends improvement links, not improvements.** That
  stays as it is.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- An admin can create, correct, change, retire, void and move the
  boundaries of an improvement and its geometry, and link it to and
  unlink it from parcels, through the gateway.
- A stale etag is `ABORTED`, and the write changes nothing.
- Referencing a dead address, a retired condition or a voided parcel is
  refused and changes nothing.
- Retiring an improvement ends its child rows, and a child row that would
  be emptied blocks it.
- Writer and reader integration tests cover each RPC and error. Gateway
  tests map, forward `traceparent`, and return `UNAVAILABLE` without a
  writer. An e2e smoke test creates an improvement on a parcel, changes
  its bedrooms and retires it.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Is the address required?** `improvement_attributes.address_id` is
  `NOT NULL`, but outbuildings often have none. Relax it, or require one?
- **Primary improvement.** Does linking a new primary improvement end the
  old one's flag, or is it `FAILED_PRECONDITION`?
- **Geometry input.** GeoJSON for web geometry and WKT for legal, as for
  parcels? The columns carry Z; what does a 2D input become?
- **Area from geometry.** Compute `area_sq_m` from the footprint when it's
  unset, as parcels do for land area, or never (floor area isn't
  footprint)?
- **Splitting the work.** One spec for attributes, geometry and links, or
  links in a second spec?

# Intent: assigning parcels to a neighborhood by polygon

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Siblings** | [`../archive/neighborhood-writes/intent.md`](../archive/neighborhood-writes/intent.md), which assigns one parcel at a time and leaves this out; [`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md), for work too large for one call |

## Problem

Planners draw neighborhoods with legal standing, such as wards and
districts, as shapes on a map. The neighborhood writes
([`../archive/neighborhood-writes/intent.md`](../archive/neighborhood-writes/intent.md))
put one parcel in a neighborhood per call. To redraw a ward, the
caller works out which parcels fall inside the new shape, and then makes
one write for each, with no single preview and no atomic result: a
failure partway leaves the area half redrawn.

The alternatives today are a load by SQL, which needs database access, or
a client that does the spatial work itself from the parcel tiles.

## Proposed outcome

1. **One RPC assigns by shape.** It takes a definition, a neighborhood and
   a polygon in EPSG:4326 GeoJSON, and `effective_from`. It assigns every non-voided parcel whose geometry
   falls inside the polygon at that time.
2. **A preview first.** The same request, with a validate-only flag
   ([AIP-163](https://google.aip.dev/163)), returns the parcels it would
   assign, move from another neighborhood, or skip, and changes nothing.
3. **All or nothing.** The assignments land in one transaction, with one
   `trace_id`, or not at all. Each is checked by the same rules as the
   single writes: a parcel's life, the neighborhood's definition, and the
   timeline rules.
4. **The usual write rules.** History is kept by the triggers, and the
   default policy applies. `buf breaking` passes.

## Constraints

- **The single writes stay the model.** Each assignment the RPC makes must
  be one that the neighborhood writes could have made.
- **Parcels with no geometry** can't be placed by shape. They're reported
  and skipped, never guessed.
- **Size.** A whole county is a large batch. Above some size, the work
  belongs to the batch job service ([`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md))
  as a long-running operation, not one synchronous call.
- **No real places.** Tests and fixtures use the synthetic parcel grid.

## Success criteria

- A caller previews, and then applies, the assignment of every parcel in a
  polygon to one neighborhood, through the gateway.
- Parcels already in that neighborhood are untouched. Parcels in another
  neighborhood are moved by the same rule as a single write. Parcels with
  no geometry are reported.
- A failure on any parcel changes nothing, and the error names the
  parcels by `public_id`.
- An e2e smoke test assigns a block of fixture parcels by polygon and reads
  their neighborhoods back.

## Open questions (carry into spec)

- **What "inside" means.** Possible rules: a parcel's point on surface lies
  in the polygon, most of its area does, or all of it does. Edge parcels
  differ between these, and the preview should show which rule decided.
- **Which parcels it moves.** It could move parcels already assigned to
  another neighborhood, or only fill parcels with none. A parcel outside
  the polygon but in the neighborhood could be left alone or unassigned.
- **Storing the shape.** Neighborhoods have no geometry. Keeping the
  polygon, perhaps as a legal-time row per neighborhood, would let the map
  draw it and a later run reapply it, but it adds a geometry table that
  the tile server would publish.
- **Synchronous limit.** The parcel count above which the RPC refuses and
  points to a job, or whether it always runs as a job.
- **Legal time.** An assignment by polygon from T. Should it also
  cover a parcel that only starts to exist inside the polygon after T?

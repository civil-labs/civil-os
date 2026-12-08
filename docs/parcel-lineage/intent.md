# Intent: parcel splits, combinations and lineage

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-06 |
| **Status** | Draft, spawned by [`../archive/parcel-writes/spec.md`](../archive/parcel-writes/spec.md) and written in its PR. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

Lot splits and combinations are a parcel's main lifecycle events. With the
parcel write APIs, a split is a `RetireParcel` of the parent and a
`CreateParcel` for each child: several calls that can half-succeed, and no
record that the children came from the parent. Appraisers and clerks need
that lineage to trace a parcel's history, value it across a split, and
answer "what was this land before?".

## Proposed outcome

- A record of lineage: which parcels a parcel came from, at what legal time,
  and whether by split, combination or another change.
- Atomic `SplitParcel` and `CombineParcels` RPCs that retire the parents,
  create the children and record the lineage in one transaction.
- A read that walks lineage both ways.

## Questions for the spec

- **Schema:** a lineage table (`parcel_lineage`: parent, child, legal time,
  kind), so the owner generates the migration.
- **What carries over** to the children: address, land use, ownership,
  zoning, neighborhoods, improvements. Copied, chosen by the caller, or left
  for follow-up writes?
- **Geometry:** must the children's shapes cover the parent's exactly, or
  is that left unchecked, as topology is today?
- **Land area:** computed for each child from its geometry, as on create?
- **Boundary adjustments** between two parcels that both survive: are they
  lineage, or just geometry changes on each?
- **Correcting a split** recorded wrongly: voiding a child, or undoing the
  whole split?
- **Recording lineage for existing parcels** that were split before this
  feature, without changing their timelines.

## Out of scope

- Topology checks between unrelated parcels.
- Subdivision plats and the documents behind a split.

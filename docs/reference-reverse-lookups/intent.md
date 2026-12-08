# Intent: reverse lookups by land use, land use type and improvement type

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Placement rule** | [`../archive/reverse-lookups-by-returned-type/spec.md`](../archive/reverse-lookups-by-returned-type/spec.md): an RPC lives on the service of the records it returns |
| **Related** | [`../archive/land-use-writes/spec.md`](../archive/land-use-writes/spec.md) and [`../archive/improvement-type-writes/intent.md`](../archive/improvement-type-writes/intent.md), whose deletes are refused while anything refers to the row |

## Problem

The API can go from a record to its reference data, but not back:

- A parcel names its land use (`ParcelDetails`, `GetLandUseIdByParcelId`),
  but there's no way to list **the parcels with a land use**.
- A land use names its type, but the only way to list **the land uses of a
  type** is to read every land use with `GetLandUses` and filter on the
  client.
- An improvement names its type, but there's no way to list **the
  improvements of a type**.

Clients need these lookups:

- **Admin frontends.** Before correcting or deleting a land use or type, an
  admin needs to see what uses it. A refused delete names only 10
  referrers. To recode a land use, or to move its parcels to another one, an
  admin needs the full list.
- **Analysis.** Valuation work groups parcels by land use and improvements
  by type: equity studies, ratio studies, and the downloaders in
  [`../roll-exports/intent.md`](../roll-exports/intent.md) when they want one
  class of property rather than the whole roll.
- **The records app.** A land use or improvement type page can list what
  has it, as an address page already lists its parcels and improvements.

## Proposed outcome

Three read RPCs, each on the service of what it returns:

1. **`ParcelsService.GetParcelsByLandUseId`**: the parcels whose land use,
   at `legal_as_of`, is this one. The same shape as `GetParcelsByAddressId`:
   - an optional `legal_as_of` (default now);
   - pagination with `first` and `after`;
   - results ordered by `parcel_id`, each with its `feature_id` when it has
     geometry;
   - voided parcels left out;
   - an unknown land use has no parcels.
2. **`LandUsesService.GetLandUsesByLandUseTypeId`**: the land uses of a
   type, as full `LandUse` records with their etags. Land uses have no legal
   time, so there's no `legal_as_of`.
3. **`ImprovementsService.GetImprovementsByImprovementTypeId`**: the
   improvements whose type, at `legal_as_of`, is this one. The same shape as
   `GetImprovementsByAddressId`: paginated, ordered by `improvement_id`,
   leaving out voided improvements and those on no visible parcel.

Each gets a mesh RPC on the returned type's existing read service, a reader
query, a gateway handler, and tests at every level, as the existing reverse
lookups do.

## Constraints

- **Reads only.** No schema change unless the spec finds one of the queries
  needs an index (see open questions). No writes, no change to the delete
  rules.
- **Placement and naming follow the existing rules.** An RPC lives on the
  service of the records it returns; `Get<Records>By<Reference>Id`. The
  request and response messages follow `GetParcelsByAddressId` and
  `GetImprovementsByAddressId`.
- **Additive.** Every public change is new, so `buf breaking` passes and it
  ships as a minor release of the public API.
- **Visibility matches the other reads.** Current reads hide voided parcels
  and improvements, and read legal rows at `legal_as_of`, as every other
  parcel and improvement read does.
- **Large result sets.** A common land use or improvement type can cover
  most of a jurisdiction's parcels or improvements. The lookups must page
  in bounded time on a full roll, not only on the fixtures.
- **Synthetic data only** in tests, fixtures and docs.
- **Authorization:** reads, open to any authenticated caller under the
  default policy, like the other reads.

## Success criteria

- `GetParcelsByLandUseId` for a fixture land use returns exactly the
  fixture parcels with it at `legal_as_of`. A parcel whose land use was
  corrected or changed appears only at the legal times its rows have that
  land use, and a voided parcel never appears.
- `GetLandUsesByLandUseTypeId` for a fixture type returns exactly its land
  uses, with the same etags `GetLandUses` gives them.
- `GetImprovementsByImprovementTypeId` does the same for improvements,
  leaving out voided improvements and those on no visible parcel.
- An unknown ID returns an empty result, not `NOT_FOUND`, as the other
  reverse lookups do. A malformed ID is `INVALID_ARGUMENT`.
- Paging through either paginated lookup with `first = 1` returns every
  result once, in order. A cursor from one lookup is rejected by another.
- On a database with many parcels per land use, a page returns quickly.
  The spec sets the bound and how it's measured.
- The public README lists the three RPCs, and the gateway, reader and e2e
  tests cover them.

## Open questions (carry into spec)

- **Indexes for ordered paging.** `idx_parcel_attributes_land_use_id` and
  `idx_improvement_attributes_improvement_type_id` find the rows, but a
  page ordered by parcel or improvement ID, filtered by legal time, may
  have to sort every match first. Does each lookup need a composite index
  (reference ID, owner ID), and with what effect on write cost and on the
  migration's locks?
- **Paginate the land use list?** A type has few land uses, and
  `GetLandUses` is unpaginated. Paging would match the other reverse
  lookups and leave room for growth, at some cost in simplicity.
- **What each result carries.** IDs and `feature_id`, as
  `GetParcelsByAddressId` gives, or full records, saving a second call to
  `GetParcelsWithImprovementSummaryByParcelId` or `GetImprovementsById`? Is
  an improvement's `parcel_ids` needed, as `AddressImprovement` has?
- **A count.** Pages carry no total. An admin deciding whether to delete or
  recode a land use wants to know "how many". Is a total, or a separate
  count RPC, in scope?
- **History.** A refused delete counts old versions of parcels and
  improvements too. The lookups read at one legal time, so a land use only
  an old version uses lists nothing. Is a "used at any time" mode needed for
  admins, or is the delete error enough?
- **Other references.** Zoning, neighborhoods and affordance types have the
  same gap. Do they belong here, or in their own intents once a client
  needs them?

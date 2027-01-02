# civil-os public API

The contract that civil-os clients use. The gateway serves these services over
[ConnectRPC](https://connectrpc.com), which also accepts gRPC and gRPC-Web, on
one port.

| Package | Service | What it serves |
|---|---|---|
| `civil.public.parcels.v1` | `ParcelsService` | Parcel details, each with the legal bounds and `etag` of the attribute row it was read from; parcel geometry rows (`GetParcelGeometriesByParcelId`), each with its shapes, bounds and `etag`; attribute lookups by parcel or map feature, parcel extents (bounding boxes), stats, comparables, address search (`SearchParcelsAddresses`, paginated), the parcels at an address or held by a party (paginated). Writes: `CreateParcel`, `CorrectParcel`, `ChangeParcel`, `RetireParcel`, `VoidParcel`, `MoveParcelBoundary`, `RemoveParcelBoundary`, `CorrectParcelGeometry`, `ChangeParcelGeometry`, `MoveParcelGeometryBoundary`, `RemoveParcelGeometryBoundary` (see [Writes](#writes)). See [Parcels without geometry](#parcels-without-geometry). |
| `civil.public.improvements.v1` | `ImprovementsService` | Improvements by ID, with their parcels, owners and values; improvement types, each with an `etag` of its own, conditions and qualities; and the improvements at an address or held by a party (paginated). Writes: `CreateImprovementType`, `CorrectImprovementType`, `DeleteImprovementType` (see [Writes](#writes)). |
| `civil.public.landuses.v1` | `LandUsesService` | Land uses and land-use types, each with an `etag` of its own (`GetLandUses`, `GetLandUseTypes`), unpaginated. Writes: `CreateLandUse`, `CorrectLandUse`, `DeleteLandUse`, `CreateLandUseType`, `CorrectLandUseType`, `DeleteLandUseType` (see [Writes](#writes)). |
| `civil.public.zoning.v1` | `ZoningService` | Zoning designations |
| `civil.public.affordances.v1` | `AffordancesService` | Affordance types (the kinds of right a parcel has, such as base zoning or an overlay), each with `requires_zoning` and an `etag` of its own (`GetAffordanceTypes`), unpaginated. Writes: `CreateAffordanceType`, `CorrectAffordanceType`, `DeleteAffordanceType` (see [Writes](#writes)). |
| `civil.public.neighborhoods.v1` | `NeighborhoodsService` | Neighborhood definitions, and neighborhoods with their definition, optionally filtered by definition, each with an `etag` of its own; and parcels' dated neighborhood assignments (`GetParcelNeighborhoodsByParcelId`). Every read accepts Connect GET. Writes: `CreateNeighborhood`, `CorrectNeighborhood`, `DeleteNeighborhood`, `CreateNeighborhoodDefinition`, `CorrectNeighborhoodDefinition`, `DeleteNeighborhoodDefinition`, `CreateParcelNeighborhood`, `CorrectParcelNeighborhood`, `ChangeParcelNeighborhood`, `RetireParcelNeighborhood`, `DeleteParcelNeighborhood`, `MoveParcelNeighborhoodBoundary`, `RemoveParcelNeighborhoodBoundary` (see [Writes](#writes)). |
| `civil.public.valuations.v1` | `ValuationsService` | Valuations |
| `civil.public.transfers.v1` | `RealPropertyTransfersService` | Real property transfers by transfer, parcel, map feature or party, with grantors, grantees, shares, codes and recordings. Paginated. |
| `civil.public.addresses.v1` | `AddressesService` | Addresses by ID. Each carries the legal bounds and `etag` of the row it was read from, and its country's and administrative area's `id`s; the area also carries its own country's `id`. Countries (`GetCountries`, `GetCountriesByName`), each with an `etag` of its own; one country's names (`GetCountryNames`), with `own` marking its own name; and one country's administrative areas (`GetAdministrativeAreas`), each with an `etag`, all unpaginated. Writes: `CreateAddress`, `CorrectAddress`, `ChangeAddress`, `RetireAddress`, `VoidAddress`, `MoveAddressBoundary`, `RemoveAddressBoundary`; and for countries, `CreateCountry`, `CorrectCountry`, `DeleteCountry`, `AddCountryName`, `RemoveCountryName`; and for administrative areas, `CreateAdministrativeArea`, `CorrectAdministrativeArea`, `DeleteAdministrativeArea` (see [Writes](#writes)). |
| `civil.public.parties.v1` | `PartiesService` | Parties (owners, grantors, grantees) by ID, each with the legal bounds and `etag` of the row it was read from, and the parties with a mailing address (paginated). See [Parties without a mailing address](#parties-without-a-mailing-address). Writes: `CreateParty`, `CorrectParty`, `ChangeParty`, `RetireParty`, `VoidParty`, `MovePartyBoundary`, `RemovePartyBoundary` (see [Writes](#writes)). |
| `civil.public.operations.v1` | `OperationsService` | Long-running operations: `GetOperation`, `ListOperations` (newest first, by kind or state, paginated) and `CancelOperation`. The reads accept Connect GET. See [Long-running operations](#long-running-operations). |
| `civil.public.modeling.v1` | `ModelingDatasetsService` | Modeling datasets, snapshots of parcels, improvements, sales and prior values as Parquet files: `CreateModelingDataset` (starts an operation), `GetModelingDataset`, `ListModelingDatasets` (newest first, paginated) and `GetModelingDatasetDownloadUrls`. The reads accept Connect GET. See [Modeling datasets](#modeling-datasets). |
| `civil.public.modeling.v1` | `ModelingRunsService` | Modeling runs, the values and explanations a modeling tool made from a dataset, as files it uploads: `CreateModelingRunUploadUrls`, `CreateModelingRun` (starts an operation), `GetModelingRun`, `ListModelingRuns` (newest first, by dataset or value kind, paginated) and `GetModelingRunDownloadUrls`. The reads accept Connect GET. See [Modeling runs](#modeling-runs). |
| `civil.public.instance.v1` | `InstanceService` | Instance metadata and auth issuer (no token needed) |

Three packages only hold messages that other services share:
`civil.public.pagination.v1` (`PageInfo`), `civil.public.recordings.v1`
(`Recording`, a document recorded with the county clerk) and
`civil.public.storage.v1` (checksums and signed URLs).

Sales comparables are served by `ParcelsService.GetSalesComparables`.

### Where an RPC lives

An RPC lives on the service of the records it returns, whatever it looks
them up by. A link record, such as a parcel with a party's share, belongs to
the side the request doesn't name. So the parcels at an address are
`ParcelsService.GetParcelsByAddressId`, not an `AddressesService` RPC. See
[`reverse-lookups-by-returned-type`](../../../docs/archive/reverse-lookups-by-returned-type/spec.md).

The exception is an RPC that starts long work: it lives on its domain's
service and returns an `Operation` (see
[Long-running operations](#long-running-operations)).

Requests are validated with [protovalidate](https://protovalidate.com) rules
declared in the protos. For example, every parcel ID must be a UUID.

## Using it

- **TypeScript / JavaScript:** [`@civil-labs/civil-os-api`](https://www.npmjs.com/package/@civil-labs/civil-os-api)
  on npm. See [`sdk/js`](../../../sdk/js/README.md).
- **Go:** import `github.com/civil-labs/civil-os/api/gen/go/civil/public/<domain>/v1`
  and its `<domain>v1connect` client package.
- **Anything else:** the OpenAPI spec (`openapi.yaml`) is attached to every
  `public-api-v*` GitHub Release. You can also generate your own client from
  these protos with [buf](https://buf.build).

## Writes

Address writes follow [`docs/archive/address-writes/spec.md`](../../../docs/archive/address-writes/spec.md),
the pattern every write API uses, and parcel writes follow it too
([`docs/archive/parcel-writes/spec.md`](../../../docs/archive/parcel-writes/spec.md)).
Writes need a database writer: without one, they return `Unavailable`.

- **Legal rows.** A record's facts are kept as rows, each valid over a range
  of legal time. A read returns the row at `legal_as_of`, with its
  `legal_valid_from` and `legal_valid_to` (each unset when unbounded).
- **Corrections and changes are different RPCs.** No write is called
  `Update`, and the history of every write is kept.
  - "We recorded it wrong" is a correction, `CorrectAddress`: it rewrites
    one row in place, and its bounds don't move.
  - "The world changed on date T" is a change, `ChangeAddress`: it splits
    the row containing T, and the new row runs to where that row ended. A
    change where no row exists reopens the address.
  - "It stopped existing at T" is a retirement, `RetireAddress`: it ends the
    row containing T. Refused while anything refers to the address after T.
  - "It never existed" is a void, `VoidAddress`. Permanent, and refused
    while anything has ever referred to the address.
- **Boundary corrections.** A boundary is a time where one of a record's
  rows starts or ends. Only these two RPCs move or remove one already
  recorded, and every row meeting there moves together, so the timeline
  never gains a gap or an overlap by accident.
  - "The boundary was really at T′" is `MoveAddressBoundary`. It can't
    empty a row or pass another boundary: remove that one first. A move
    that uncovers legal time is refused while something refers to the
    address in it.
  - "The boundary was never real" is `RemoveAddressBoundary`. Two rows
    meeting there merge, with the values of the row named by `keep`
    ("that change never happened"). A retirement is undone, or a gap
    closed. The address's first start can't be removed: move it instead.
- **Field masks.** `Correct` and `Change` take the fields to write in
  `fields` and their names in `update_mask` ([AIP-134](https://google.aip.dev/134)). A field
  named in the mask and left unset is cleared. A field not named is left as
  it is. `Create` takes no mask: unset fields are null.
- **An area must belong to its country.** A write that sets `country_id` or
  `administrative_area_id` fails with `INVALID_ARGUMENT` when the area
  belongs to a different country, or the address has none. An area with no
  country set passes.
- **Formatted addresses.** When a write leaves `formatted_address` unset,
  it's built from the other fields. A correction to any part of it rebuilds
  it, unless the same request sends a new one.
- **Etags.** Send the `etag` of the row you read back with a write to that
  row ([AIP-154](https://google.aip.dev/154)): for a change or retirement,
  the row containing T; for a boundary move, either row meeting there; for a
  remove, the row that will span the boundary. A change that reopens the address acts on no row,
  so it takes no etag. `VoidAddress` doesn't check one. The write fails with
  `Aborted` if the row has changed since, and with `FailedPrecondition` if
  the etag is for a different row than the write acts on. Without an etag,
  the last write wins. Etags are opaque.
- **Responses.** Each write returns the `Address` as of the row it wrote,
  with that row's bounds and new etag, as a read would.
  `MoveAddressBoundary` returns both rows meeting at the boundary.
  `VoidAddress` returns nothing, since nothing readable remains.
- **Retries.** `CreateAddress` isn't safe to retry: a lost response and a
  retry make two addresses. A unique `legacy_id` guards imports.
  The other writes are: a repeated correction writes the same values, and a
  repeated change, retirement, void or boundary correction fails because
  the work is done. Treat
  that failure as success.
- **Reference data has only system-time writes.** Countries and their names
  have no legal time or history
  ([`docs/archive/country-writes/spec.md`](../../../docs/archive/country-writes/spec.md)).
  `CorrectCountry` overwrites, `DeleteCountry` removes the country while
  nothing refers to it, and names are added and removed one at a time. A
  rename keeps the old name as an alternative, and a country's own name
  can't be removed. `Country.etag` works as above, without the row
  matching: `Aborted` when the country has changed.
- **Administrative areas follow the same pattern**
  ([`docs/archive/administrative-area-writes/spec.md`](../../../docs/archive/administrative-area-writes/spec.md)).
  `name` can always be corrected, but `code` and `country_id` only while no
  version of any address uses the area, since stored formatted addresses
  hold the code; `DeleteAdministrativeArea` has the same condition.
- **Land uses and land use types follow it too**
  ([`docs/archive/land-use-writes/spec.md`](../../../docs/archive/land-use-writes/spec.md)).
  Their names are unique after normalization: case, whitespace at either
  end, and composed or decomposed accents don't make a new name, but inner
  spaces and punctuation do, so `"retail"` clashes with `"Retail"` and
  `"Retail."` doesn't. A name is stored trimmed of whitespace at either end.
  A clash is `AlreadyExists`, naming the row that holds the name. A masked
  field left unset is cleared, except `name`. `DeleteLandUse` is refused
  while any parcel has the land use, now or in an old version, and
  `DeleteLandUseType` while any land use has the type.
- **Improvement types follow the land use pattern**
  ([`docs/archive/improvement-type-writes/spec.md`](../../../docs/archive/improvement-type-writes/spec.md)):
  names are normalized, trimmed and unique in the same way, and
  `DeleteImprovementType` is refused while any improvement has the type,
  now or in an old version.
- **Affordance types follow it too**
  ([`docs/archive/affordance-type-writes/spec.md`](../../../docs/archive/affordance-type-writes/spec.md)),
  with the same name rules, and `DeleteAffordanceType` is refused while any
  parcel affordance has the type, now or in an old version.
  `requires_zoning` says whether an affordance of the type must name a
  zoning, and the database enforces it. Setting it on a type is
  `FailedPrecondition` while any affordance of the type has no zoning,
  naming up to 10 of their parcels. Masking it without a value is
  `InvalidArgument`; on create it defaults to false.
- **Neighborhoods and neighborhood definitions follow the land use
  pattern** ([`docs/archive/neighborhood-writes/spec.md`](../../../docs/archive/neighborhood-writes/spec.md)),
  with the same name rules, except that a neighborhood's name need only be
  unique within its definition. `CreateNeighborhood` fixes the
  neighborhood's definition for its life; an unknown one is
  `InvalidArgument`. `DeleteNeighborhood` is refused while any parcel's
  current assignment refers to it, but not for an old one: a deleted
  neighborhood stays in its history table for old records to find. And
  `DeleteNeighborhoodDefinition` while the definition has neighborhoods.
- **A parcel's neighborhood assignments follow the address pattern** over
  one timeline: the parcel's rows under one definition. They have no field
  mask, since a row's only value is its `neighborhood_id`.
  `CreateParcelNeighborhood` names only the neighborhood, which fixes the
  definition, and is `AlreadyExists` when the timeline has rows: use
  `ChangeParcelNeighborhood`. The other writes name the parcel and the
  definition, and a neighborhood they set must belong to it.
  `DeleteParcelNeighborhood` deletes the whole timeline, as a record made
  in error. `RetireParcelNeighborhood`, `MoveParcelNeighborhoodBoundary`
  and `RemoveParcelNeighborhoodBoundary` work as their address
  counterparts, except that nothing depends on an assignment's legal time,
  so uncovering time is never refused. A write that adds legal time,
  including a boundary move or removal, must lie inside the parcel's life.
  An unknown or voided parcel, or an unknown definition, is `NotFound`.
- **A parcel has two timelines.** Its attributes (`ParcelDetails`) and its
  shape (`ParcelGeometry`) are separate legal rows with separate bounds and
  etags: `CorrectParcel` acts on an attribute row, `CorrectParcelGeometry`
  on a geometry row. `CreateParcel` writes one of each from
  `effective_from`, or only the attribute row when it has no `geometry`.
  `web_geometry` is GeoJSON in EPSG:4326; `legal_geometry` is WKT in
  `local_srid`, and the two are set and cleared together. Invalid shapes
  are `InvalidArgument`, not repaired. When an attribute write leaves
  `land_area_sq_ft` unset (on create) or masks it without a value, it's
  computed from the parcel's shape; geometry writes don't recompute it.
  A reopening `ChangeParcel` must name `address_id` and `land_use_id`, and
  a reopening `ChangeParcelGeometry` must name `web_geometry` and lie inside
  the parcel's attribute rows. A parcel's shape keeps its `feature_id`
  across changes, so a map feature follows the parcel.
- **Retiring a parcel ends its child rows.** `RetireParcel` at T also ends,
  at T, the parcel's geometry, ownership, affordance, neighborhood,
  improvement and valuation rows that contain T. It's refused, changing
  nothing, when one of those rows starts at or after T (it would be
  emptied), or a transfer names the parcel at or after T; the message names
  up to 10. A later `ChangeParcel` reopens the parcel, but those rows stay
  ended. `VoidParcel` changes no rows, and is refused while any transfer
  names the parcel.
- **Parcel boundary corrections** work on each timeline as the address ones
  do, with `MoveParcelBoundary` and `RemoveParcelBoundary` on the attribute
  rows and `MoveParcelGeometryBoundary` and `RemoveParcelGeometryBoundary`
  on the geometry rows. An attribute move that shortens the parcel's life
  (its first start later, an end earlier, or a gap wider) trims the same
  child rows a retirement ends, in the time it uncovers, and is refused in
  the same cases. A row that gains time must have its address over that
  time; a geometry row that gains time must stay inside the attribute rows.
  Removing a parcel's first start, or its first shape's start, is refused:
  move it instead.
- **Parties follow the address pattern**
  ([`docs/archive/party-writes/spec.md`](../../../docs/archive/party-writes/spec.md)), on
  one timeline of name and mailing address. A name is stored trimmed of
  whitespace at either end, 1 to 500 characters, and needn't be unique. It
  can't be cleared, so a reopening `ChangeParty` must name it. A masked
  `mailing_address_id` left unset clears it: the address is unknown. A set
  one must exist over the whole row written, and so must the address of a
  row that a boundary correction grows. Party writes never change who owns
  what, which changes through transfers, so they're refused while ownership
  depends on the party: `RetireParty` at T, and a `MovePartyBoundary` that
  shortens the party's life, while it owns a parcel or improvement in the
  time they remove, or is named in a transfer then; `VoidParty` while it
  owns one at any time, or is named in any transfer. Ownership of a voided
  parcel or improvement doesn't count. The message names up to 10 of those
  records. Messages name parties only by `party_id`, never by name or
  address.
- **Every etag names the type of row it came from.** Sending a country's
  etag to an area write, or any other mix, is `InvalidArgument`.

## Pagination

APIs that can return many results are paginated with cursors.
`RealPropertyTransfersService` was the first, followed by the reverse lookups
(`ParcelsService.GetParcelsByAddressId` and `GetParcelsByPartyId`,
`ImprovementsService.GetImprovementsByAddressId` and
`PartiesService.GetPartiesByAddressId`),
`ParcelsService.SearchParcelsAddresses`,
`OperationsService.ListOperations`,
`ModelingDatasetsService.ListModelingDatasets` and
`ModelingRunsService.ListModelingRuns`. They share these rules:

- **Request:** `optional int32 first` (the page size) and
  `optional string after` (a cursor from a previous page).
- **Response:** `repeated <Thing> <things>` (the page's results, named for
  what they are, such as `transfers` or `parcels`; search's are `hits`) and a
  `civil.public.pagination.v1.PageInfo page_info`. Page with
  `page_info.end_cursor`. Results carry no cursor of their own.
- **Page size:** `first` is 1 to 100, and defaults to 25 when unset. A larger
  value is rejected with `InvalidArgument`, not reduced. The limits are part of
  the contract and the same on every instance.
- **Reading every page:** repeat the request with
  `after = page_info.end_cursor` while `page_info.has_next_page` is true. Use
  `has_next_page`, not the number of results, to detect the end.
- **Cursors are opaque.** Don't parse or build them. A cursor is only valid
  with the same filter (IDs, time range, or search query) as the request it
  came from; otherwise the request fails with `InvalidArgument`. `first` may
  change between pages. A `ListOperations` cursor whose operation has since
  been deleted also fails with `InvalidArgument`: start again from the
  first page.
- **Consistency:** pages are keyset-based, so results added or removed between
  requests don't shift later pages. The lookups have no snapshot: each page
  reads "now" again. **Search pages share a snapshot:** when `legal_as_of` is
  unset, the first page fixes "now", and later pages resolve at that time, so
  ranks don't move between pages.
- **Search has a cap.** `SearchParcelsAddresses` returns at most 1,000 hits
  across all pages. After that, `has_next_page` is false: refine the query.
- Only forward pagination (`first` / `after`) is supported for now.

## Long-running operations

Work that takes minutes, such as making a modeling dataset, runs in the
background. The RPC that starts it lives on its domain's service and
returns at once with an `Operation` (`civil.public.operations.v1`).
`ModelingDatasetsService.CreateModelingDataset` and
`ModelingRunsService.CreateModelingRun` are the ones so far.

To follow an operation:

1. Call `OperationsService.GetOperation` with its `id`. It accepts Connect
   GET, so it's cheap to poll.
2. Back off between polls, from 1 second to 30: 1, 2, 4, 8, 16, 30, 30, …
3. Stop when `done` is true. Then `result` is set: `response` when the
   state is `STATE_SUCCEEDED` and the kind has a result (its message type
   depends on the kind), or `error` (a `google.rpc.Status`) when the state
   is `STATE_FAILED` or `STATE_CANCELLED`. A failed operation's
   `error.details` may say more, such as a `google.rpc.BadRequest` naming
   the rows it rejected.

While it runs, the state is `STATE_QUEUED` or `STATE_RUNNING`, and
`progress` (`done`, and `total` when known) may say how far it has got. `attempt` counts its
starts: an attempt that fails with an error that may pass, or whose worker
stops, is retried after a wait, so a job can be seen to start again.

`CancelOperation` cancels a queued operation at once, and asks a running
one to stop: it ends `STATE_CANCELLED` at its next safe point, unless it
finishes first. Cancelling a finished operation changes nothing.

`ListOperations` lists operations newest first, optionally by `kind` (such
as `core.operation_retention`) and `state`, and is paginated (see
[Pagination](#pagination)).

Finished operations are kept for 30 days by default, then deleted:
`GetOperation` is `NOT_FOUND` after that. What an operation made, such as a
dataset or a run, is kept. Instances without job-runner answer `CancelOperation` and
the RPCs that start work with `UNAVAILABLE`, and run no jobs.

For now, any caller the instance's policy allows can read and cancel any
operation. Operation IDs are random.

## Searching parcels by address

`ParcelsService.SearchParcelsAddresses` takes free text (`query`, 1 to 200
characters, with at least 3 letters or digits) and returns visible parcels
whose address at `legal_as_of` matches, best first. Case and punctuation are
ignored, so `12, FIXTURE-way` finds the same parcels as `12 Fixture Way`.
Hits are ranked: addresses starting with the query, then those with a word
starting with it, then those containing it, then similar ones (typos). Each
hit has the `parcel_id`, its `feature_id`, the `address_id` that matched and
its `formatted_address`. Load details with
`GetParcelsWithImprovementSummaryByParcelId`. Owner names, parcel numbers,
abbreviations (`St` and `Street`) and accents aren't matched yet.

## Parcels without geometry

A parcel's shape is a legal timeline of its own, and a parcel may have no
shape at a legal time: a condominium unit, or one not yet drawn. Parcel reads
still return such a parcel, with no `feature_id`. It has no extent, no tile,
and isn't found by the `...ByFeatureId` lookups.

## Parties without a mailing address

A party's mailing address may be unknown. Party reads still return such a
party, with no `mailing_address_id` or `mailing_address`, and it is still an
owner, grantor or grantee wherever it was one. `GetPartiesByAddressId` never
returns it. A party whose address is voided or has no record at the legal
time is read the same way.

## Neighborhoods

Parcels are grouped into neighborhoods under *neighborhood definitions*,
such as wards or planning districts. An instance can have several
definitions. Every definition is dated: a parcel's neighborhood under it
depends on the legal time. Each neighborhood belongs to one definition, and
its name is unique within it, so two definitions can each have a "North".
A parcel has at most one neighborhood per definition at a time.

1. **Pick a definition.** `NeighborhoodsService.GetNeighborhoodDefinitions`
   returns every definition, keyed by ID, with its `name`.
2. **List its neighborhoods.** `GetNeighborhoods` with
   `neighborhood_definition_id` returns that definition's neighborhoods,
   including any it assigns no parcel to. Without it, you get every
   neighborhood. Each carries its `neighborhood_definition_id`.
3. **Read a parcel's neighborhood.** Either:
   - `GetParcelNeighborhoodsByParcelId` with up to 100 parcel IDs returns
     each parcel's assignment row under every definition, or only under
     `neighborhood_definition_id`, at `legal_as_of` (defaults to now), with
     the row's legal bounds and `etag`. A parcel with no row under a
     definition then has none listed; unknown and voided parcels are left
     out.
   - Or pass the definition's ID on
     `ParcelsService.GetParcelsWithImprovementSummaryByParcelId` (or
     `...ByFeatureId`), with `legal_as_of`. `ParcelDetails.neighborhood_id`
     is unset when no definition is requested, or the parcel has no
     neighborhood under it then. There is no default definition.

Every `NeighborhoodsService` read has no side effects, so it can be called
with Connect GET and cached.

## Values

A valuation holds a market and an assessed value for each parcel's land and for
each improvement. `ValuationsService.GetValuations` lists the valuations. Name
one with `valuation_id` to read its values:

- `GetParcelsWithImprovementSummaryByParcelId` and `...ByFeatureId` return a
  parcel's `market_land_value` and `assessed_land_value`, and the totals for
  its improvements. A parcel's value is its land value plus those totals.
- `GetImprovementsById` returns one improvement's `market_value` and
  `assessed_value`.

**The valuation alone picks the values.** `legal_as_of` decides everything else
in the response, such as the owner, the land use and which improvements are
listed, but not the values. So an older valuation can be read beside the
parcel's current record.

**The improvement totals cover the buildings that were on the parcel at the
valuation's date.** One demolished since still counts, and one built since
doesn't. So adding up values over `improvement_ids`, which are the improvements
at `legal_as_of`, doesn't always give the totals.

| Improvement total | Meaning |
|---|---|
| `0.0000` | The parcel had no improvements at the valuation's date, or theirs were worth nothing |
| Unset | No `valuation_id` was given, or it's unknown; or the parcel had improvements with no value in the valuation; or its state then isn't recorded |

## Modeling datasets

A modeling dataset is a snapshot of the jurisdiction's parcels, improvements,
sales and prior values, as Parquet files with a JSON manifest, for tools that
fit land and property value models. `ModelingDatasetsService`
(`civil.public.modeling.v1`) makes and serves them.

**Requesting one.**

1. Call `CreateModelingDataset` with `sales_since`, the start of the sales
   window. Optionally give:
   - `legal_as_of`, the legal date the dataset describes and the end of the
     sales window. It defaults to now.
   - `transfer_code_ids` (up to 1,000), to include only sales with at least
     one of these codes.
   - `valuation_id`, to include that valuation's values.
2. Follow the operation it returns (see
   [Long-running operations](#long-running-operations)). It takes seconds to
   minutes, depending on the county's size. Its `response` is the
   `ModelingDataset`.
3. Call `GetModelingDatasetDownloadUrls` with the dataset's `id`, and
   optionally the files you want. Download each `target` before it expires in
   15 minutes, and check it against its checksum (see
   [Downloading](#uploading-and-downloading-files)).

A dataset never changes, whatever is corrected later: `read_at` says when
the database was read. Asking again makes another. `ListModelingDatasets`
lists them newest first, and `GetModelingDataset` returns one. The three
reads accept Connect GET. Instances without job-runner answer
`CreateModelingDataset` with `UNAVAILABLE`.

**What's in it.**

- The parcels live at `legal_as_of`, and those a sale in the dataset covers,
  even if retired since. The improvements on them.
- The sales in the window. A sale whose parcels and improvements are all
  voided is left out.
- Voided records are left out everywhere, as in the API's reads, and so is
  an improvement that has only ever been on voided parcels.
- Buyers, sellers and owners aren't in it.

### Versions

The files with `valid_from` and `valid_to` hold **versions**: a row says what
was true of a record from `valid_from` until just before `valid_to`. Null
means no start, or still in effect. A record has a row for the version at
`legal_as_of`, and one for each earlier version in effect when it was sold, so
one record can have several rows. Each version is there once.

```python
import pandas as pd

parcels = pd.read_parquet("parcels.parquet")
sales = pd.read_parquet("sales.parquet")
sale_parcels = pd.read_parquet("sale_parcels.parquet")

def at(table, when):
    """The versions in effect at a time: one, or one per row."""
    return table[
        (table["valid_from"].isna() | (table["valid_from"] <= when))
        & (table["valid_to"].isna() | (table["valid_to"] > when))
    ]

# The universe to value: one row per parcel, as of the dataset's legal date.
universe = at(parcels, pd.Timestamp("2026-01-01T00:00:00Z"))  # legal_as_of

# What was sold: one row per sale and parcel, as it was on the day.
sold = sale_parcels.merge(sales, on="sale_id").merge(parcels, on="parcel_id")
sold = at(sold, sold["transfer_timestamp"])
```

The files are versioned apart: a parcel redrawn in 2024 has two rows in
`parcel_geometry` and may have one in `parcels`. Apply the same rule to each.

### Files and columns

This is **schema version `1.0`**. Each file is `<name>.parquet`, and the
manifest `manifest.json`. IDs are the API's UUIDs, as strings. Timestamps are
UTC, in microseconds. A column marked `?` can be null.

| File | One row per | Columns |
|---|---|---|
| `parcels` | version of a parcel's attributes | `parcel_id` string, `legacy_id` string?, `valid_from` timestamp?, `valid_to` timestamp?, `land_use_id` string, `address_id` string?, `land_area_sq_m` double?, `frontage_m` double?, `depth_m` double?, then `properties.*` |
| `parcel_geometry` (GeoParquet) | version of a parcel's shape | `parcel_id` string, `valid_from` timestamp?, `valid_to` timestamp?, `geometry` geometry, `centroid_longitude` double?, `centroid_latitude` double?, `geodesic_area_sq_m` double |
| `parcel_neighborhoods` | version of a parcel's place in a neighborhood | `parcel_id` string, `neighborhood_id` string, `valid_from` timestamp?, `valid_to` timestamp? |
| `improvements` | version of an improvement's attributes | `improvement_id` string, `legacy_id` string?, `valid_from` timestamp?, `valid_to` timestamp?, `improvement_type_id` string, `improvement_condition_id` string?, `improvement_quality_id` string?, `address_id` string?, `area_sq_m` double?, `full_bathrooms` int32?, `half_bathrooms` int32?, `bedrooms` int32?, `year_built` int32?, `effective_year_built` int32?, `units` int32?, `depreciation_modifier_override` decimal(5,4)?, `quality_adjustment_modifier_override` double?, then `properties.*` |
| `parcel_improvements` | version of an improvement's place on a parcel | `parcel_id` string, `improvement_id` string, `is_primary` boolean, `valid_from` timestamp?, `valid_to` timestamp? |
| `sales` | transfer | `sale_id` string, `legacy_id` string?, `transfer_timestamp` timestamp, `transfer_amount` decimal(19,4)?, `deed_book` string?, `deed_page` string? |
| `sale_parcels` | sale and parcel it covers | `sale_id` string, `parcel_id` string, `transferred_share` decimal(9,4)? |
| `sale_improvements` | sale and improvement transferred on its own | `sale_id` string, `improvement_id` string, `transferred_share` decimal(9,4)? |
| `sale_codes` | sale and transfer code | `sale_id` string, `transfer_code_id` string |
| `parcel_values` | parcel, for the valuation requested | `parcel_id` string, `market_value` decimal(19,4), `assessed_value` decimal(19,4) |
| `improvement_values` | improvement, for the valuation requested | `improvement_id` string, `market_value` decimal(19,4), `assessed_value` decimal(19,4) |
| `land_uses` | land use | `land_use_id` string, `land_use_type_id` string?, `code` string?, `name` string |
| `land_use_types` | land use type | `land_use_type_id` string, `code` string?, `name` string |
| `improvement_types` | improvement type | `improvement_type_id` string, `code` string?, `name` string |
| `improvement_conditions` | improvement condition | `improvement_condition_id` string, `legacy_id` string?, `name` string, `depreciation_modifier` decimal(5,4) |
| `improvement_qualities` | improvement quality | `improvement_quality_id` string, `legacy_id` string?, `name` string, `quality_adjustment_modifier` double |
| `neighborhoods` | neighborhood | `neighborhood_id` string, `neighborhood_definition_id` string, `legacy_id` string?, `name` string |
| `neighborhood_definitions` | neighborhood definition | `neighborhood_definition_id` string, `legacy_id` string?, `name` string |
| `transfer_codes` | transfer code | `transfer_code_id` string, `transfer_code_type_id` string?, `legacy_id` string?, `name` string, `description` string? |
| `transfer_code_types` | transfer code type | `transfer_code_type_id` string, `legacy_id` string?, `name` string, `description` string? |
| `addresses` | address | `address_id` string, `formatted_address` string, `locality` string?, `postal_code` string?, `administrative_area_code` string?, `country_code` string?, `longitude` double?, `latitude` double? |

- **Without a valuation**, a dataset has no `parcel_values` and no
  `improvement_values`.
- **With one**, they hold its values for the parcels and improvements in the
  dataset, whatever the `legal_as_of`. A building demolished before
  `legal_as_of` isn't in the dataset, unless a sale brings it in, so adding up
  `improvement_values` by parcel doesn't always give the parcel's total in that
  valuation.
- **A parcel without geometry** is in `parcels` and not in
  `parcel_geometry`. Geometry is MultiPolygons in EPSG:4326:
  `geopandas.read_parquet` reads it.
- **`transferred_share`** is the buyers' shares added up: 1 is the whole.
- **The lookups**, from `land_uses` down, hold only what the other files
  refer to, once each, as of `legal_as_of`. Every key in the files is found
  in its lookup. A key to an address, condition or quality that is voided,
  or has no record by `legal_as_of`, is null.
- **`properties.*`** are the office's own characteristics: one column per
  top-level key in the records' `properties`, such as `properties.view`.
  They are `double`, `boolean` or `string` when every value is one, and
  otherwise `string`, holding JSON. A key that would repeat another column's
  name, or a number too large for a double, fails the operation with
  `FAILED_PRECONDITION`, naming it.

**`manifest`** has the `schema_version`, `dataset_id`, `legal_as_of`,
`read_at`, `sales_since`, `transfer_code_ids`, `valuation` (its `id` and
`valuation_date`, or null) and `files`. Each file has its `name`, `format`
(`parquet` or `geoparquet`), `row_count`, `size_bytes`, `sha256` and
`columns`, `properties.*` included, each with its `name`, `type` and
`nullable`. Read it first: it says what the other files hold.

### Field names and versions

Name a field `<file>.<column>`, such as `parcels.land_area_sq_m` or
`improvements.properties.view`, with the dataset's ID.

`schema_version` is `<major>.<minor>`:

- a new file or column raises the minor version: a tool written for `1.0`
  reads `1.1`, ignoring what it doesn't know;
- removing or renaming one, or changing its type or meaning, raises the
  major version, and is a breaking change to this API.

Check the major version, and the minor only when you need something added
since. `properties.*` columns differ between offices and datasets, and aren't
part of the version.

## Modeling runs

A modeling run is the result of fitting models to a
[modeling dataset](#modeling-datasets): a value for each parcel, and what's
needed to explain and check those values. Any tool can upload one.
`ModelingRunsService` (`civil.public.modeling.v1`) checks each run against its
dataset before recording it, so every recorded run can be read the same way.

**Uploading one.**

1. Call `CreateModelingRunUploadUrls` with each file's `name`, size, content
   type and SHA-256. JSON files are `application/json`, and Parquet files
   `application/vnd.apache.parquet`.
2. Upload each file to its URL within 15 minutes (see
   [Uploading](#uploading-and-downloading-files)). Ask again for one that
   expires.
3. Call `CreateModelingRun` with the upload IDs, within 7 days. It's safe to
   retry: the same uploads never make two runs.
4. Follow the operation it returns (see
   [Long-running operations](#long-running-operations)). Its `response` is the
   `ModelingRun`.

**When the files break a rule**, the operation fails with `INVALID_ARGUMENT`
and there's no run. Its `error.details` holds a `google.rpc.BadRequest` with up
to 100 problems, found in one pass. Each `field` is a file and column, such as
`predictions.value`, or a manifest key, such as `manifest.revises_id`. Each
`description` says what's wrong, in how many rows, with up to 5 example IDs. Fix
them all and upload every file again. This package doesn't include
`google.rpc.BadRequest`, so a client needs its generated code to read one.

**Reading runs.** A run never changes. `GetModelingRun` returns one, and
`ListModelingRuns` lists them newest first, optionally for one `dataset_id`, one
`value_kind`, or both. `GetModelingRunDownloadUrls` returns signed URLs for its
files. The three reads accept Connect GET. Instances without job-runner answer
the two uploading RPCs with `UNAVAILABLE`.

### Run files and columns

This is **format version `1.0`**. Upload each Parquet file under the name here,
and `manifest` and `settings` as JSON.

| File | One row per | Columns |
|---|---|---|
| `predictions` | valued parcel | `parcel_id` string, `model_group` string, `value` number, `allocation_area` string (allocation runs only) |
| `sales` | sale the models used | `sale_id` string, `model_group` string, `adjusted_price` number?, `fold` int32?, `held_out_value` number? (may be left out), `in_ratio_study` boolean, `is_vacant` boolean |
| `allocations` | allocation area | `allocation_area` string, `land_share` number, `typical_value` number, `typical_land_area_sq_m` number |
| `contributions_parcels` | valued parcel | `parcel_id` string, `base_value` number, then a number? for each variable |
| `contributions_sales` | sale in `sales` | `sale_id` string, `base_value` number, `prediction` number, then a number? for each variable |
| `parcel_features` | valued parcel | `parcel_id` string, then a value? for each run-made variable |
| `sale_features` | sale in `sales` | `sale_id` string, then a value? for each run-made variable |
| `parcel_model_weights` | valued parcel and model | `parcel_id` string, `model` string, `weight` number |
| `sale_model_weights` | sale and model | `sale_id` string, `model` string, `weight` number |

- **Every run has** `manifest`, `settings`, `predictions` and `sales`.
  `contributions_parcels` and `contributions_sales` are optional. The others are
  required when the run needs them, as below, and refused when it doesn't.
- **Names are exact.** An unlisted file, column or manifest key is an error.
- **IDs** are the dataset's `parcel_id` and `sale_id`: lower-case UUIDs, as
  strings. Each appears once in a file, except in the weights files.
- **A number** may be `float`, `double` or `decimal`. Money is in the dataset's
  currency. `NaN` and infinity are errors.
- **Only columns marked `?`** can hold nulls.
- **Encodings** may be any of Parquet's except `DELTA_BYTE_ARRAY`, which common
  tools don't use by default.
- **Row order** doesn't matter.
- **No personal data:** no names of owners, buyers or sellers in any file,
  including `settings` and `notes`.
- **Limits:** 1 MiB for `manifest`, 10 MiB for `settings`, and 5000 MiB and 500
  columns for each Parquet file.

**`predictions`** holds the final value of each parcel the run valued. Each
parcel must be in the dataset, and in effect on its `legal_as_of`. A run needn't
value every parcel. Negative values are allowed, and counted.

**`sales`** holds the sales the models used:

- `adjusted_price` is the price the models used, if it isn't the dataset's.
- `fold` is the test fold that held the sale out, and null if it was only
  trained on. Sales with the same number were held out together.
- `held_out_value` is the final model's value for the sale when it was held out.
  A sale with one has a `fold`.
- `in_ratio_study` says whether the tool judged its results on this sale. If so,
  the sale has a `held_out_value`. Use that for a ratio study, never
  `predictions`, whose models trained on the same sales.
- `is_vacant` says whether the tool treated it as a sale of vacant land.

**The contributions files** say how much each variable adds to each value, in
money, such as SHAP values. They have a row for every row of `predictions` and
`sales`.

- `base_value` plus the row's contributions should equal the value: `value` in
  `predictions`, or `prediction`, the final model's value for what was sold.
- A row is **off** if the gap is more than 5% of the value (or of 1, if the value
  is smaller than that). A file is refused if more than 1% of a group's rows are
  off, and more than one row is. The run records each group's largest gap and
  its number of rows off.
- A null means the variable isn't in any of that group's models, so within a
  group a column is all null or has none.
- A categorical variable is one column. Add its categories' columns together.

**The weights files** are for groups whose `ensemble` is `median`, `mean` or
`local`. `parcel_model_weights` goes with `contributions_parcels`, and
`sale_model_weights` with `contributions_sales`. They give each model's weight in
each row's value. A row's weights are more than 0 and add up to 1. Models with no
weight in a row aren't listed.

**The features files** hold the values of the run-made variables (see
[The manifest](#the-manifest)). `parcel_features` is required if there are any,
and `sale_features` if there's also a `contributions_sales`.

**`settings`** is the tool's own settings, as any JSON object. It should be
enough to repeat the run in that tool. civil-os stores it without reading it.

### The manifest

| Key | Meaning |
|---|---|
| `format`, `format_version` | `civil-os.modeling-run` and `1.0` |
| `dataset_id` | The dataset the run was made from |
| `revises_id` | The run this one is a new version of, or null. It has the same `value_kind`, and may be of another dataset. |
| `value_kind` | `property` for the values of land and buildings together, or `land` for [land alone](#land-runs) |
| `property_run_id`, `land_method`, `land_method_description` | For [land runs](#land-runs). Null for a property run. |
| `valuation_date` | The date the values are for, as `YYYY-MM-DD` |
| `tool` | The `name` and `version` of what made the run |
| `notes` | Free text, or null |
| `model_groups` | Each group of parcels modeled together: the `id` used in the files, its `name`, and the `models` behind its final value. With more than one model, `ensemble` is `median`, `mean` (weighted or not), `local` (one model chosen by location) or `other`. `ensemble_description` is required for `other`. |
| `variables` | Every variable in the final models. Empty only if the run has no contributions. |

A variable's `name` is its column's name: lower-case letters, digits and
underscores, starting with a letter. It has a `label` to show people, a `type`
(`number`, `boolean` or `string`), and a `field` that says where its values are:

- **`"source": "dataset"`**: the model saw exactly the dataset's value, as of
  `legal_as_of`, or the day of the sale. `name` is a field of `parcels`,
  `land_uses`, `land_use_types` or `neighborhoods`, or a number in
  `parcel_geometry`, such as `parcels.land_area_sq_m`. One of `neighborhoods`
  also has a `neighborhood_definition_id`.
- **`"source": "run"`**: the run worked the value out, such as by adding up a
  parcel's buildings, and stores it in the features files. It needs a
  `description` of how, and may have a `unit`.

### Land runs

A property run can't explain a land value, so land values have a run of their
own, with `value_kind` `land`. Each `value` is for the land as if vacant, and
only vacant sales can be in the ratio study. `property_run_id` may name the
property run it goes with, of the same dataset and `valuation_date`.

`land_method` says how the land was valued. `held_out_value` and `prediction`
always value the same thing as the price used:

| `land_method` | How it works | Rules for `sales` |
|---|---|---|
| `vacant_sales` | A model of vacant sales | Every sale has `is_vacant` true |
| `buildings_zeroed` | A property model, with each parcel's buildings set to zero | |
| `residual` | A model of what's left after subtracting the buildings' value | A sale that isn't vacant has an `adjusted_price`, with the buildings taken out |
| `allocation` | A share of what's typical in each area, spread by land size | As for `residual`. There may be no sales. |
| `other` | Anything else | |

`land_method_description` is required for `allocation` and `other`.

An `allocation` run has an `allocations` file, with the numbers behind each
area's land rate: `land_share` × `typical_value` ÷ `typical_land_area_sq_m`. Its
areas are exactly those in `predictions.allocation_area`. A share is more than 0
and at most 1. A share of each parcel's own value isn't an allocation: use
`other`.

### A sample run

Three houses, valued by the median of three models. An empty cell is a null.

`manifest`:

```json
{
  "format": "civil-os.modeling-run",
  "format_version": "1.0",
  "dataset_id": "3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10",
  "revises_id": null,
  "value_kind": "property",
  "property_run_id": null,
  "land_method": null,
  "land_method_description": null,
  "valuation_date": "2026-01-01",
  "tool": {"name": "Example tool", "version": "1.0.0"},
  "notes": null,
  "model_groups": [
    {"id": "houses", "name": "Houses", "models": ["gbm", "mra", "multi_mra"], "ensemble": "median", "ensemble_description": null}
  ],
  "variables": [
    {
      "name": "land_area_sq_m",
      "label": "Land area",
      "type": "number",
      "field": {"source": "dataset", "name": "parcels.land_area_sq_m"}
    },
    {
      "name": "bldg_area_sq_m",
      "label": "Building area",
      "type": "number",
      "field": {"source": "run", "unit": "sq_m"},
      "description": "Sum of improvements.area_sq_m over the parcel's buildings"
    }
  ]
}
```

`settings`:

```json
{"seed": 7, "folds": 5}
```

`predictions`:

| parcel_id | model_group | value |
|---|---|---|
| 00000000-0000-4000-8000-000000000001 | houses | 254000 |
| 00000000-0000-4000-8000-000000000002 | houses | 198000 |
| 00000000-0000-4000-8000-000000000003 | houses | 310000 |

`sales`, of which the last was only trained on:

| sale_id | model_group | adjusted_price | fold | held_out_value | in_ratio_study | is_vacant |
|---|---|---|---|---|---|---|
| 11111111-0000-4000-8000-000000000001 | houses | | 0 | 249000 | true | false |
| 11111111-0000-4000-8000-000000000002 | houses | 201500 | 1 | 206000 | true | false |
| 11111111-0000-4000-8000-000000000003 | houses | | | | false | false |

`contributions_parcels`. The first row is 240000 + 6000 + 8000 = 254000, the
parcel's value:

| parcel_id | base_value | land_area_sq_m | bldg_area_sq_m |
|---|---|---|---|
| 00000000-0000-4000-8000-000000000001 | 240000 | 6000 | 8000 |
| 00000000-0000-4000-8000-000000000002 | 240000 | -12000 | -30000 |
| 00000000-0000-4000-8000-000000000003 | 240000 | 20000 | 50000 |

`contributions_sales`:

| sale_id | base_value | prediction | land_area_sq_m | bldg_area_sq_m |
|---|---|---|---|---|
| 11111111-0000-4000-8000-000000000001 | 240000 | 251000 | 6000 | 5000 |
| 11111111-0000-4000-8000-000000000002 | 240000 | 198000 | -12000 | -30000 |
| 11111111-0000-4000-8000-000000000003 | 240000 | 300000 | 15000 | 45000 |

`parcel_features`:

| parcel_id | bldg_area_sq_m |
|---|---|
| 00000000-0000-4000-8000-000000000001 | 150 |
| 00000000-0000-4000-8000-000000000002 | 95 |
| 00000000-0000-4000-8000-000000000003 | 240 |

`sale_features`:

| sale_id | bldg_area_sq_m |
|---|---|
| 11111111-0000-4000-8000-000000000001 | 145 |
| 11111111-0000-4000-8000-000000000002 | 95 |
| 11111111-0000-4000-8000-000000000003 | 235 |

`parcel_model_weights`. Each value is the middle model's, so that model has all
the weight:

| parcel_id | model | weight |
|---|---|---|
| 00000000-0000-4000-8000-000000000001 | gbm | 1 |
| 00000000-0000-4000-8000-000000000002 | mra | 1 |
| 00000000-0000-4000-8000-000000000003 | multi_mra | 1 |

`sale_model_weights`:

| sale_id | model | weight |
|---|---|---|
| 11111111-0000-4000-8000-000000000001 | gbm | 1 |
| 11111111-0000-4000-8000-000000000002 | mra | 1 |
| 11111111-0000-4000-8000-000000000003 | gbm | 1 |

### Run format versions

`format_version` is `<major>.<minor>`. A new optional key or file raises the
minor version. Anything that would break a reader or an uploader raises the
major version, and is a breaking change to this API. civil-os refuses a version
it doesn't know.

## Vector tiles

Map tiles aren't part of this protobuf API. The gateway serves them over plain
HTTP, with the same bearer token as the RPCs:

- `GET /tiles/get_parcel_tiles/{z}/{x}/{y}` returns a Mapbox Vector Tile of
  parcel geometries.
- `GET /tiles/get_parcel_tiles` returns its [TileJSON](https://github.com/mapbox/tilejson-spec),
  which map libraries such as MapLibre can use as a source URL.

The tiles are served by [Martin](https://maplibre.org/martin/) behind the
gateway. Which tile sources are published, and whether the TileJSON is a
guaranteed contract, is decided by
[`docs/tile-source-allowlist`](../../../docs/tile-source-allowlist/intent.md).
Until then, treat `get_parcel_tiles` as the only supported source.

## Uploading and downloading files

Features that store files have their own RPCs: to ask for an upload URL and
to use the upload, or to download. [Modeling runs](#modeling-runs) are
uploaded and downloaded, and [modeling datasets](#modeling-datasets) are only
downloaded. They share the messages in `civil.public.storage.v1`. Files go straight between the client
and the store through signed URLs, never through the API, and the server
chooses every object key.

**Uploading:**

1. Call the feature's upload-URL RPC with its `UploadRequestFields`: the
   file's `size_bytes` (1 to 5000 MiB, or the feature's lower limit), its
   `content_type`, and one or more `checksums`, each with a different
   algorithm.
2. The response holds an `UploadTarget`. Its `method` is a `oneof`. Today
   the server only answers with `single`: one request with the whole file
   as its body. Send `single.method` to `single.url` with exactly
   `single.required_headers` and the file as the body. Send no bearer token:
   the URL is its own authorization. HTTP clients and browsers set
   `Content-Length` from the body, and it must be the declared size.
3. **A client that finds no method it knows must fail** with an "unsupported
   upload method" error, never guess. Later methods (multipart, for files
   over 5000 MiB) will only be sent to clients that say they accept them.
4. Upload before `expires_at` (15 minutes). Then call the feature's RPC that
   uses the upload, with `upload_id`. The server checks the file's size and
   checksum before it records it. A file that doesn't match is refused
   (`FailedPrecondition`), and you must ask for a new upload URL.

**Checksums.** The server decides which algorithms it accepts, per kind of
file. Today that's SHA-256 only (`CHECKSUM_ALGORITHM_SHA256`), as lower-case
hex. Send every algorithm you can compute; the server uses the one it
prefers and ignores the rest. If none is accepted, the RPC fails with
`InvalidArgument` and an `UnsupportedChecksum` error detail that lists the
accepted algorithms, most preferred first: compute one and ask again. There
is no separate call to discover them.

**Browsers need a streaming hash.** `crypto.subtle.digest` hashes a buffer
held whole in memory, which a large file can't be. Use a streaming
implementation, such as a WebAssembly one (`hash-wasm`), fed the file in
chunks.

**Downloading.** A feature's download RPC returns a `DownloadTarget`: a
`GET` in `request`, valid until `expires_at` (15 minutes), and the file's
`checksum` as recorded, to check what you downloaded. Range requests work
on it. A file that hasn't been recorded has no download.

## Versioning and compatibility

This directory is released on its own, separately from the app:

- **Tags:** `public-api-vX.Y.Z`. The npm package has the same version.
- **Version bumps:** release-please reads conventional commits that touch this
  directory. Before 1.0, a breaking change bumps the minor version, and a
  `feat` bumps the patch.
- **Breaking-change check:** CI runs `buf breaking` against the last
  `public-api-v*` tag on every PR. A breaking change fails the check unless the
  PR title marks it as breaking (`feat!:`).

The mesh protos (`api/proto/mesh`) are internal to civil-os, have no
compatibility promise, and are not published.

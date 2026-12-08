# Spec: parcel write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-06 |
| **Status** | Draft. Decisions were made by the owner in the brainstorm of 2026-12-06, except those marked *proposed*, which the owner reviews in this PR. Accepted when merged. |
| **Intent** | None. This spec was written without one. |

This spec adds write APIs for parcels: create, correct, change, retire and
void a parcel, and correct its legal boundaries. It applies the write
pattern in [`../archive/address-writes/spec.md`](../address-writes/spec.md#the-write-pattern)
and replaces `UpdateParcel`. Rules that the pattern already states aren't
repeated here; this spec covers what is different about parcels. The order
of the work goes in `plan.md`.

## Background

- `core.parcels` holds a parcel's identity: `public_id`, `legacy_id`
  (unique), `is_voided` and `voided_at`. It has no legal time.
- A parcel's facts are in **two legal timelines**, each with its own
  exclusion constraint against overlap for one parcel:
  - `core.parcel_attributes`: `address_id` and `land_use_id` (both
    `NOT NULL`), `land_area_sq_m`, `frontage_m`, `depth_m` and `properties`
    (`jsonb`, at most 5,000 bytes).
  - `geo.parcel_geometry`: `geom_web` (`MultiPolygon`, EPSG:4326,
    `NOT NULL`), `geom_legal` (`MultiPolygon` in `local_srid`, nullable),
    `local_srid` and `feature_id`. `feature_id` is generated per row and is
    the ID the tile server and the `…ByFeatureId` reads use. A second
    exclusion constraint stops one `feature_id` overlapping itself in legal
    time, so consecutive rows may share it.
- **Child rows** refer to a parcel, each over a `legal_valid_range`:
  `parcel_parties` (ownership), `parcel_affordances` (zoning),
  `parcel_neighborhood_definitions` (only rows with `is_legal` have a
  range; the others have none), `parcel_improvements` and
  `parcel_valuations`. `real_property_transfer_party_parcels` refers to a
  parcel from a transfer, which has a `transfer_timestamp` and no legal
  range.
- History triggers copy every updated or deleted row of these tables into
  its `*_history` twin, as for addresses.
- **The public API speaks feet.** `ParcelDetails` returns
  `land_area_sq_ft`, `frontage_ft` and `depth_ft`. The database stores
  metres, and the reader and `UpdateParcel` convert.
- **`ParcelDetails` has no geometry.** Clients get shapes from the tile
  server and extents from `GetParcelExtentsWGS84ByParcelId`.
- **A parcel with no geometry row can't be read.** Every parcel read
  inner-joins `geo.parcel_geometry` at the legal time
  (`services/database-reader/parcels.go`, `addresses.go`, `parties.go`,
  `parcel_search.go`). Fixture parcel 21 exists to show this.
- The only write is `UpdateParcel`, a system-time correction of the row
  valid now, with no field mask, legal time or response body.

## Decisions

| Question | Decision |
|---|---|
| Composite record | **Separate verb sets for attributes and geometry.** `CreateParcel` writes both, and `RetireParcel` and `VoidParcel` act on the whole parcel. `Correct`, `Change`, `Move…Boundary` and `Remove…Boundary` come twice: `…Parcel` acts on an attribute row and `…ParcelGeometry` on a geometry row, each with its own etag. Every RPC acts on rows of one timeline, as in the template. |
| A parcel's legal life | **Its attribute timeline.** Geometry rows must lie inside it ([Geometry inside the parcel's life](#geometry-inside-the-parcels-life)). |
| Geometry on create | **Optional.** A parcel can exist without a drawn shape (a condominium unit, or one waiting for GIS). Reads return such a parcel with no `feature_id` ([Reads](#reads)). |
| Retire and child rows | **Child rows that contain T are ended at T** in the same transaction. A child row that starts at or after T is `FailedPrecondition`, naming up to 10. Retiring never deletes recorded facts. |
| Boundary corrections that shorten the parcel's life | **The same cascade.** Children are trimmed to the parcel's new life, and a child row that would be emptied is `FailedPrecondition`. |
| Void | **Children are hidden with the parcel** and not touched. Voiding a parcel that a transfer refers to is `FailedPrecondition`, naming up to 10 transfers. |
| Land area | **Computed from geometry when not supplied** (owner, 2026-12-06). See [Land area](#land-area). |
| Units | **Feet and square feet on writes**, to match reads. The writer converts to metres. |
| `properties` | **Replaced whole.** One mask path, `properties`, a JSON object. |
| Geometry input | **GeoJSON** (`Polygon` or `MultiPolygon`, EPSG:4326) for the web geometry. *Proposed:* the legal geometry is **WKT** with its `local_srid`, since GeoJSON has no CRS other than WGS 84. Invalid geometry is `InvalidArgument`, not repaired. |
| `feature_id` | **Kept across geometry changes.** A `ChangeParcelGeometry` row reuses the parcel's `feature_id`, so a parcel keeps one tile ID over its life. A geometry row that reopens the parcel after a gap also reuses the last one. |
| References | **The address and land use must exist, and the address must be live over the whole legal range of the attribute row written** ([References](#references)). |
| Overlap between parcels | **Not checked.** Topology is out of scope. |
| Etag kinds | **`parcel_attributes` and `parcel_geometry`**, new kinds in `internal/etag`. |
| Splits and combinations | **Out of scope**, in their own intent, [`../parcel-lineage/intent.md`](../../parcel-lineage/intent.md). Until then a split is a retire and creates, with no recorded lineage. |
| `UpdateParcel` | **Removed in this release.** `CorrectParcel` replaces it. The public API release is breaking (`feat!:`). |
| Reading geometry | *Proposed:* **a new read, `GetParcelGeometriesByParcelId`**, returning each parcel's geometry row with its bounds and etag. A client can't send a geometry etag or edit a shape it can't read. |
| Responses | *Proposed:* **attribute writes return `ParcelDetails`; geometry writes return the new `ParcelGeometry`.** Each is the message that carries its part's bounds and etag, as the template asks of composite records. |
| Authorization | **No change.** The default policy allows any authenticated caller to write, as for addresses. |

## RPCs

Added to `civil.public.parcels.v1.ParcelsService`:

```proto
rpc CreateParcel(CreateParcelRequest) returns (CreateParcelResponse) {}
rpc CorrectParcel(CorrectParcelRequest) returns (CorrectParcelResponse) {}
rpc ChangeParcel(ChangeParcelRequest) returns (ChangeParcelResponse) {}
rpc RetireParcel(RetireParcelRequest) returns (RetireParcelResponse) {}
rpc VoidParcel(VoidParcelRequest) returns (VoidParcelResponse) {}
rpc MoveParcelBoundary(MoveParcelBoundaryRequest) returns (MoveParcelBoundaryResponse) {}
rpc RemoveParcelBoundary(RemoveParcelBoundaryRequest) returns (RemoveParcelBoundaryResponse) {}

rpc CorrectParcelGeometry(CorrectParcelGeometryRequest) returns (CorrectParcelGeometryResponse) {}
rpc ChangeParcelGeometry(ChangeParcelGeometryRequest) returns (ChangeParcelGeometryResponse) {}
rpc MoveParcelGeometryBoundary(MoveParcelGeometryBoundaryRequest) returns (MoveParcelGeometryBoundaryResponse) {}
rpc RemoveParcelGeometryBoundary(RemoveParcelGeometryBoundaryRequest) returns (RemoveParcelGeometryBoundaryResponse) {}

rpc GetParcelGeometriesByParcelId(GetParcelGeometriesByParcelIdRequest) returns (GetParcelGeometriesByParcelIdResponse) {}
```

Removed: `UpdateParcel`, `UpdateParcelRequest`, `UpdateParcelResponse`.

There's no `CreateParcelGeometry`, `RetireParcelGeometry` or
`VoidParcelGeometry`. A parcel created without geometry gets its first shape
from `ChangeParcelGeometry`, which reopens the geometry timeline as
`ChangeAddress` reopens an address. A shape ends when the parcel retires, or
when `MoveParcelGeometryBoundary` moves its end.

### Messages

```proto
// The writable attributes of a parcel.
message ParcelFields {
  optional string address_id = 1;      // UUID; required on create
  optional string land_use_id = 2;     // UUID; required on create
  optional double land_area_sq_ft = 3; // computed from geometry when unset (see Land area)
  optional double frontage_ft = 4;
  optional double depth_ft = 5;
  optional string properties = 6;      // a JSON object
}

// The writable geometry of a parcel.
message ParcelGeometryFields {
  // GeoJSON Polygon or MultiPolygon in EPSG:4326. Can't be cleared.
  optional string web_geometry = 1;
  // WKT Polygon or MultiPolygon in local_srid. Set and cleared with local_srid.
  optional string legal_geometry = 2;
  optional int32 local_srid = 3;
}

message CreateParcelRequest {
  ParcelFields fields = 1;
  google.protobuf.Timestamp effective_from = 2;  // required
  optional string legacy_id = 3;
  optional ParcelGeometryFields geometry = 4;    // no geometry row when unset
}

message CorrectParcelRequest {
  string parcel_id = 1;
  ParcelFields fields = 2;
  google.protobuf.FieldMask update_mask = 3;     // required, non-empty
  optional google.protobuf.Timestamp legal_as_of = 4; // defaults to now
  optional string etag = 5;                      // parcel_attributes
}

message ChangeParcelRequest {
  string parcel_id = 1;
  ParcelFields fields = 2;
  google.protobuf.FieldMask update_mask = 3;     // required, non-empty
  google.protobuf.Timestamp effective_from = 4;  // required
  optional string etag = 5;                      // parcel_attributes
}

message RetireParcelRequest {
  string parcel_id = 1;
  google.protobuf.Timestamp effective_to = 2;    // required
  optional string etag = 3;                      // parcel_attributes
}

message VoidParcelRequest {
  string parcel_id = 1;
  optional string etag = 2;                      // parcel_attributes
}

message MoveParcelBoundaryRequest {
  string parcel_id = 1;
  google.protobuf.Timestamp boundary = 2;        // required
  google.protobuf.Timestamp move_to = 3;         // required
  optional string etag = 4;                      // parcel_attributes
}

message RemoveParcelBoundaryRequest {
  string parcel_id = 1;
  google.protobuf.Timestamp boundary = 2;        // required
  Keep keep = 3;
  optional string etag = 4;                      // parcel_attributes
}

// CorrectParcelGeometryRequest, ChangeParcelGeometryRequest,
// MoveParcelGeometryBoundaryRequest and RemoveParcelGeometryBoundaryRequest
// mirror the four above, with ParcelGeometryFields in place of ParcelFields
// and a parcel_geometry etag.

// Whose values span the range when two adjacent rows merge.
enum Keep {
  KEEP_UNSPECIFIED = 0;
  KEEP_EARLIER = 1;
  KEEP_LATER = 2;
}

// One geometry row of a parcel.
message ParcelGeometry {
  string parcel_id = 1;
  int64 feature_id = 2;
  string web_geometry = 3;             // GeoJSON MultiPolygon, EPSG:4326
  optional string legal_geometry = 4;  // WKT
  optional int32 local_srid = 5;
  optional google.protobuf.Timestamp legal_valid_from = 6; // unset when unbounded below
  optional google.protobuf.Timestamp legal_valid_to = 7;   // unset when open
  string etag = 8;
}

message GetParcelGeometriesByParcelIdRequest {
  repeated string parcel_ids = 1;      // as GetParcelsWithImprovementSummaryByParcelId: 1 to 100 unique UUIDs
  optional google.protobuf.Timestamp legal_as_of = 2;
}

message GetParcelGeometriesByParcelIdResponse {
  // Keyed by parcel ID. A parcel with no geometry row at legal_as_of is left out.
  map<string, ParcelGeometry> geometries = 1;
}

message CreateParcelResponse  { ParcelDetails parcel = 1; optional ParcelGeometry geometry = 2; }
message CorrectParcelResponse { ParcelDetails parcel = 1; }   // the corrected row
message ChangeParcelResponse  { ParcelDetails parcel = 1; }   // the new row from T
message RetireParcelResponse  { ParcelDetails parcel = 1; }   // the row that now ends at T
message VoidParcelResponse {}
message MoveParcelBoundaryResponse   { repeated ParcelDetails parcels = 1; } // ordered by legal_valid_from
message RemoveParcelBoundaryResponse { ParcelDetails parcel = 1; }

message CorrectParcelGeometryResponse  { ParcelGeometry geometry = 1; }
message ChangeParcelGeometryResponse   { ParcelGeometry geometry = 1; }
message MoveParcelGeometryBoundaryResponse   { repeated ParcelGeometry geometries = 1; }
message RemoveParcelGeometryBoundaryResponse { ParcelGeometry geometry = 1; }
```

Read-side additions to `ParcelDetails`, all additive:

- `etag = 17`, the etag of the attribute row read, of kind
  `parcel_attributes`.
- `optional legal_valid_from = 18` and `optional legal_valid_to = 19`, that
  row's bounds.

A write's `ParcelDetails` is read at a time inside the written row: its
`legal_valid_from`, or for a row unbounded below, the request's legal time.
Owner, zoning and the other joined values are as of that time. The
valuation values and `neighborhood_id` are unset, because a write names no
valuation or neighborhood definition. A shared `internal/parcelrow` package
builds it for both the reader and the writer, as `internal/addressrow`
does for addresses.

### Validation

protovalidate: UUIDs on every ID; legal times bounded as in the reads;
`land_area_sq_ft`, `frontage_ft` and `depth_ft` finite and `>= 0`;
`properties` at most 5,120 bytes, as on `ParcelDetails`; `web_geometry` and
`legal_geometry` at most 1 MiB each; `local_srid > 0`.

In the writer:

- `properties` must parse as a JSON object, and fit the database's
  5,000-byte check after conversion to `jsonb`. Otherwise `InvalidArgument`.
- `web_geometry` must parse as GeoJSON (`ST_GeomFromGeoJSON`) to a non-empty
  `Polygon` or `MultiPolygon` with every coordinate inside WGS 84 bounds, and
  be valid (`ST_IsValid`). A `Polygon` is stored as a one-part
  `MultiPolygon`. Otherwise `InvalidArgument`, with `ST_IsValidReason` in
  the message.
- `legal_geometry` must parse as WKT in `local_srid` with the same rules,
  and `local_srid` must exist in `spatial_ref_sys`. The two are set
  together or unset together, and a mask names both or neither. Otherwise
  `InvalidArgument`.
- A mask that names `web_geometry` without a value is `InvalidArgument`:
  `geom_web` can't be null.

## Parcel rules

### Attribute writes

`CorrectParcel`, `ChangeParcel`, `MoveParcelBoundary` and
`RemoveParcelBoundary` work on the attribute timeline exactly as their
address counterparts do on `address_attributes`, with these differences:

- **A reopening `ChangeParcel`** (T in a gap, after retirement or before the
  first row) must name `address_id` and `land_use_id` in its mask, because
  no row is copied and both are `NOT NULL`. Otherwise `InvalidArgument`.
- **A boundary move that shortens the parcel's life**, or a `RetireParcel`,
  cascades to child rows ([Cascade](#cascade)) instead of being rejected for
  them. Moves that lengthen it, and every `RemoveParcelBoundary`, never
  shorten it.
- **The reference check** ([References](#references)) runs where a write
  could break it (owner, 2026-12-07; plan finding 9): on a row whose
  `address_id` the write sets, over the row's whole range, and on a row
  that gains legal time, over the time it gains. A row loaded before this
  spec whose address ended early can still have its other fields corrected.

### Geometry writes

`CorrectParcelGeometry`, `ChangeParcelGeometry`,
`MoveParcelGeometryBoundary` and `RemoveParcelGeometryBoundary` work on the
geometry timeline as the address RPCs do on theirs, with these differences:

- **A reopening `ChangeParcelGeometry` must name `web_geometry`.** Like
  `ChangeAddress`, a change copies unmasked fields from the row it splits,
  and a reopening change copies nothing. Unmasked fields of an address are
  then null, but `geom_web` can't be, so the mask must name `web_geometry`,
  or it's `InvalidArgument`.
- **A reopening change keeps the parcel's `feature_id`.** It takes the
  `feature_id` of the parcel's latest geometry row before T, or of its
  earliest after T if there is none before, or a new one if the parcel has
  never had geometry.
- **There is no geometry first start to protect.** Removing the boundary at
  the geometry's first start is `FailedPrecondition`, as for an address. A
  parcel loses its shape only by retiring.
- **No cascade.** Nothing hangs off a geometry row.
- **Geometry writes never touch attributes.** In particular they don't
  recompute land area ([Land area](#land-area)).

### Geometry inside the parcel's life

Every geometry row must lie inside the union of the parcel's attribute
rows. A geometry write that would leave part of a geometry row outside it
is `FailedPrecondition`, naming the uncovered interval. That applies to a
reopening `ChangeParcelGeometry`, a `MoveParcelGeometryBoundary` that
extends a row, and a `RemoveParcelGeometryBoundary` that extends one to
the next row or to open. Attribute writes keep the rule by trimming geometry
as a child ([Cascade](#cascade)). Rows stored before this spec aren't
checked until a write touches them.

### References

An attribute row's `address_id` and `land_use_id` are sent as `public_id`s.

- A land use that doesn't exist is `InvalidArgument`. Land uses have no
  legal time or voiding.
- An address that doesn't exist or is voided is `InvalidArgument`.
- The address's attribute rows must cover the attribute row's whole legal
  range with no gap, checked as [Attribute writes](#attribute-writes) says. Otherwise `FailedPrecondition`, naming the first
  uncovered interval. This is the address writes' retire check seen from
  the parcel's side: a parcel may never point at an address that doesn't
  exist at that time.

### Cascade

When an attribute write shortens the parcel's life, the legal time it
uncovers is U. This happens with `RetireParcel` at T (U is `[T, ∞)`), and
with a `MoveParcelBoundary` that moves the first start later, an end
earlier, or widens a gap. In the same transaction, for each **child row**
(geometry, `parcel_parties`, `parcel_affordances`,
`parcel_neighborhood_definitions` with `is_legal`, `parcel_improvements`
and `parcel_valuations`) whose range overlaps U:

- A row with legal time on one side of U only is trimmed to end where U
  starts, or to start where U ends. The history trigger keeps the old
  version.
- A row wholly inside U would be emptied: `FailedPrecondition`, naming up
  to 10 across all child tables, and nothing changes. Retiring and
  boundary corrections never delete recorded facts. The caller deals with
  those rows first, by SQL until those tables have writes of their own.
- A row with legal time on both sides of U would have to be split:
  `FailedPrecondition`, as above.
- A transfer that names the parcel with a `transfer_timestamp` in U is
  `FailedPrecondition`, naming up to 10. A parcel can't be sold while it
  doesn't exist.

Non-legal neighborhood definitions have no range and aren't touched.
Improvements themselves aren't changed; only their link to this parcel
ends. The response lists only the attribute rows. A caller that wants the
children's new bounds reads them.

### Land area

When an attribute write leaves `land_area_sq_ft` unset, the writer computes
it from the parcel's geometry:

- **On create**, whenever it isn't supplied and `geometry` is.
- **On correct and change**, when the mask names `land_area_sq_ft` without a
  value.
- *Proposed:* **the shape used** is the geometry row containing the
  attribute row's `legal_valid_from` (for a correction, `legal_as_of`). The
  area is `ST_Area(geom_web::geography)`, in square metres on the spheroid,
  stored as `land_area_sq_m`. `geom_legal` isn't used, because the units of
  a local SRID vary (US survey feet in most state plane zones).
- **No geometry at that time** leaves the area null.
- A supplied value is stored as sent. The writer can't tell a computed area
  from a supplied one once it is stored.
- *Proposed:* **geometry writes don't recompute it.** After redrawing a
  parcel, a client that wants the area to follow sends a `ChangeParcel` or
  `CorrectParcel` naming `land_area_sq_ft` with no value. Recomputing
  automatically would overwrite surveyed areas whenever a shape is
  touched, and the attribute and geometry rows don't share boundaries.

### Retire and void

**`RetireParcel`** follows `RetireAddress`'s steps 1 to 3 and 5 on the
attribute timeline, replacing step 4 (referrers) with the
[Cascade](#cascade) over `[T, ∞)`. Reads at or after T leave the parcel out.
A later `ChangeParcel` reopens it, but cascaded child rows stay ended.

**`VoidParcel`** sets `is_voided` and `voided_at`, and touches no other row.

- An unknown or already voided parcel: `NotFound`.
- Any transfer that names the parcel: `FailedPrecondition`, naming up to 10.
  A voided parcel never existed, so it can't have been sold. Transfers have
  no voiding of their own today.

### Etags

The template's rules apply on each timeline, with two new kinds in
`internal/etag`: `KindParcelAttributes` and `KindParcelGeometry`. An
attribute RPC sent a geometry etag, or the other way round, is
`InvalidArgument`. `RetireParcel` and `MoveParcelBoundary` check only the
attribute row they act on, not the child rows they trim. `VoidParcel` takes
an attribute etag and ignores its row, as `VoidAddress` does.

### Retries

As in the template. `CreateParcel` isn't safe to retry, and `legacy_id`
(unique, voided or not) guards imports with `AlreadyExists`.

## Reads

- **`ParcelDetails`** gains `etag`, `legal_valid_from` and
  `legal_valid_to` from the attribute row read.
- **Parcels without geometry become readable.** Each parcel read that
  joins `geo.parcel_geometry` only to return `feature_id` switches to a
  `LEFT JOIN`, and returns no `feature_id` when there is no row. That
  covers `GetParcelsWithImprovementSummaryByParcelId`,
  `GetParcelsByAddressId`, `GetParcelsByPartyId` and
  `SearchParcelsAddresses`. The plan lists every query and decides each one.
  Reads by feature ID, extents, stats and tiles need a shape and keep the
  inner join.
- **Fixtures:** parcel 21 is now returned by those reads, with no
  `feature_id`. The fixture header, `testutil.NoGeometryParcel` and the
  tests that assert it is hidden change with it.
- **`GetParcelGeometriesByParcelId`** returns the geometry row at
  `legal_as_of` (default now) for each non-voided parcel, with
  `ST_AsGeoJSON` and `ST_AsText`.

## Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; a bad mask; an etag of the wrong kind; an unknown land use, or an unknown or voided address; `properties` isn't a JSON object or is too large; invalid geometry; `legal_geometry` and `local_srid` not set together; `web_geometry` masked without a value; a reopening change missing its required fields; `move_to` equals `boundary`; `keep` missing where required or given where not allowed. |
| `NotFound` | The parcel is unknown or voided (every RPC but `Create`). |
| `AlreadyExists` | `Create` with a `legacy_id` in use. |
| `Aborted` | The row the `etag` names is gone or has changed. |
| `FailedPrecondition` | As for addresses, plus: the address doesn't cover the row's legal range; a child row would be emptied or split by a cascade; a transfer falls in uncovered time; voiding a parcel a transfer names; a geometry row outside the parcel's life. The message says which. |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else, logged and not returned. |

## Mesh, writer and gateway

- **Mesh:** `ParcelsWriteService` loses `UpdateParcel` and gains the eleven
  write RPCs. `ParcelsReadService` gains `GetParcelGeometriesByParcelId`.
- **Writer:** `parcels.go` is rewritten. The plan decides whether the
  timeline logic in `addresses.go` (finding the row at T, classifying a
  boundary, setting ranges, checking etags) moves to a shared package that
  both use, since parcels need it twice. The cascade and the land area
  computation get unit tests of their own where they're pure.
- **Gateway:** the twelve handlers. The `DBWriterHost` comments that name
  `UpdateParcel` are updated.
- **Schema:** no change. Every check uses existing columns and indexes. The
  plan confirms the cascade's lookups by `parcel_id` are indexed on every
  child table (they are today).

## Documentation

- `api/proto/public/README.md`: the new RPCs in the services table, and a
  note in the "Writes" section on parcels' two timelines and the cascade.
- `docs/architecture.md`: the writer's parcel writes.
- `CLAUDE.md`: a known mistake: "Assuming a parcel has geometry. It may
  not, and reads return it with no `feature_id`."

## Release

`feat!: add parcel write APIs`. Removing `UpdateParcel` breaks `buf
breaking`, so the public API's release is breaking. Clients that call
`UpdateParcel` move to `CorrectParcel`. Returning parcels without geometry
is a behaviour change for clients that assumed every parcel has a
`feature_id`; the field is already `optional`.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), each checking the
history rows written:

1. `CreateParcel` with geometry writes an identity row, one open attribute
   row and one open geometry row with a new `feature_id`, and returns both
   with bounds and etags. Without `land_area_sq_ft`, the area is the
   geometry's spheroidal area. Without geometry there's no geometry row and
   the area is null. A repeated `legacy_id` is `AlreadyExists`. An address
   created after `effective_from`, or retired before now, is
   `FailedPrecondition`.
2. `CorrectParcel` on fixture parcel 1 at 2021 rewrites only the masked
   fields of `[2020, 2024)`. Sending `land_area_sq_ft` converts square feet
   to square metres. Masking it with no value recomputes it from the
   geometry at 2020.
3. `ChangeParcel` on parcel 1 at 2022 gives `[2020, 2022)`, `[2022, 2024)`
   and `[2024, ∞)`, copying unmasked fields. After a retire, a reopening
   change without `address_id` and `land_use_id` in the mask is
   `InvalidArgument`.
4. `RetireParcel` on parcel 2 at 2026 ends its attribute, geometry, both
   ownership, affordance, legal neighborhood, improvement and valuation rows
   at 2026, and leaves its non-legal neighborhood rows alone. A read at 2026
   leaves it out. Retiring parcel 5 at 2024 is `FailedPrecondition`
   (transfer 6, 2025-01-10). A child row starting after T is
   `FailedPrecondition` and nothing changes.
5. `MoveParcelBoundary` moving a test parcel's first start later trims the
   start of its child rows. A move that would empty a child row is
   `FailedPrecondition`.
6. `VoidParcel` on parcel 21 hides it. Voiding parcel 5 (transfers 1 and 6)
   is `FailedPrecondition`. Voiding twice is `NotFound`.
7. Geometry on parcel 9 (`[2020, 2024)` feature 1109, `[2024, ∞)` feature
   1009): `ChangeParcelGeometry` at 2025 gives `[2024, 2025)` and
   `[2025, ∞)`, both feature 1009. `CorrectParcelGeometry` at 2021 changes
   only the earlier shape. Moving 2024 to 2023 moves both rows.
   `ChangeParcelGeometry` on parcel 21 at 2021 reopens its geometry with a
   new `feature_id`. Without `web_geometry` in the mask it's `InvalidArgument`.
   A geometry row reaching outside the attribute timeline is
   `FailedPrecondition`.
8. Invalid input is `InvalidArgument`: a self-intersecting polygon, a
   `LineString`, `legal_geometry` without `local_srid`, an unknown SRID,
   `properties` that is a JSON array.
9. Etags: an attribute etag sent to a geometry RPC is `InvalidArgument`. An
   edit to parcel 9's geometry doesn't make an attribute etag stale. The
   template's stale-token and wrong-row cases hold on each timeline.
10. Reader integration tests: `ParcelDetails` for parcel 1 now has
    `legal_valid_from` 2024 and the row's etag, and `[2020, 2024)` at 2021.
    Parcel 21 is returned with no `feature_id`. `GetParcelGeometriesByParcelId`
    returns parcel 9's two shapes at 2021 and now, each with its etag, and
    leaves out parcel 21.
11. Unit tests: land area computation inputs, cascade classification
    (trim start, trim end, empty, split), geometry validation.
12. Gateway handler tests map each RPC, return `Unavailable` without a
    writer and forward `traceparent`. `UpdateParcel` is gone.
13. e2e smoke tests create a parcel with geometry, change and correct its
    attributes and geometry, move and remove a boundary on each timeline,
    retire it and void another, reading back after each step.

## Out of scope

- Splits, combinations and parcel lineage
  ([`../parcel-lineage/intent.md`](../../parcel-lineage/intent.md)).
- Writes for child rows: ownership (through transfers), zoning affordances,
  neighborhood assignments, improvement links and valuations.
- Topology checks: overlaps or gaps between parcels.
- Recomputing land area on geometry writes.
- `UnvoidParcel`.
- Reading every legal version of a parcel or its geometry.
- Batch writes and bulk imports, which stay in SQL.
- Request IDs ([`../request-ids/intent.md`](../../request-ids/intent.md)).
- Authorization policy changes.

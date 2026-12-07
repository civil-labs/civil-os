# Intent: typed comparables with field-mask partial responses

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-07 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

`ParcelsService.GetEquityComparables` and `GetSalesComparables` return each
comparable parcel's attributes as `repeated ComparableAttribute`: a
`ParcelAttribute` enum value with either a `numerical_value` or a
`categorical_value`. That shape has several problems:

- **Clients decode by hand.** To read a parcel's bedrooms, a client scans
  the list for `PARCEL_ATTRIBUTE_BEDROOMS` and knows to look in
  `numerical_value`. The schema doesn't say which slot an attribute uses or
  what its type is: counts and years come back as `double`, and IDs as
  strings in a field shared with every other categorical value.
- **Lists are flattened into strings.** A parcel with several zoning
  designations, conditions or improvement types gets one
  `categorical_value` joined with commas, which the client has to split.
- **What's returned is tied to what's filtered.** An attribute comes back
  only when it's in `criteria`, and a criterion excludes every parcel whose
  value is null, even without a tolerance. A client that wants to show
  year built next to each comparable can't do it without dropping the
  parcels whose year built is unknown.
- **It follows no AIP.** The write APIs follow AIP-134, AIP-154 and
  AIP-155. The comparables have their own selection mechanism that no
  other read shares.

[AIP-157](https://google.aip.dev/157) defines partial responses. Its
[field masks parameter](https://google.aip.dev/157#field-masks-parameter)
lets a client choose the fields it wants with a `google.protobuf.FieldMask`.
The mask is sent outside the request message, as an HTTP query parameter,
an HTTP header or a gRPC metadata entry. It is optional, and when it's
omitted the method returns all fields, or its documented default view.

## Proposed outcome

1. **Comparable parcels have typed fields.** `EquityComparableParcel` and
   `SaleComparableParcel` gain one field per attribute, named and typed as
   the rest of `ParcelsService` names them: `land_area_sq_ft`,
   `frontage_ft`, `depth_ft`, `land_use_id`, a repeated `zoning_ids`,
   `improvement_area_sq_ft`, `bedrooms`, `bathrooms`, `units`, and the
   primary improvement's year built, effective year built, condition and
   type. Unknown values are unset (`optional`), not zero.
   `ComparableAttribute` and the `attributes` fields are removed.
2. **Clients choose fields with an AIP-157 field mask parameter.** The mask
   is a `google.protobuf.FieldMask` sent beside the request, not in it, as
   the AIP's field-mask section describes. It's optional. Without one, or
   with an empty one, all fields are returned (or a default the spec
   defines and documents). A path the response doesn't have is
   `INVALID_ARGUMENT`.
3. **`criteria` only filters.** A criterion decides which parcels match.
   It no longer decides which fields come back, and selecting a field no
   longer excludes parcels whose value for it is null.
4. **The reader still joins only what it needs.** As now, it builds its
   query from what the request asks for: the union of the masked fields
   and the criteria's attributes. A request for only a parcel's address
   doesn't join improvements.
5. **A breaking public API release.** The change ships as `feat!:` with a
   `BREAKING CHANGE:` footer in a `BEGIN_COMMIT_OVERRIDE` block, and the
   public README documents the new fields and the mask.

## Constraints

- **The public API is versioned.** Removing `ComparableAttribute` and the
  `attributes` fields fails `buf breaking`, so the PR title needs `!`.
  Nothing outside the two comparables RPCs and their messages changes.
- **Every protocol the gateway serves needs a way to send the mask.**
  Connect over HTTP, gRPC and gRPC-Web each carry it differently (header,
  query parameter or metadata), and browsers need it on the gateway's CORS
  allow list, as `traceparent` did
  ([`../browser-trace-propagation/intent.md`](../browser-trace-propagation/intent.md)).
- **The mesh has no compatibility promise.** The gateway can pass the mask
  to the reader however suits it, including as a mesh request field.
- **Standard protobuf libraries limit paths.** They don't accept `*`, and
  they don't traverse repeated or map fields. Both responses are maps keyed
  by parcel ID, so paths can't simply be rooted at the response message.
- **Every commit builds.** The proto change, the reader and gateway
  handlers, and their tests land in one commit.
- **Synthetic data only**, in tests, fixtures and examples.

## Success criteria

- Both RPCs return typed fields. `ComparableAttribute` is gone, and
  `buf breaking` reports only the comparables changes.
- Without a mask, every field is returned (or the documented default).
  With one, only the named fields are set. An unknown path is
  `INVALID_ARGUMENT`.
- A parcel whose value is null for a selected field that isn't a criterion
  is still returned, with the field unset.
- Multi-valued attributes come back as repeated fields, not joined strings.
- Reader tests show that a mask naming only address fields doesn't join
  improvements, zoning or land use.
- Gateway tests send the mask on each protocol the gateway supports, check
  that it reaches the reader, and pass a CORS preflight that asks for it.
- e2e smoke tests cover both RPCs with and without a mask. Today neither
  RPC has e2e coverage.
- `api/proto/public/README.md` documents the fields, the mask and its
  default.

## Open questions (carry into spec)

- **View enum or field mask.** AIP-157 was revised on 2026-10-08 to make a
  view enum (`BASIC`, `FULL`) its primary pattern, with field masks as an
  alternative. This intent asks for a field mask. The spec should record why
  a mask fits comparables better (many independent, costly attributes), or
  whether to offer a view as well.
- **How the mask is sent.** The AIP's field-mask section allows a header, a
  query parameter or gRPC metadata, and Google APIs use their own system
  parameter names. Which name and forms does civil-os use, and which take
  precedence if a request sends more than one? Comparables are `POST`
  requests today, so a query parameter would mean a `POST` with a query
  string.
- **What the paths are relative to.** The comparable parcel message, which
  standard libraries handle, or the response message, which needs map
  traversal the AIP doesn't define?
- **Identity fields.** Are `parcel_id`, `feature_id`, `address_id`,
  `formatted_address`, and for sales `sale_time` and `sale_price`, always
  returned, or masked like the rest?
- **The default.** All fields, which can be the most expensive query, or a
  documented default set? The AIP notes that changing the default later is
  itself a breaking change.
- **Criteria.** `ComparableCriteria` still names attributes with the
  `ParcelAttribute` enum. Keep it, or name criteria by the same field paths
  the mask uses? The tolerance fields could be typed too.
- **Scope.** Only the comparables, or a gateway-wide mechanism that other
  reads adopt later? The spec should at least not rule the second out.
- **While breaking anyway.** Should the response become a list ordered by
  similarity instead of a map, or should the request gain `legal_as_of`
  (today every row is resolved at now)? Either could ride the same
  breaking release, or wait for one of its own.
- **Things the AIP doesn't settle.** It doesn't define map paths, invalid
  paths, or how a mask interacts with a view. The spec decides each one.

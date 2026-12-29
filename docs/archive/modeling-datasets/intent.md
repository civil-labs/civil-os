# Intent: modeling datasets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-16 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../../assessment-workflow/intent.md`](../../assessment-workflow/intent.md) |
| **Depends on** | [`../object-storage/spec.md`](../object-storage/spec.md), [`../batch-jobs/spec.md`](../batch-jobs/spec.md) |
| **Spec** | [`spec.md`](spec.md) |
| **Used by** | [`../../modeling-runs/intent.md`](../../modeling-runs/intent.md) (input sets and runs name the dataset they were built from), [`../../roll-exports/intent.md`](../../roll-exports/intent.md) |

## Problem

[Land Painter](https://github.com/JohnKossa/land_painter) and tools built on
[openavmkit](https://github.com/larsiusprime/openavmkit) start from the
jurisdiction's data, before any roll exists:

- parcels, with geometry and characteristics;
- improvements, with their attributes;
- sales, with prices, dates and codes;
- the prior roll's values.

civil-os holds all of these, but can't hand them over as a whole:

- **The API is built for records, not tables.** Reads that can return many
  results are paginated at 100 a page, and each page reads the database
  afresh. A county's parcels take thousands of requests and don't form one
  snapshot.
- **Roll exports wait for certification.**
  [`../../roll-exports/intent.md`](../../roll-exports/intent.md) exports a
  certified roll's data. Modeling happens before there is one, and leaves
  "exports of current data" as an open question.
- **Nothing records the data a result was built on.** A modeler assembles
  CSVs by hand, from SQL or another system's export. A land table set or a
  run registered in civil-os can't say which parcels, characteristics and
  sales it used.
- **Land Painter's adjustments name columns.** An adjustment is a filter on
  a characteristic, such as `view in {water, golf}` or `acreage > 5`, and it
  names the column of the file the user uploaded. Without that file, and
  with names that differ between offices, the adjustment can't be reapplied
  or explained.

## Proposed outcome

All in the real property assessment module, built in `core` first for a
demo and moved into the module later
([`../../assessment-workflow/intent.md`](../../assessment-workflow/intent.md),
outcome 1).

1. **A dataset is a snapshot, made on request.** A client asks for one, as
   of a legal date. A batch job writes it to object storage, reading one
   database snapshot, and returns an operation. Once written, a dataset
   never changes, and reads of it are file downloads: nothing is rebuilt.
2. **A catalog row per dataset**, with:
   - a public_id;
   - who requested it, and when;
   - its legal date, and the system time it was read at;
   - its schema version;
   - each file's checksum and row count.
3. **The files**, as GeoParquet with a declared CRS, keyed by civil-os
   public_ids:
   - `parcels`: characteristics, land use, neighborhoods with legal
     standing, centroid, polygon, and computed fields such as acreage;
     voided parcels left out;
   - `improvements`: attributes, type, condition and quality, and parcel;
   - `sales`: transfers in a window, with amount, date and codes, the
     parcels each covers, and each parcel's characteristics as of the sale;
   - `values`: the prior certified roll's values, when there is one;
   - `manifest`.
4. **Field names are civil-os's, documented and versioned.** An input set
   or run that filters or models on a field names it as the dataset does,
   and doesn't copy its values into itself.
   Land Painter's adjustments then mean the same thing in every office.
   Fields civil-os doesn't hold come from enrichment sets
   ([`../../enrichment-sets/intent.md`](../../enrichment-sets/intent.md)), named
   by set and field.
5. **Input sets and runs name their dataset.** Registering one checks that
   the dataset exists, and that its keys are in it.
6. **One exporter.** A certified roll's export
   ([`../../roll-exports/intent.md`](../../roll-exports/intent.md)) is a dataset
   at the certification time, plus the roll's values. The two share the
   code and, where they overlap, the file schema.
7. **Listed and downloaded like other objects.** Any caller the policy
   allows can list datasets and get short-lived signed URLs for their
   files.
8. **Kept for audit.** A dataset that a certified roll's evidence names
   is kept permanently. Others are kept until a retention rule removes
   them.

## Constraints

- **No repeated data**
  ([`../../assessment-workflow/intent.md`](../../assessment-workflow/intent.md),
  Constraints). A dataset is the one place its fields are stored: the
  objects built from it name them.
- **The exporter streams.** It never loads a table into memory, and it
  doesn't run in the gateway.
- **Reads follow the same rules as the API**: voided parcels hidden, a
  parcel without geometry listed with none, and `legal_as_of` meaning what
  it means elsewhere.
- **Owner names are left out**, as in roll exports.
- **The file schema is a contract.** A breaking change to a column is a
  breaking change to the public API.
- **Synthetic data only.**

## Success criteria

- A requested dataset reads back with pandas and geopandas, with the row
  counts and checksums its manifest states.
- Correcting a parcel after the dataset is written changes none of its
  files.
- Registering an input set or run that names an unknown dataset, or a
  parcel not in it, fails with the reason.
- A dataset a certified roll cites can't be deleted, by retention or by
  hand.
- The exporter's memory stays flat on a generated county much larger than
  the fixtures.

## Open questions (answered in [`spec.md`](spec.md))

- **Time adjustment.** Land Painter assumes sale prices are already time
  adjusted; openavmkit adjusts them itself. A dataset carries raw prices.
  A time-adjusted price is made by a tool, and belongs to the input set or
  run that made it.
  **Answer:** raw prices only. Out of scope.
- **Which sales.** How long a window, and does the dataset filter on
  transfer codes for valid sales, or flag them and leave the filter to the
  tools? Land Painter lets a user flag sales: the flags belong to the
  input set that used them.
  **Answer:** the request gives the window, and may filter on codes.
  `sale_codes` has every sale's codes, so tools can filter too.
- **Cost values.** Land Painter can use cost-approach values. They come
  from cost estimate sets
  ([`../../cost-estimates/intent.md`](../../cost-estimates/intent.md)), which
  are built from a dataset. Does a dataset request take a cost estimate
  set to join in, or do tools join the two?
  **Answer:** tools join them. Cost values are out of scope.
- **Reuse.** Should a request for the same legal date and filters as an
  existing dataset return that dataset rather than write another? Can one
  be requested for part of the jurisdiction?
  **Answer:** no to both. Every request makes a dataset of the whole
  jurisdiction.
- **Derived fields.** Which computed fields (acreage, front feet, age,
  distances) does the exporter write, and which do the tools compute?
  **Answer:** the exporter writes only what needs the database's geometry:
  each parcel's centroid and geodesic area. Tools compute the rest.
- **Retention** for datasets nothing cites.
  **Answer:** none yet. It comes with the first feature that cites one.

## Out of scope

- Converting a dataset into a tool's own input layout.
- Characteristics civil-os doesn't hold yet.
- Personal property.

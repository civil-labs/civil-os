# Intent: modeling datasets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-16 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Used by** | [`../modeling-runs/intent.md`](../modeling-runs/intent.md) (input sets and runs name the dataset they were built from), [`../roll-exports/intent.md`](../roll-exports/intent.md) |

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
  [`../roll-exports/intent.md`](../roll-exports/intent.md) exports a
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

All in the real property assessment module
([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md)).

1. **A dataset is a point in time, not a copy.** civil-os's tables are
   bitemporal, and their history keeps every row as it was. A dataset is
   a catalog row naming a legal date and a system time, and its files can
   be rebuilt from history at any time, identically. civil-os never stores
   them: the data is already in the database.
2. **A catalog row per dataset**, with:
   - a public_id;
   - who requested it, and when;
   - its legal date, and the system time it reads at;
   - its schema version;
   - each file's checksum and row count, recorded the first time its
     files are built, so a rebuild can be checked against them.
3. **Files are built on request, and expire.** A download starts a batch
   job that builds the files from history, as GeoParquet with a declared
   CRS, keyed by civil-os public_ids, and returns short-lived signed URLs.
   The built files are a cache: they are deleted after a short time, and
   built again on the next request. The files are:
   - `parcels`: characteristics, land use, neighborhoods with legal
     standing, centroid, polygon; voided parcels left out;
   - `improvements`: attributes, type, condition and quality, and parcel;
   - `sales`: transfers in a window, with amount, date and codes, and the
     parcels each covers. A sale's parcel characteristics are read as of
     the sale from the same history, not copied into the file twice;
   - `values`: the prior certified roll's values, when there is one;
   - `manifest`.
4. **Field names are civil-os's, documented and versioned.** An input set
   or run that filters or models on a field names it as the dataset does,
   and never copies its values.
   Land Painter's adjustments then mean the same thing in every office.
   Fields civil-os doesn't hold come from enrichment sets
   ([`../enrichment-sets/intent.md`](../enrichment-sets/intent.md)), named
   by set and field.
5. **Input sets and runs name their dataset.** Registering one checks that
   the dataset exists, and that its keys are in it.
6. **One exporter.** A certified roll's export
   ([`../roll-exports/intent.md`](../roll-exports/intent.md)) is a dataset
   at the certification time, plus the roll's values: it is built on
   request in the same way, and never stored.
7. **Listed like other objects.** Any caller the policy allows can list
   datasets and ask for their files.

## Constraints

- **Nothing in a dataset is stored twice.** The rule for the whole module
  ([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
  Constraints) starts here: what civil-os can rebuild from its own history
  is never kept as a file.
- **Every table a dataset reads keeps its history.** Lookup tables
  (land uses and their types, improvement types, affordance types,
  countries and their names, administrative areas) have no history twin
  today, so a correction to one would change a rebuilt dataset. Before
  datasets ship, they gain history, or the module freezes the few lookup
  rows a dataset reads (see the open questions).
- **History is never purged** while a dataset is cited. If retention ever
  prunes history, the datasets that need it must be found first.
- **The exporter is versioned.** A dataset records its schema version, and
  the exporter can still build every version a cited dataset uses, so a
  rebuild matches the recorded checksums.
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

- A requested dataset's files read back with pandas and geopandas, with
  the row counts and checksums its catalog row states.
- Correcting a parcel after the dataset is recorded doesn't change it:
  files built again after their cache expires match the first checksums.
- No dataset file is left in object storage once its cache time has
  passed.
- Registering an input set or run that names an unknown dataset, or a
  parcel not in it, fails with the reason.
- The exporter's memory stays flat on a generated county much larger than
  the fixtures.

## Open questions (carry into spec)

- **Freezing lookup tables.** Give every lookup table a history twin, or
  have a dataset record the few lookup rows it reads? History is the
  general fix. A frozen copy is smaller but is data stored twice.
- **Build cost.** Building a county from history can take minutes. How
  long is a built file cached, and is a dataset cited by a certified roll
  cached longer?
- **Checksums across versions.** Parquet writers can change byte layout
  between library versions. Are checksums over the file, or over its rows
  in a defined order, so a rebuild with a newer library still matches?
- **Time adjustment.** Land Painter assumes sale prices are already time
  adjusted; openavmkit adjusts them itself. A dataset carries raw prices.
  A time-adjusted price is new data, made by a tool, and belongs to the
  input set or run that made it.
- **Which sales.** How long a window, and does the dataset filter on
  transfer codes for valid sales, or flag them and leave the filter to the
  tools? Land Painter lets a user flag sales: the flags are new data, kept
  with the input set that used them.
- **Cost values.** Land Painter can use cost-approach values. They come
  from cost estimate sets
  ([`../cost-estimates/intent.md`](../cost-estimates/intent.md)), which
  are built from a dataset. Does a dataset request take a cost estimate
  set to join in at build time, or do tools join the two?
- **Reuse.** Should a request for a legal date and system time that an
  existing dataset already names return that dataset? Can one be
  requested for part of the jurisdiction?
- **Derived fields.** Which computed fields (acreage, front feet, age,
  distances) does the exporter compute when it builds the files, and
  which do the tools compute? Either way, they are computed, not stored.

## Out of scope

- Converting a dataset into a tool's own input layout.
- Characteristics civil-os doesn't hold yet.
- Personal property.

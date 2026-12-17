# Spec: modeling datasets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-17 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md), part of [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Used by** | The input sets and runs specs ([`../modeling-runs/intent.md`](../modeling-runs/intent.md)), cost estimate sets ([`../cost-estimates/intent.md`](../cost-estimates/intent.md)), enrichment sets ([`../enrichment-sets/intent.md`](../enrichment-sets/intent.md)), and roll exports ([`../roll-exports/intent.md`](../roll-exports/intent.md)) |

This spec adds modeling datasets: a snapshot of the jurisdiction's
parcels, improvements, sales and prior values, written as files by a batch
job and kept. It is the first feature to store files and the first job
kind outside `core`. The order of the work goes in `plan.md`, written after
this spec is accepted.

## Problem

See the intent. In short: Land Painter and openavmkit tools need the whole
jurisdiction's data at once, as one consistent snapshot, and every object
built from it needs to name what it was built on. The API pages records 100
at a time, each page reading the database afresh, and nothing records what
data a result came from.

## Decisions

| Question | Decision |
|---|---|
| Where it lives | **`core` for now, keyed as the `assessment` module** ([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md), outcome 1). The tables are in `core`; the object storage purpose and the job kind use the `assessment` module ID. Moving the tables, RPCs and policy into the module is a later, breaking change. |
| Sale-time characteristics | **Versions, each stored once** (owner, 2026-12-17). Files with legal time hold one row per version: the version in effect at the dataset's legal date, plus any other version in effect at the date of a sale the dataset holds. Sales join to them by key and date. Nothing is copied onto sales ([Versions](#versions)). |
| Which sales | **Every transfer in the requested window, by default, with an optional code filter** (owner, 2026-12-17). The request names `sales_since`. It may also name transfer codes: only transfers with at least one of them are included. civil-os doesn't judge validity; tools and input sets do, and their flags belong to them. |
| Scope | **The whole jurisdiction** (owner, 2026-12-17). A request names only its legal date, sales window, code filter and, optionally, a valuation for prior values. Filters by neighborhood or land use can be added later without breaking anything. |
| Reuse | **None.** Every request writes a new dataset, even for the same arguments: its system time differs, and so may its data. |
| Deletion and retention | **None yet** (owner, 2026-12-17). There is no delete RPC and no retention job. Both come with the first feature that cites a dataset, so the rule that a cited dataset can't be deleted is built with the citations. |
| Time adjustment | **Raw prices.** A time-adjusted price is made by a tool and belongs to the input set or run that made it. |
| Cost values | **Not joined.** A cost estimate set is built from a dataset, so a dataset can't include one. Tools join the two. |
| Derived fields | **Only what needs the geometry**: centroid longitude and latitude and the geodesic area. Age needs a tool's reference date, acreage is a unit conversion, and distances come from enrichment sets. |
| Units | **civil-os's own: metres, square metres, the currency stored.** Tools convert. |
| Office-specific properties | **Flattened.** `properties` JSON on parcel and improvement attributes becomes one column per top-level key, `properties.<key>`, typed from the values in the snapshot ([Properties](#properties)). |
| Lookups | **Their own files, keyed by public_id.** A parcel row holds its land use's ID, not its code and name, so a lookup's data is stored once. |
| Owner names | **Left out**, as in roll exports. No party data is written. |
| Format | **GeoParquet 1.1** for files with geometry, **Parquet** for the rest, a **JSON manifest**, all in one object storage purpose. |
| Who may request and download | **By method in policy**: the default policy lets any authenticated caller call every RPC here, as for writes today. |
| Who requested it | **Not recorded yet.** Backends don't know the caller until [`../users/intent.md`](../users/intent.md) lands, as for operations. The column is added then. |
| Downloads | **Signed by database-reader**, which gets read-only access to the purpose's bucket ([Storage](#storage)). |
| Release | **`feat:`**: a new public package, two new tables and a new file format. |

## Design

### What a dataset holds

A dataset is defined by its request:

- `legal_as_of`: the legal date. Optional, defaulting to the time of the
  request, as reads do. Recorded either way.
- `sales_since`: the start of the sales window. Required, and not after
  `legal_as_of`. The window is `[sales_since, legal_as_of]`.
- `transfer_code_ids`: optional. Only transfers with at least one of these
  codes are included. Unknown IDs are `INVALID_ARGUMENT`.
- `valuation_id`: optional. When set, the dataset includes that valuation's
  values in effect at `legal_as_of`. Unknown is `NOT_FOUND`.

The job reads everything in **one `REPEATABLE READ`, read-only
transaction**, and records that transaction's start as the dataset's
`read_at` system time. A parcel corrected afterwards changes none of the
dataset's files.

**Parcels in the dataset** are those live at `legal_as_of` (not voided,
with a `parcel_attributes` row in effect then, as the parcel reads decide),
plus those a sale in the dataset covers, even if they were retired before
`legal_as_of`, so a sale of a parcel since split still has its parcel.
Voided parcels and improvements are left out everywhere, as reads do.

**Improvements in the dataset** are those linked to a dataset parcel at
`legal_as_of`, plus those a sale in the dataset covers directly or through
a parcel linked to them at the sale's date.

### Versions

Each file built from a table with legal time holds **versions**: one row
per version of a record, with `valid_from` and `valid_to` (the stored
legal range; `valid_to` null when open). A version is included if it is in
effect at `legal_as_of`, or at the `transfer_timestamp` of a sale in the
dataset that reaches the record. Each version is written once, however
many sales fall within it.

- **The universe**, for valuing, is the rows that contain `legal_as_of`.
- **A sale's characteristics** are the rows of its parcels and improvements
  that contain its `transfer_timestamp`.
- Two files can version the same record independently (a parcel's
  attributes and its geometry change at different times), so nothing is
  repeated when only one changes.

Lookups with legal time (improvement conditions, improvement qualities,
addresses) are written once each: the version in effect at `legal_as_of`,
or, for one no longer in effect then, its last version before it. They
describe what a key means, not a record's characteristics.

### Files

Every file is keyed by civil-os public_ids, as strings. Timestamps are
UTC, in microseconds. Money is `decimal(19,4)`, as stored. A column a
record doesn't have is null.

**Parcels**

| File | Rows | Columns |
|---|---|---|
| `parcels` | Versions of `parcel_attributes` | `parcel_id`, `legacy_id`, `valid_from`, `valid_to`, `land_use_id`, `address_id`, `land_area_sq_m`, `frontage_m`, `depth_m`, `properties.*` |
| `parcel_geometry` (GeoParquet) | Versions of `geo.parcel_geometry` | `parcel_id`, `valid_from`, `valid_to`, `geometry` (MultiPolygon, EPSG:4326, WKB), `centroid_longitude`, `centroid_latitude`, `geodesic_area_sq_m` |
| `parcel_neighborhoods` | Versions of `parcel_neighborhoods` | `parcel_id`, `neighborhood_id`, `valid_from`, `valid_to` |

A parcel without geometry has rows in `parcels` and none in
`parcel_geometry`, as reads list it with none.

**Improvements**

| File | Rows | Columns |
|---|---|---|
| `improvements` | Versions of `improvement_attributes` | `improvement_id`, `legacy_id`, `valid_from`, `valid_to`, `improvement_type_id`, `improvement_condition_id`, `improvement_quality_id`, `address_id`, `area_sq_m`, `full_bathrooms`, `half_bathrooms`, `bedrooms`, `year_built`, `effective_year_built`, `units`, `depreciation_modifier_override`, `quality_adjustment_modifier_override`, `properties.*` |
| `parcel_improvements` | Versions of `parcel_improvements` | `parcel_id`, `improvement_id`, `is_primary`, `valid_from`, `valid_to` |

An improvement may sit on more than one parcel, so the link is its own
file.

**Sales**

| File | Rows | Columns |
|---|---|---|
| `sales` | One per transfer in the window (and the code filter) | `sale_id`, `legacy_id`, `transfer_timestamp`, `transfer_amount`, `deed_book`, `deed_page` |
| `sale_parcels` | One per sale and parcel | `sale_id`, `parcel_id`, `transferred_share` |
| `sale_improvements` | One per sale and improvement transferred on its own | `sale_id`, `improvement_id`, `transferred_share` |
| `sale_codes` | One per sale and code | `sale_id`, `transfer_code_id` |

`transferred_share` is the sum of the grantees' shares of that parcel or
improvement. Grantors and grantees themselves are parties, and left out. A
sale whose parcels are all voided is left out.

**Prior values**, only when the request names a valuation:

| File | Rows | Columns |
|---|---|---|
| `parcel_values` | One per dataset parcel with a value in effect at `legal_as_of` | `parcel_id`, `market_value`, `assessed_value` |
| `improvement_values` | The same, per improvement | `improvement_id`, `market_value`, `assessed_value` |

**Lookups**, the rows the other files refer to:

| File | Columns |
|---|---|
| `land_uses` | `land_use_id`, `land_use_type_id`, `code`, `name` |
| `land_use_types` | `land_use_type_id`, `code`, `name` |
| `improvement_types` | `improvement_type_id`, `code`, `name` |
| `improvement_conditions` | `improvement_condition_id`, `legacy_id`, `name`, `depreciation_modifier` |
| `improvement_qualities` | `improvement_quality_id`, `legacy_id`, `name`, `quality_adjustment_modifier` |
| `neighborhoods` | `neighborhood_id`, `neighborhood_definition_id`, `legacy_id`, `name` |
| `neighborhood_definitions` | `neighborhood_definition_id`, `legacy_id`, `name` |
| `transfer_codes` | `transfer_code_id`, `transfer_code_type_id`, `legacy_id`, `name`, `description` |
| `transfer_code_types` | `transfer_code_type_id`, `legacy_id`, `name`, `description` |
| `addresses` | `address_id`, `formatted_address`, `locality`, `postal_code`, `administrative_area_code`, `country_code`, `longitude`, `latitude` |

Descriptions of land uses and improvement types are left out: they explain
a code to a person and aren't modeling data. Each lookup file holds only
the rows the dataset refers to.

**`manifest.json`**:

```json
{
  "schema_version": 1,
  "dataset_id": "…",
  "legal_as_of": "…",
  "read_at": "…",
  "sales_since": "…",
  "transfer_code_ids": [],
  "valuation": {"id": "…", "valuation_date": "…"},
  "files": [
    {"name": "parcels", "format": "parquet", "row_count": 0, "size_bytes": 0,
     "sha256": "…",
     "columns": [{"name": "parcel_id", "type": "string", "nullable": false}]}
  ]
}
```

`valuation` is null when none was named. Each file lists its columns,
`properties.*` included, so a tool can check a dataset before reading it.

### Field names

A field is named `<file>.<column>`, such as `parcels.land_area_sq_m` or
`improvements.properties.view`. Input sets, runs, cost estimate sets and
enrichment sets name the fields they use this way, with the dataset's ID,
and never copy their values.

The files and columns above are **schema version 1**, documented in the
public API README. Adding a file or column is a minor change. Removing or
renaming one, or changing its type or meaning, is a breaking change to the
public API (`!`) and a new schema version. `properties.*` columns are the
office's, so their set varies between datasets and isn't part of the
schema version.

### Properties

`parcel_attributes.properties` and `improvement_attributes.properties` are
free JSON. Within the snapshot, before writing, the job finds every
top-level key in the rows it will write and the JSON types of its values:

- all numbers: `double`;
- all booleans: `boolean`;
- all strings: `string`;
- anything else (mixed types, objects or arrays): `string`, holding the
  value's JSON text.

Nulls and missing keys are null. Each key becomes a column
`properties.<key>`. A key that would collide with another column is a
failed job (`FAILED_PRECONDITION`, naming the key), since it can't be named
without ambiguity.

### Storage

One object storage purpose:

| Module | Purpose | Max size | Content types |
|---|---|---|---|
| `assessment` | `datasets` | 5000 MiB per file | `application/vnd.apache.parquet`, `application/json` |

Files are written by the job directly, not uploaded, at
`assessment/datasets/<dataset id>/<file id>.<ext>`. The file ID is the
file's catalog row's public_id. A file over the limit fails the job
(`FAILED_PRECONDITION`, naming the file).

**Bucket settings:**

- `CIVIL_OS_JOB_RUNNER_ASSESSMENT_DATASETS_BUCKET_URL`, required: job-runner
  writes the files.
- `CIVIL_OS_DATABASE_READER_ASSESSMENT_DATASETS_BUCKET_URL`, required:
  database-reader signs downloads. It needs only `s3:GetObject` (or the
  host's equivalent) and signing rights, not the object storage spec's
  write grants.

This is the first feature to store files, so the owner's manual AWS check
([`../archive/object-storage/spec.md`](../archive/object-storage/spec.md),
acceptance criterion 9) must pass before it's released.

### Tables

Both in `core`, both immutable once written, with no history twin, as for
catalog rows.

**`core.modeling_datasets`**

| Column | Type | Notes |
|---|---|---|
| `modeling_dataset_id` | `bigint` identity | Primary key. |
| `public_id` | `uuid` | Unique, default `gen_random_uuid()`. v4: it travels in object keys ([`../uuidv7-public-ids/intent.md`](../uuidv7-public-ids/intent.md)). |
| `legal_as_of` | `timestamptz` | |
| `sales_since` | `timestamptz` | Check: `sales_since <= legal_as_of`. |
| `transfer_code_ids` | `uuid[]` | Null when no filter. The filter as requested: the codes' names are in the dataset's `transfer_codes` file. |
| `valuation_id` | `uuid` | The valuation's public_id, null when none. No foreign key: the dataset holds the values, and the valuation's later fate doesn't change them. |
| `read_at` | `timestamptz` | The snapshot's system time. |
| `schema_version` | `integer` | |
| `created_at` | `timestamptz` | Default `now()`: when the dataset was recorded. |
| `system_updated_at`, `trace_id` | | As every table. `trace_id` is the starting request's. |

**`core.modeling_dataset_files`**, the catalog, with the columns the object
storage spec requires (`status` always `recorded`, since nothing is
uploaded) and:

| Column | Type | Notes |
|---|---|---|
| `modeling_dataset_id` | `bigint` | Foreign key to `core.modeling_datasets`. |
| `name` | `text` | `parcels`, `manifest`, and so on. Unique with the dataset. |
| `row_count` | `bigint` | Null for the manifest. |

A dataset row is inserted with all its file rows in one transaction, at
the end of the job, so a dataset is either complete or absent.

### The job

Kind **`assessment.modeling_dataset`**, in a new `assessment` worker pool
(`CIVIL_OS_JOB_RUNNER_ASSESSMENT_WORKERS`, default 2):

- **Request:** the validated request, with `legal_as_of` resolved.
- **Response:** the `ModelingDataset`.
- **Max attempts:** 3. **Timeout:** 4 hours, for a large county.
- **No concurrency key.** The worker count limits load on the database.
- **Progress:** files written out of files to write.

Each attempt:

1. Opens the read-only snapshot and resolves the parcels, improvements and
   sales in the dataset into temporary tables, so every file reads the same
   sets.
2. Finds the `properties` columns.
3. Writes each file in turn, streaming: rows from a cursor into Arrow
   record batches of at most 65,536 rows, each written as a Parquet row
   group, through a SHA-256 hash and a byte count, to the object's writer.
   Nothing holds a whole table.
4. Writes the manifest.
5. In one transaction, inserts the dataset row and its file rows.

**Safe to run twice.** Every attempt writes new file IDs, so a retry never
overwrites an earlier attempt's objects. An attempt that fails before step
5 leaves objects with no catalog rows: orphans that the object storage
cleanup job removes once it exists. A retry reads a new snapshot, so its
`read_at` is its own.

**Starting it** checks the request in job-runner before queuing: the time
bounds, that each transfer code and the valuation exist, and the bucket is
configured. Its errors are `INVALID_ARGUMENT` and `NOT_FOUND`, naming the
field.

**The exporter** is a package of its own (`internal/datasetexport`), not
job code, so roll exports can reuse it for a certified roll's files
([`intent.md`](intent.md), outcome 6).

### Public API

A new `civil.public.modeling.v1` package. Input sets and runs join it
later.

```proto
service ModelingDatasetsService {
  rpc CreateModelingDataset(CreateModelingDatasetRequest) returns (CreateModelingDatasetResponse) {}
  rpc GetModelingDataset(GetModelingDatasetRequest) returns (GetModelingDatasetResponse) {}
  rpc ListModelingDatasets(ListModelingDatasetsRequest) returns (ListModelingDatasetsResponse) {}
  rpc GetModelingDatasetDownloadUrls(GetModelingDatasetDownloadUrlsRequest) returns (GetModelingDatasetDownloadUrlsResponse) {}
}

message CreateModelingDatasetRequest {
  optional google.protobuf.Timestamp legal_as_of = 1;
  google.protobuf.Timestamp sales_since = 2;
  repeated string transfer_code_ids = 3;
  optional string valuation_id = 4;
}
message CreateModelingDatasetResponse {
  civil.public.operations.v1.Operation operation = 1;  // response: ModelingDataset
}

message ModelingDataset {
  string id = 1;
  google.protobuf.Timestamp legal_as_of = 2;
  google.protobuf.Timestamp sales_since = 3;
  repeated string transfer_code_ids = 4;
  optional string valuation_id = 5;
  google.protobuf.Timestamp read_at = 6;
  int32 schema_version = 7;
  google.protobuf.Timestamp create_time = 8;
  repeated ModelingDatasetFile files = 9;
}

message ModelingDatasetFile {
  string name = 1;                          // "parcels", "manifest", …
  optional int64 row_count = 2;             // unset for the manifest
  int64 size_bytes = 3;
  civil.public.storage.v1.Checksum checksum = 4;
}

message GetModelingDatasetDownloadUrlsRequest {
  string id = 1;
  repeated string names = 2;                // empty: every file
}
message GetModelingDatasetDownloadUrlsResponse {
  map<string, civil.public.storage.v1.DownloadTarget> targets = 1;  // by file name
}
```

- **`CreateModelingDataset`** queues the job and returns its operation.
  Its response, when it succeeds, is the `ModelingDataset`.
- **`GetModelingDataset`**: by `id`. Unknown is `NOT_FOUND`. Accepts
  Connect GET.
- **`ListModelingDatasets`**: newest first (by `create_time`, then ID),
  paginated with `first` (1 to 100, default 25) and `after`, returning
  `datasets` and a `PageInfo`. Accepts Connect GET. Filters wait for a
  need.
- **`GetModelingDatasetDownloadUrls`**: 15-minute signed `GET`s, with the
  saved file name `<name>.parquet` or `manifest.json`. An unknown name is
  `INVALID_ARGUMENT`.

Field names and validation messages are settled in the plan.

### Mesh and gateway

| Public | Mesh service | Served by |
|---|---|---|
| `CreateModelingDataset` | `ModelingDatasetsJobService` | job-runner |
| `GetModelingDataset`, `ListModelingDatasets`, `GetModelingDatasetDownloadUrls` | `ModelingDatasetsReadService` | database-reader |

The gateway maps the job's mesh response into the public
`ModelingDataset` in `Operation.response`, as the batch jobs spec
describes.

### Database grants

- **job-runner:** `SELECT` on every `core` and `geo` table the exporter
  reads (listed in the plan), `INSERT` on `core.modeling_datasets` and
  `core.modeling_dataset_files`, and `USAGE` on their sequences.
- **database-reader:** `SELECT` on both new tables.

### Configuration

| Service | Variable | Required | Default |
|---|---|---|---|
| job-runner | `CIVIL_OS_JOB_RUNNER_ASSESSMENT_DATASETS_BUCKET_URL` | yes | |
| job-runner | `CIVIL_OS_JOB_RUNNER_ASSESSMENT_WORKERS` | no | `2` |
| database-reader | `CIVIL_OS_DATABASE_READER_ASSESSMENT_DATASETS_BUCKET_URL` | yes | |

Compose points both bucket settings at the `civil-os-dev` bucket.

## Testing

### Unit tests

- Request validation: `sales_since` after `legal_as_of`, malformed IDs,
  `legal_as_of` defaulting to the request time.
- Properties typing: each JSON type, mixed types, nested values, nulls, and
  a key colliding with a column.
- Manifest: columns listed with their types, `properties.*` included.

### Integration tests (testcontainers PostGIS and SeaweedFS)

On synthetic fixtures, extended where needed:

- A dataset reads back with the Go Parquet reader, with the row counts,
  sizes and checksums its catalog rows and manifest state.
- **Versions:** a parcel whose attributes changed after its sale has two
  `parcels` rows, one containing the sale's date and one containing
  `legal_as_of`; its unchanged geometry has one row.
- A parcel retired before `legal_as_of`, sold in the window, is in the
  dataset; a voided parcel isn't, nor its sale rows.
- A parcel without geometry is in `parcels` and not in `parcel_geometry`.
- An improvement on two parcels has two `parcel_improvements` rows.
- The code filter keeps only transfers with a listed code; no filter keeps
  every transfer in the window.
- A named valuation writes `parcel_values` and `improvement_values`; none
  writes neither.
- Correcting a parcel after the dataset is written changes none of its
  files.
- An attempt that fails before recording leaves no dataset row, and a retry
  records one with new file IDs.
- **Memory:** on a generated county of 250,000 parcels, the job's peak heap
  stays under a bound set in the plan, and roughly level with the fixture
  run's.

### e2e (local stack)

- Create a dataset through the gateway, poll its operation to success,
  find it in `ListModelingDatasets`, download every file with the signed
  URLs, and check each checksum.
- A Python check, with pinned pandas, pyarrow and geopandas, reads every
  file, with `parcel_geometry` through `geopandas.read_parquet`, and
  matches the manifest's row counts.

## Docs

- **Public API README:** a "Modeling datasets" section: how to request
  and download one, the versions rule with a pandas example for the
  universe and for a sale's characteristics, every file and column of
  schema version 1, field names, and the properties columns.
- **`docs/architecture.md`:** the new settings, the `assessment` worker
  pool, and the first storage purpose.
- **The intent:** its open questions marked answered here.

## Acceptance criteria

1. `CreateModelingDataset` queues a job whose dataset reads back with
   pandas and geopandas, with the row counts and checksums its manifest
   states.
2. A sale's parcel and improvement characteristics as of its date can be
   found by key and date, and no version is written twice.
3. Correcting a parcel after a dataset is written changes none of its
   files.
4. The exporter's memory stays flat on a generated county much larger than
   the fixtures.
5. `ListModelingDatasets`, `GetModelingDataset` and
   `GetModelingDatasetDownloadUrls` work through the gateway, and the URLs
   expire.
6. The public README documents schema version 1.
7. `buf breaking` passes, and the release is `feat:`.

## Out of scope

- **Deleting datasets and retention**, which come with the first feature
  that cites one.
- **Datasets of part of the jurisdiction**, and reusing an existing
  dataset.
- **Validity judgments on sales**, time adjustment and cost values.
- **Improvement geometry, zoning and affordances.** Each can be a later
  file, a minor change.
- **Legal geometry** in its local projection. The geodesic area covers the
  measurement need.
- **CSV.** Parquet only.
- **Converting a dataset into a tool's own layout**, a client step.
- **Moving the tables into the assessment module.**
- **Recording who requested a dataset**, until the caller is known.

# Spec: modeling datasets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-17 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md), part of [`../../assessment-workflow/intent.md`](../../assessment-workflow/intent.md) |
| **Depends on** | [`../object-storage/spec.md`](../object-storage/spec.md), [`../batch-jobs/spec.md`](../batch-jobs/spec.md) |
| **Used by** | The input sets and runs specs ([`../../modeling-runs/intent.md`](../../modeling-runs/intent.md)), cost estimate sets ([`../../cost-estimates/intent.md`](../../cost-estimates/intent.md)), enrichment sets ([`../../enrichment-sets/intent.md`](../../enrichment-sets/intent.md)), and roll exports ([`../../roll-exports/intent.md`](../../roll-exports/intent.md)) |

This spec adds modeling datasets: a snapshot of the jurisdiction's
parcels, improvements, sales and prior values, written as files by a batch
job and kept. It is the first feature to store files, the first job kind
outside `core`, and the first tables in a module's own schema. The order
of the work goes in `plan.md`, written after this spec is accepted.

## Problem

See the intent. In short: Land Painter and openavmkit tools need the whole
jurisdiction's data at once, as one consistent snapshot, and every object
built from it needs to name what it was built on. The API pages records 100
at a time, each page reading the database afresh, and nothing records what
data a result came from.

## Decisions

| Question | Decision |
|---|---|
| Module ID | **`real_property_assessment`** (owner, 2026-12-18), answering the open question in [`../../assessment-workflow/intent.md`](../../assessment-workflow/intent.md). The Postgres schema, the object storage purpose, the job kind and the worker pool all use it. |
| Where the tables live | **The `real_property_assessment` schema, not `core`.** Both tables are new, refer to nothing in `core` by foreign key (`valuation_id` is a public_id), and are the module's catalog, which the object storage spec puts in per-module tables. Starting them in the module's schema saves moving them later. This departs from the workflow intent's outcome 1 ("built in `core` first") for these tables only: `core.valuations` stays where it is, and the RPCs and policy stay in today's services until the module move. The cost: when later assessment tables (input sets, runs) go in the same schema, a reference from `core.valuations` to a run crosses schemas, so it's a public_id without a foreign key, until valuations move too. |
| Sale-time characteristics | **Versions, each stored once** (owner, 2026-12-17). Files with legal time hold one row per version: the version in effect at the dataset's legal date, plus any other version in effect at the date of a sale the dataset holds. Sales join to them by key and date. Nothing is copied onto sales ([Versions](#versions)). |
| Which sales | **Every transfer in the requested window, by default, with an optional code filter** (owner, 2026-12-17). The request names `sales_since`. It may also name transfer codes: only transfers with at least one of them are included. civil-os doesn't judge validity; tools and input sets do, and their flags belong to them. |
| Scope | **The whole jurisdiction** (owner, 2026-12-17). A request names only its legal date, sales window, code filter and, optionally, a valuation for prior values. Filters by neighborhood or land use can be added later without breaking anything. |
| Reuse | **None.** Every request writes a new dataset, even for the same arguments: its system time differs, and so may its data. |
| Deletion and retention | **None in this spec** (owner, 2026-12-17). There is no delete RPC and no retention job. Deletion, retention and manual pins (a dataset kept for a whole modeling period, before anything cites it) have their own intent, `docs/modeling-dataset-retention/intent.md` (PR #238). |
| Time adjustment | **Raw prices.** A time-adjusted price is made by a tool and belongs to the input set or run that made it. |
| Cost values | **Not joined.** A cost estimate set is built from a dataset, so a dataset can't include one. Tools join the two. |
| Derived fields | **Only what needs the geometry**: centroid longitude and latitude and the geodesic area. Age needs a tool's reference date, acreage is a unit conversion, and distances come from enrichment sets. |
| Units | **civil-os's own: metres, square metres, the currency stored.** Tools convert. |
| Office-specific properties | **Flattened.** `properties` JSON on parcel and improvement attributes becomes one column per top-level key, `properties.<key>`, typed from the values in the snapshot ([Properties](#properties)). |
| Lookups | **Their own files, keyed by public_id.** A parcel row holds its land use's ID, not its code and name, so a lookup's data is stored once. |
| Owner names | **Left out**, as in roll exports. No party data is written. |
| Format | **GeoParquet 1.1** for files with geometry, **Parquet** for the rest, a **JSON manifest**, all in one object storage purpose. Each file's format is listed in [Files](#files). |
| Schema version | **A string, `major.minor`**, starting at `"1.0"`. Adding a file or column bumps the minor version; anything else bumps the major ([Field names](#field-names)). |
| File names in the API | **An enum**, `ModelingDatasetFileName`, not an open string ([Public API](#public-api)). |
| Who may request and download | **By method in policy**: the default policy lets any authenticated caller call every RPC here, as for writes today. |
| Who requested it | **Not recorded yet.** Backends don't know the caller until [`../../users/intent.md`](../../users/intent.md) lands, as for operations. The column is added then. |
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
  values for its parcels and improvements, whatever the `legal_as_of`
  ([`../valuation-read-rule/spec.md`](../valuation-read-rule/spec.md)).
  Unknown is `NOT_FOUND`.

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

| File | Format | Rows | Columns |
|---|---|---|---|
| `parcels` | Parquet | Versions of `parcel_attributes` | `parcel_id`, `legacy_id`, `valid_from`, `valid_to`, `land_use_id`, `address_id`, `land_area_sq_m`, `frontage_m`, `depth_m`, `properties.*` |
| `parcel_geometry` | GeoParquet | Versions of `geo.parcel_geometry` | `parcel_id`, `valid_from`, `valid_to`, `geometry` (MultiPolygon, EPSG:4326, WKB), `centroid_longitude`, `centroid_latitude`, `geodesic_area_sq_m` |
| `parcel_neighborhoods` | Parquet | Versions of `parcel_neighborhoods` | `parcel_id`, `neighborhood_id`, `valid_from`, `valid_to` |

A parcel without geometry has rows in `parcels` and none in
`parcel_geometry`, as reads list it with none.

**Improvements**

| File | Format | Rows | Columns |
|---|---|---|---|
| `improvements` | Parquet | Versions of `improvement_attributes` | `improvement_id`, `legacy_id`, `valid_from`, `valid_to`, `improvement_type_id`, `improvement_condition_id`, `improvement_quality_id`, `address_id`, `area_sq_m`, `full_bathrooms`, `half_bathrooms`, `bedrooms`, `year_built`, `effective_year_built`, `units`, `depreciation_modifier_override`, `quality_adjustment_modifier_override`, `properties.*` |
| `parcel_improvements` | Parquet | Versions of `parcel_improvements` | `parcel_id`, `improvement_id`, `is_primary`, `valid_from`, `valid_to` |

An improvement may sit on more than one parcel, so the link is its own
file.

**Sales**

| File | Format | Rows | Columns |
|---|---|---|---|
| `sales` | Parquet | One per transfer in the window (and the code filter) | `sale_id`, `legacy_id`, `transfer_timestamp`, `transfer_amount`, `deed_book`, `deed_page` |
| `sale_parcels` | Parquet | One per sale and parcel | `sale_id`, `parcel_id`, `transferred_share` |
| `sale_improvements` | Parquet | One per sale and improvement transferred on its own | `sale_id`, `improvement_id`, `transferred_share` |
| `sale_codes` | Parquet | One per sale and code | `sale_id`, `transfer_code_id` |

`transferred_share` is the sum of the grantees' shares of that parcel or
improvement. Grantors and grantees themselves are parties, and left out. A
sale whose parcels are all voided is left out.

**Prior values**, only when the request names a valuation:

| File | Format | Rows | Columns |
|---|---|---|---|
| `parcel_values` | Parquet | One per dataset parcel with a value in the named valuation | `parcel_id`, `market_value`, `assessed_value` |
| `improvement_values` | Parquet | The same, per improvement | `improvement_id`, `market_value`, `assessed_value` |

**Lookups**, the rows the other files refer to:

| File | Format | Columns |
|---|---|---|
| `land_uses` | Parquet | `land_use_id`, `land_use_type_id`, `code`, `name` |
| `land_use_types` | Parquet | `land_use_type_id`, `code`, `name` |
| `improvement_types` | Parquet | `improvement_type_id`, `code`, `name` |
| `improvement_conditions` | Parquet | `improvement_condition_id`, `legacy_id`, `name`, `depreciation_modifier` |
| `improvement_qualities` | Parquet | `improvement_quality_id`, `legacy_id`, `name`, `quality_adjustment_modifier` |
| `neighborhoods` | Parquet | `neighborhood_id`, `neighborhood_definition_id`, `legacy_id`, `name` |
| `neighborhood_definitions` | Parquet | `neighborhood_definition_id`, `legacy_id`, `name` |
| `transfer_codes` | Parquet | `transfer_code_id`, `transfer_code_type_id`, `legacy_id`, `name`, `description` |
| `transfer_code_types` | Parquet | `transfer_code_type_id`, `legacy_id`, `name`, `description` |
| `addresses` | Parquet | `address_id`, `formatted_address`, `locality`, `postal_code`, `administrative_area_code`, `country_code`, `longitude`, `latitude` |

Descriptions of land uses and improvement types are left out: they explain
a code to a person and aren't modeling data. Each lookup file holds only
the rows the dataset refers to.

**`manifest`** (JSON, saved as `manifest.json`):

```json
{
  "schema_version": "1.0",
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

The files and columns above are **schema version `"1.0"`**, documented in
the public API README. The version is a string, `major.minor`:

- Adding a file or column is a minor change: `"1.1"`. A tool written for
  `1.0` reads a `1.1` dataset, ignoring what it doesn't know.
- Removing or renaming a file or column, or changing its type or meaning,
  is a breaking change to the public API (`!`) and a new major version:
  `"2.0"`.

A tool checks the major version, and the minor only when it needs a file or
column added since. `properties.*` columns are the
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
| `real_property_assessment` | `datasets` | 5000 MiB per file | `application/vnd.apache.parquet`, `application/json` |

Files are written by the job directly, not uploaded, at
`real_property_assessment/datasets/<dataset id>/<file id>.<ext>`. The file ID is the
file's catalog row's public_id. A file over the limit fails the job
(`FAILED_PRECONDITION`, naming the file).

**Bucket settings:**

- `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL`, required: job-runner
  writes the files.
- `CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL`, required:
  database-reader signs downloads. It needs only `s3:GetObject` (or the
  host's equivalent) and signing rights, not the object storage spec's
  write grants.

This is the first feature to store files, so part 1 of the owner's manual AWS
check ([`../object-storage/spec.md`](../object-storage/spec.md), acceptance
criterion 9) must pass in one environment before any other gets the release.
Part 2 covers client uploads, which datasets don't have.

### Tables

Both in a new **`real_property_assessment`** schema, both immutable once
written, with no history twin, as for catalog rows. The schema is declared
in the Atlas HCL with the tables.

**`real_property_assessment.modeling_datasets`**

| Column | Type | Notes |
|---|---|---|
| `modeling_dataset_id` | `bigint` identity | Primary key. |
| `public_id` | `uuid` | Unique, default `gen_random_uuid()`. v4: it travels in object keys ([`../../uuidv7-public-ids/intent.md`](../../uuidv7-public-ids/intent.md)). |
| `legal_as_of` | `timestamptz` | |
| `sales_since` | `timestamptz` | Check: `sales_since <= legal_as_of`. |
| `transfer_code_ids` | `uuid[]` | Null when no filter. Check: never empty, and no null elements, so null is the only way to say "no filter". The filter as requested, without duplicates: the codes' names are in the dataset's `transfer_codes` file. An array, not a child table (owner, 2026-12-27): it's written once and read whole, and a child table couldn't have a foreign key to the codes in `core` either. |
| `valuation_id` | `uuid` | The valuation's public_id, null when none. No foreign key: the dataset holds the values, and the valuation's later fate doesn't change them. |
| `read_at` | `timestamptz` | The snapshot's system time. |
| `schema_version` | `text` | Check: matches `^[0-9]+\.[0-9]+$`. |
| `created_at` | `timestamptz` | Default `now()`: when the dataset was recorded. |
| `operation_id` | `uuid` | Unique. The public_id of the operation that made the dataset, so a retry never records a second one ([The job](#the-job)). No foreign key: operations are deleted after their retention. Not in the API. |
| `system_updated_at`, `trace_id` | | As every table. `trace_id` is the starting request's. |

**`real_property_assessment.modeling_dataset_files`**, the catalog, with the columns the object
storage spec requires (`status` always `recorded`, since nothing is
uploaded) and:

| Column | Type | Notes |
|---|---|---|
| `modeling_dataset_id` | `bigint` | Foreign key to `real_property_assessment.modeling_datasets`, inside the schema. |
| `name` | `text` | `parcels`, `manifest`, and so on, as in the manifest and field names. Unique with the dataset. |
| `row_count` | `bigint` | Null for the manifest. |

A dataset row is inserted with all its file rows in one transaction, at
the end of the job, so a dataset is either complete or absent.

### The job

Kind **`real_property_assessment.modeling_dataset`**, in a new
`real_property_assessment` worker pool
(`CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_WORKERS`, default 2):

- **Request:** the validated request, with `legal_as_of` resolved.
- **Response:** the `ModelingDataset`.
- **Max attempts:** 3. **Timeout:** 4 hours, for a large county.
- **No concurrency key.** The worker count limits load on the database.
- **Progress:** files written out of files to write.

Each attempt:

1. Opens the snapshot and resolves the parcels, improvements and sales in
   the dataset into temporary tables, so every file reads the same sets.
   Postgres refuses `CREATE TEMP TABLE` in a read-only transaction, so the
   transaction creates them first (`ON COMMIT DROP`), then runs
   `SET TRANSACTION READ ONLY` before it reads or fills anything.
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

**One dataset per operation.** If job-runner stops after step 5 but before
the operation is finished, the job runs again. An attempt first looks for a
dataset with its `operation_id`, and returns that one if it exists. If two
attempts overlap after a lost lease, the unique `operation_id` refuses the
second insert, and that attempt returns the first one's dataset.

**Starting it** checks the request in job-runner before queuing: the time
bounds, that each transfer code and the valuation exist, and the bucket is
configured. Its errors are `INVALID_ARGUMENT` and `NOT_FOUND`, naming the
field.

**The exporter** is a package of its own (`internal/datasetexport`), not
job code, so roll exports can reuse it for a certified roll's files
([`intent.md`](intent.md), outcome 6).

### Size and time

Rough estimates, to plan storage and the job's timeout. The memory test
logs the real figures for a generated county, given after the estimates.

**Assumptions**, per parcel: 0.9 improvements; 1.2 versions of each record
with legal time (the one at `legal_as_of`, and some at sale dates); 0.5
sales, from a five-year window of every transfer, each covering 1.2
parcels with 1.5 codes; one address; ten `properties` keys; polygons of
about ten vertices. Parquet is compressed with zstd, and public_ids as
36-character strings compress to about half.

| File | Bytes per parcel |
|---|---|
| `parcel_geometry` | ~300 |
| `parcels` | ~120 |
| `improvements`, `parcel_improvements` | ~180 |
| `addresses` and the other lookups | ~80 |
| Sales files | ~75 |
| Prior values | ~65 |
| `parcel_neighborhoods` | ~60 |
| **Total** | **~900, about 1 KB, in about 10 rows** |

**Time**, for one worker writing files in turn: about 100,000 rows a
second read, encoded and hashed; the centroid and geodesic area at about
30,000 geometries a second; a few minutes at most to resolve the sets into
temporary tables; uploads at 50 MB/s or more.

| Parcels | Size | Rows | Time |
|---|---|---|---|
| 10,000 | ~10 MB | ~100,000 | under 30 s |
| 100,000 | ~100 MB | ~1 million | 1–2 min |
| 500,000 | ~500 MB | ~5 million | 3–10 min |
| 1,000,000 | ~1 GB | ~10 million | 5–20 min |

Each figure could be half or double. Most of the spread is in the sales
window and how many transfers a county records, polygon detail, and the
number of `properties` keys. The largest file, `parcel_geometry`, is about
300 MB at a million parcels, far under the 5000 MiB limit, and the 4-hour
timeout leaves a wide margin. At about $0.023 per GB-month (S3 Standard),
keeping a million-parcel dataset costs about 2 cents a month, which
matters to retention only in bulk.

**Measured** by the memory test (2026-12-27, one 12-CPU machine running
the exporter, Postgres and SeaweedFS), on generated counties with every file,
prior values included:

| Parcels | Size | Rows | Time | Peak heap |
|---|---|---|---|---|
| 100,000 | 41 MB | 1.0 million | 9 s | 235 MiB |
| 250,000 | 101 MB | 2.4 million | 22 s | 303 MiB |

That is about 405 bytes per parcel, 97 of them `parcel_geometry`: half the
estimate, and faster. The generated values are more regular than a real
county's and only 7% of its records have a second version, so the
estimates above stand as the ones to plan with. The heap stops growing once
the batches and upload buffers are full: a file of 2 million polygons peaks
at 348 MiB, against 315 for 500,000.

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
  string schema_version = 7;              // "1.0"…
  google.protobuf.Timestamp create_time = 8;
  repeated ModelingDatasetFile files = 9;
}

message ModelingDatasetFile {
  ModelingDatasetFileName name = 1;
  optional int64 row_count = 2;             // unset for the manifest
  int64 size_bytes = 3;
  civil.public.storage.v1.Checksum checksum = 4;
}

message GetModelingDatasetDownloadUrlsRequest {
  string id = 1;
  repeated ModelingDatasetFileName names = 2;  // empty: every file
}
message GetModelingDatasetDownloadUrlsResponse {
  repeated ModelingDatasetDownload downloads = 1;
}
message ModelingDatasetDownload {
  ModelingDatasetFileName name = 1;
  civil.public.storage.v1.DownloadTarget target = 2;
}

// One value per file of every schema version so far. The value's name is
// MODELING_DATASET_FILE_NAME_ and the file's name in upper case.
enum ModelingDatasetFileName {
  MODELING_DATASET_FILE_NAME_UNSPECIFIED = 0;
  MODELING_DATASET_FILE_NAME_MANIFEST = 1;
  MODELING_DATASET_FILE_NAME_PARCELS = 2;
  MODELING_DATASET_FILE_NAME_PARCEL_GEOMETRY = 3;
  MODELING_DATASET_FILE_NAME_PARCEL_NEIGHBORHOODS = 4;
  MODELING_DATASET_FILE_NAME_IMPROVEMENTS = 5;
  MODELING_DATASET_FILE_NAME_PARCEL_IMPROVEMENTS = 6;
  MODELING_DATASET_FILE_NAME_SALES = 7;
  MODELING_DATASET_FILE_NAME_SALE_PARCELS = 8;
  MODELING_DATASET_FILE_NAME_SALE_IMPROVEMENTS = 9;
  MODELING_DATASET_FILE_NAME_SALE_CODES = 10;
  MODELING_DATASET_FILE_NAME_PARCEL_VALUES = 11;
  MODELING_DATASET_FILE_NAME_IMPROVEMENT_VALUES = 12;
  MODELING_DATASET_FILE_NAME_LAND_USES = 13;
  MODELING_DATASET_FILE_NAME_LAND_USE_TYPES = 14;
  MODELING_DATASET_FILE_NAME_IMPROVEMENT_TYPES = 15;
  MODELING_DATASET_FILE_NAME_IMPROVEMENT_CONDITIONS = 16;
  MODELING_DATASET_FILE_NAME_IMPROVEMENT_QUALITIES = 17;
  MODELING_DATASET_FILE_NAME_NEIGHBORHOODS = 18;
  MODELING_DATASET_FILE_NAME_NEIGHBORHOOD_DEFINITIONS = 19;
  MODELING_DATASET_FILE_NAME_TRANSFER_CODES = 20;
  MODELING_DATASET_FILE_NAME_TRANSFER_CODE_TYPES = 21;
  MODELING_DATASET_FILE_NAME_ADDRESSES = 22;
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
- **`GetModelingDatasetDownloadUrls`**: 15-minute signed `GET`s, one per
  file asked for, in the order asked (or the enum's order, for every
  file), with the saved file name `<name>.parquet` or `manifest.json`.
  `UNSPECIFIED`, or a file the dataset doesn't hold (prior values with no
  valuation, or a file added in a later schema version than the
  dataset's), is `INVALID_ARGUMENT`, naming it.

**Why an enum.** The files are a fixed set, changed only by a schema
version, so clients get the set from the generated code and can't misspell
one, and a handler switches on a closed type. Adding a file adds a value,
which `buf breaking` allows, and a client built before it sees an unknown
value only in a dataset of the newer version. Proto maps can't be keyed by
an enum, so the response is a list. The manifest, the catalog's `name`
column and [field names](#field-names) keep the lower-case spelling
(`parcels`), which the enum maps to one-to-one.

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
  reads (listed in the plan), `USAGE` on the `real_property_assessment`
  schema, `SELECT` and `INSERT` on `real_property_assessment.modeling_datasets` and
  `real_property_assessment.modeling_dataset_files`, and `USAGE` on their
  sequences.
- **database-reader:** `USAGE` on the schema and `SELECT` on both new
  tables.

### Configuration

| Service | Variable | Required | Default |
|---|---|---|---|
| job-runner | `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL` | yes | |
| job-runner | `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_WORKERS` | no | `2` |
| database-reader | `CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL` | yes | |

Compose points both bucket settings at the `civil-os-dev` bucket.

### Other exports

A modeling dataset is shaped for model fitting. An export for other
analysis, such as a city studying land use near transit, or a valuation
impact study ([`../../roll-exports/intent.md`](../../roll-exports/intent.md)),
would share the read snapshot, the exporter and object storage, and likely
differ in:

- **Time.** One row per parcel as of a date. Sale-time versions serve
  sales comparison, and confuse a spreadsheet.
- **Shape.** Analysts in a GIS or spreadsheet want codes resolved to names
  on each row, not lookup files to join. Stored that way it would repeat a
  lookup on every row, so flattening is better done when downloading or in
  the client.
- **Area.** Part of the jurisdiction, clipped to a city or other boundary.
- **Content.** Zoning, affordances, improvement geometry or certified
  values; often no sales, or only those with chosen codes.
- **Format.** GeoPackage, CSV or one GeoParquet file, for desktop tools.
- **Audience.** Possibly published as open data, with policy deciding who
  may download it and what is redacted.
- **Lifetime.** Refreshed on a schedule behind a stable "latest" link, and
  kept for less time.

These would be their own kinds, with their own file schema, purpose and
retention, not options on `CreateModelingDataset`, so the modeling file
schema stays a contract with the modeling tools.

## Testing

### Unit tests

- Request validation: `sales_since` after `legal_as_of`, malformed IDs,
  `legal_as_of` defaulting to the request time.
- Properties typing: each JSON type, mixed types, nested values, nulls, and
  a key colliding with a column.
- Manifest: columns listed with their types, `properties.*` included, and
  `schema_version` `"1.0"`.
- Every `ModelingDatasetFileName` value but `UNSPECIFIED` maps to a file
  the exporter writes, and back.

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
- An improvement on two parcels has two `parcel_improvements` rows. (The
  schema allows one at a time today, so the test drops that constraint.)
- The code filter keeps only transfers with a listed code; no filter keeps
  every transfer in the window.
- A named valuation writes `parcel_values` and `improvement_values`; none
  writes neither.
- Correcting a parcel after the dataset is written changes none of its
  files.
- An attempt that fails before recording leaves no dataset row, and a retry
  records one with new file IDs.
- **Memory:** on generated counties of 100,000 and 250,000 parcels, the
  job's peak heap stays under a bound set in the plan, and is roughly level
  between the two. (The fixtures don't fill one batch, so they can't show
  it.) The test also logs each dataset's size and the job's time, to check
  [the estimates](#size-and-time). It's too heavy for CI, so it runs
  locally (`mise run perf:datasets`), and its output goes in the PR.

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
- **`docs/architecture.md`:** the new settings, the `real_property_assessment` schema and worker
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
6. The public README documents schema version `"1.0"`.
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
- **Moving the RPCs and policy into the real property assessment
  module**, and `core.valuations` into its schema.
- **Recording who requested a dataset**, until the caller is known.

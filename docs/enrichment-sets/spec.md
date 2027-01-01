# Spec: enrichment sets, starting with OpenStreetMap

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2027-01-01 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) |
| **Depends on** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Used by** | Land table sets ([PR #251](https://github.com/civil-labs/civil-os/pull/251)) and modeling runs ([PR #252](https://github.com/civil-labs/civil-os/pull/252)), once each can name one |

civil-os downloads data from outside sources and calculates values from it for
each parcel, such as the distance to water. This spec covers the parts every
source shares, and the first source, OpenStreetMap. The order of work goes in
`plan.md`, once this is accepted.

| Term | Meaning |
|---|---|
| **Type** | What the data is: its schema, its parcel fields and how they're calculated |
| **Provider** | A place to get a type's data |
| **Enrichment set** | One download: a copy of a source at one time |
| **Parcel enrichment set** | The values calculated from one enrichment set for one dataset's parcels |

## Decisions

| Question | Decision |
|---|---|
| First type | **OpenStreetMap** (owner). Overture would be a separate type. |
| First provider | **[Geofabrik](https://download.geofabrik.de)'s daily extract files**, not a query service ([why](#why-extract-files)). |
| Which features | **Six categories: water, rivers, coastline, parks, golf courses and universities.** They follow openavmkit's built-in tags. |
| Parcel fields | **For each category, the distance to the nearest feature and that feature's ID.** The ID lets an office show which lake a distance was measured to. |
| How distances are measured | **As openavmkit does** (owner): boundary to boundary, in a projection centred on the parcels. |
| Nothing nearby | **A null distance means nothing within the set's search distance. A missing row means unknown.** |
| Area downloaded | **Around the current parcels' extent, plus the search distance**, 10 km by default. So a lake just outside the jurisdiction counts. |
| Date of the values | **The source's date.** They say nothing about earlier dates, and each tool decides how to use them for old sales (owner). |
| One step or two | **Either.** A download can also calculate for one dataset in the same job. That's required when files aren't kept. |
| Turning types on, and file storage off | **Deployment settings, not an API.** civil-os has no admin role yet, and provider credentials have to be deployment settings anyway. |
| Where distances are calculated | **In PostGIS, in temporary tables.** It's already there, and the method is fast enough ([measured](#speed)). |
| Who may use it | **Whoever the policy allows.** The default policy lets any signed-in caller use every RPC here, as for datasets. |

### Why extract files

Public query services run Overpass. The main one's operator says using it in
commercial apps and websites is against its usage policy in almost all cases
([OpenStreetMap wiki](https://wiki.openstreetmap.org/wiki/Overpass_API)).
The same page suggests regional extracts instead. They also suit us better:

- **They're dated.** Each file holds OpenStreetMap as of a stated time, and has
  a checksum.
- **They reveal less.** Geofabrik sees which state was downloaded, not which
  jurisdiction.

The cost is size. On 2027-01-01 the extracts for Delaware, Texas and California
were 22 MB, 734 MB and 1.3 GB, and a job reads a whole file to find one county.
A paid or self-hosted query service can be added later as another provider.

## Enrichment sets, for every type

Each has:

| | |
|---|---|
| `id` | The set's public ID |
| Type and `schema_version` | `major.minor`, with the same rules as a dataset's |
| Provider | |
| Options | The type's own, with defaults filled in |
| `source_as_of` | The date of the source's data. The oldest, if it came from several files. |
| `downloaded_at` | |
| Area | The rectangle the set covers, in longitude and latitude, before the search distance is added |
| License and attribution | As they were when it was downloaded |
| Source files | Each downloaded file's URL, size, SHA-256 and date |
| `files_kept` | Whether civil-os stored the data |
| Files | The set's own files, if kept |

A set never changes. Every download makes a new one, even with the same
options.

**If files are kept**, the set has a data file with the type's schema and a
`manifest.json` holding the table above. The downloaded files themselves are
never stored: they cover a whole state, and the set keeps only what's in its
area.

**If they aren't**, nothing is ever written to the bucket. The set's record
stays, including the SHA-256 of each downloaded file.

## Parcel enrichment sets, for every type

Each has an `id`, the enrichment set and dataset it was made from, a
`calculation_version`, counts, and two files: `parcel_values.parquet` and
`manifest.json`. It's always stored, and never changes.

`parcel_values` has **one row per row of the dataset's `parcel_geometry`
file**, so it covers parcels that were split or retired after a sale:

| Column | Type | |
|---|---|---|
| `parcel_id` | string | |
| `valid_from` | timestamp | With `parcel_id`, names the row of `parcel_geometry` |
| The type's fields | | |

`valid_from` says which of the parcel's shapes was measured. It doesn't say
what was nearby then: every value is as of the source's date.

**A shape has no row if** it's outside the enrichment set's area, for instance
if it was added after the download. The set counts these. A parcel without
geometry has no row either, as in the dataset. If no shape is in the area, the
job fails.

**`calculation_version`** is a whole number for each type. It goes up when a
change to civil-os would give different values from the same inputs. Within a
version, the same inputs always give the same values.

**Other objects name a field** by the parcel enrichment set's ID and the
field's name, such as `distance_to_water_m`. Land table sets and runs add this
in their own specs. A land table or a run's predictions use the shape in effect
on the dataset's legal date. A run's sales may use the one in effect at the
sale.

## The OpenStreetMap type

Schema version `1.0`, calculation version 1.

**Option:** `search_distance_m`, from 1,000 to 50,000. The default is 10,000.

### Categories

| Category | OpenStreetMap tags (any of) | Shapes |
|---|---|---|
| `water` | `natural` = `water`, `bay` or `strait`; `water` = `reservoir` or `canal` | Areas of at least 10,000 m² |
| `rivers` | `waterway` = `river` or `stream`; `water` = `river` or `stream` | Lines and areas |
| `coastline` | `natural` = `coastline` | Lines |
| `parks` | `leisure` = `park`, `garden` or `playground`; `landuse` = `recreation_ground` | Areas |
| `golf_courses` | `leisure` = `golf_course` | Areas |
| `universities` | `amenity` = `university` or `college` | Areas |

- **The open sea isn't `water`**, because OpenStreetMap only maps its edge.
  Use `coastline`.
- **Small ponds are left out of `water`** by the minimum size, so a retention
  pond doesn't count as waterfront. openavmkit has the same 10,000 m² default,
  but its default settings don't apply it.
- **A river mapped as an area** is often tagged `natural=water` too, and is then
  in both categories.
- **Features mapped only as a point are ignored**, since they have no edge to
  measure to. openavmkit includes them.

Railways and airports, which openavmkit also has, can be added in a minor
version.

### `openstreetmap_features.parquet`

GeoParquet, with one row per feature that comes within the search distance of
the area:

| Column | Type | |
|---|---|---|
| `feature_id` | string | `way/<number>` or `relation/<number>`, as in OpenStreetMap. Unique. |
| `categories` | list of string | At least one |
| `name` | string or null | The feature's `name` tag |
| `geometry` | Polygon, MultiPolygon, LineString or MultiLineString | EPSG:4326. The whole feature, not clipped to the area. |

Areas are built from closed ways and multipolygon relations, holes included.
A feature whose shape can't be built, even after PostGIS's `ST_MakeValid`, is
skipped and counted in the manifest. No contributor names or IDs are stored,
and Geofabrik's public files don't have them.

### Parcel fields

Two for each category, such as `distance_to_water_m` and `nearest_water_id`:

| Field | Type | |
|---|---|---|
| `distance_to_<category>_m` | double or null | Metres. Null if nothing is within the search distance. |
| `nearest_<category>_id` | string or null | The feature it was measured to. Null when the distance is. |

**How it's measured:**

1. Parcels and features are projected to an azimuthal equidistant projection
   in metres, on WGS 84. Its centre is the average of the centroids of the
   shapes in effect on the dataset's legal date. The manifest records it.
2. The distance is the shortest straight line between the parcel and the
   feature. It's 0 if they touch or overlap, so a parcel inside a park is 0
   from it.
3. Distances beyond the search distance become null. Without this, a parcel
   near the edge of the area could be given a feature that isn't its nearest.
4. Of several features at the same distance, the one whose ID sorts first as
   text is used.

**This differs from openavmkit** in what it can find, not how it measures:
openavmkit only downloads features within the rectangle around its parcels'
centroids. Near the edge, civil-os may find something closer.

### License

OpenStreetMap's data is under the
[Open Database License](https://www.openstreetmap.org/copyright). The set's
license is `ODbL-1.0` and its attribution is `© OpenStreetMap contributors`.
Both are in the API and in every manifest, parcel enrichment sets included.

The [OpenStreetMap Foundation](https://osmfoundation.org/wiki/Licence/Licence_and_Legal_FAQ)
says data used only inside an organisation needn't be shared. Data given to
people outside it, including a database derived from OpenStreetMap, must stay
under the same license. So an office should get legal advice before it
publishes parcel values. civil-os shows the license and enforces nothing.

## The Geofabrik provider

1. **Choose files.** Geofabrik publishes an index of its regions with their
   boundaries. The job takes the smallest region that covers part of the area
   (with the search distance added), then the next smallest that covers more
   of it, until no region adds anything. A county on a state line gets both
   states. If no region covers any of it, the job fails.
2. **Download** each one's dated file, such as `delaware-261231.osm.pbf`, so a
   broken download can resume, and check it against Geofabrik's MD5.
3. **Read** the matching features within the area. A feature in two files is
   taken once, from the newer file.

Geofabrik keeps ways and multipolygons that cross a region's boundary whole
([technical details](https://download.geofabrik.de/technical.html)), so a lake
on a state line has its full shape.

**Limits:** 5 GiB for one file and 10 GiB for a set. Files go to temporary disk
and are deleted when the attempt ends, including when it fails. A new attempt
clears what a crashed one left.

**Requests** go only to the configured host, and redirects to another are
refused. They name the client as `civil-os` and its version, and nothing about
the deployment.

## Jobs

Both are in the `real_property_assessment` module, with 3 attempts and a
4-hour timeout.

**`enrichment_set`** downloads, and calculates too if the request names a
dataset:

1. returns the result if an earlier attempt already recorded it;
2. finds the area from the current parcels' shapes;
3. has the provider fetch the data, in the type's schema;
4. writes the set's files, if they're kept;
5. calculates and writes the parcel enrichment set, if a dataset was named;
6. records everything in one transaction.

So either both sets exist or neither does. Downloads from one provider run one
at a time, using a concurrency key.

If the area is wider or taller than 500 km, the job fails with
`FAILED_PRECONDITION` and gives the extent. The likely cause is a parcel with
wrong coordinates.

**`parcel_enrichment_set`** reads a kept set's file and does steps 1, 5 and 6.
It gives the same values as if it had been calculated with the download.

**Parcel shapes come from the dataset's file,** not the live tables, so the
values are for the shapes the dataset holds.

**A failed attempt may leave files in the bucket** that nothing refers to, as
for datasets. The planned cleanup job will delete them. With storage off, those
can only be parcel values.

**Untrusted data.** A file that isn't valid, or is over the limits, fails the
job with the reason. A provider that can't be reached is retried, then fails
with `UNAVAILABLE`.

### Speed

Measured on 2027-01-01 in PostGIS 3.6, on one core, with 250,000 synthetic
parcels and 3,000 features of about 2,000 points each:

| Step | Time |
|---|---|
| Projecting the parcels | 45 s |
| Finding the nearest feature, one category | 10 s |

Large features are first cut into pieces of at most 128 points
(`ST_Subdivide`), so the spatial index can skip most of each one. On a sample
of 100 parcels, the distances were the same as without cutting, to within
10⁻¹² m.

This runs in civil-os's own database. To avoid holding back its cleanup of old
rows, the job doesn't keep one transaction open throughout. The plan tests time
and memory at 250,000 and 1,000,000 parcels, including reading a large extract.

## Public API

A new `civil.public.enrichment.v1` package:

```proto
service EnrichmentTypesService {
  rpc ListEnrichmentTypes(...) returns (...) {}                 // NO_SIDE_EFFECTS
}

service EnrichmentSetsService {
  rpc CreateEnrichmentSet(...) returns (...) {}                 // an Operation
  rpc GetEnrichmentSet(...) returns (...) {}                    // NO_SIDE_EFFECTS
  rpc ListEnrichmentSets(...) returns (...) {}                  // NO_SIDE_EFFECTS
  rpc GetEnrichmentSetDownloadUrls(...) returns (...) {}        // NO_SIDE_EFFECTS
}

service ParcelEnrichmentSetsService {
  rpc CreateParcelEnrichmentSet(...) returns (...) {}           // an Operation
  rpc GetParcelEnrichmentSet(...) returns (...) {}              // NO_SIDE_EFFECTS
  rpc ListParcelEnrichmentSets(...) returns (...) {}            // NO_SIDE_EFFECTS
  rpc GetParcelEnrichmentSetDownloadUrls(...) returns (...) {}  // NO_SIDE_EFFECTS
}

enum EnrichmentType {
  ENRICHMENT_TYPE_UNSPECIFIED = 0;
  ENRICHMENT_TYPE_OPENSTREETMAP = 1;
}

enum EnrichmentProvider {
  ENRICHMENT_PROVIDER_UNSPECIFIED = 0;
  ENRICHMENT_PROVIDER_GEOFABRIK = 1;
}

message CreateEnrichmentSetRequest {
  EnrichmentProvider provider = 1;
  // Also calculate a parcel enrichment set for this dataset.
  // Required if the provider's files aren't kept.
  optional string dataset_id = 2;
  // Which one is set says which type to download.
  oneof options {
    OpenStreetMapOptions openstreetmap = 3;
  }
}

message OpenStreetMapOptions {
  optional int32 search_distance_m = 1;  // 1,000 to 50,000. Default 10,000.
}

// The operation's response.
message CreateEnrichmentSetResult {
  EnrichmentSet enrichment_set = 1;
  optional ParcelEnrichmentSet parcel_enrichment_set = 2;
}

message CreateParcelEnrichmentSetRequest {
  string enrichment_set_id = 1;
  string dataset_id = 2;
}
```

- **`ListEnrichmentTypes`** is the catalog. It returns every type in this
  release, with:
  - its parcel fields: name, type, unit and description;
  - its providers, each with its license, whether it's enabled, and whether its
    files are kept.
- **`CreateEnrichmentSet`** fails at once with:
  - `INVALID_ARGUMENT` if the provider doesn't have that type;
  - `FAILED_PRECONDITION` if the provider isn't enabled, or if its files aren't
    kept and no dataset is named;
  - `NOT_FOUND` for an unknown dataset.
- **`CreateParcelEnrichmentSet`** works even if the provider has since been
  disabled, since it downloads nothing. It fails at once with `NOT_FOUND` for an
  unknown set or dataset, and `FAILED_PRECONDITION` if the set's files weren't
  kept. Its operation's response is the `ParcelEnrichmentSet`.
- **Lists** are newest first and paged, as for datasets. `ListEnrichmentSets`
  can be filtered by type, and `ListParcelEnrichmentSets` by enrichment set or
  dataset.
- **Download URLs** work like the datasets ones, with an enum of file names for
  each kind of set. `GetEnrichmentSetDownloadUrls` returns
  `FAILED_PRECONDITION` if the files weren't kept.

| Public | Mesh service | Served by |
|---|---|---|
| `ListEnrichmentTypes` | `EnrichmentTypesJobService` | job-runner, which has the settings |
| `CreateEnrichmentSet` | `EnrichmentSetsJobService` | job-runner |
| `CreateParcelEnrichmentSet` | `ParcelEnrichmentSetsJobService` | job-runner |
| The rest | `EnrichmentSetsReadService`, `ParcelEnrichmentSetsReadService` | database-reader |

Without job-runner, existing sets can still be read and downloaded.

## Storage

| Module | Purpose | Max size | Content types |
|---|---|---|---|
| `real_property_assessment` | `enrichment` | 5000 MiB per file | `application/vnd.apache.parquet`, `application/json` |

job-runner writes the files directly, as for datasets, at
`real_property_assessment/enrichment/<set id>/<file id>.<ext>`. For both kinds
of set, `<set id>` is that set's own ID.

### Tables

In the `real_property_assessment` schema. Rows are never changed or deleted.
All four have the usual `public_id`, `system_updated_at` and `trace_id`.

**`enrichment_sets`:** `type`, `provider`, `schema_version`, `options` (jsonb),
`source_as_of`, `downloaded_at`, the area's four bounds, `license`,
`attribution`, `source_files` (jsonb), `files_kept`, `operation_id` (unique),
`created_at`.

**`parcel_enrichment_sets`:** `enrichment_set_id` and `modeling_dataset_id`
(foreign keys), `calculation_version`, `row_count`, `outside_area_count`,
`operation_id` (unique), `created_at`.

**`enrichment_set_files`** and **`parcel_enrichment_set_files`:** the object
storage spec's catalog columns, `name`, `row_count` and the set's foreign key.

`options` and `source_files` are JSON because they differ by type or are only
read whole. The foreign keys mean neither a dataset nor an enrichment set can
be deleted while a parcel enrichment set uses it. Runs, land table sets and
rolls will refer to parcel enrichment sets the same way.

## Settings

All optional. With none set, nothing is fetched, job-runner needs no internet
access, and every RPC here except `ListEnrichmentTypes` returns `UNAVAILABLE`.

| Service | Setting, after `CIVIL_OS_<SERVICE>_REAL_PROPERTY_ASSESSMENT_` | Meaning |
|---|---|---|
| job-runner, reader | `ENRICHMENT_BUCKET_URL` | The bucket for both kinds of set |
| job-runner | `ENRICHMENT_PROVIDERS` | Enabled providers, separated by commas: `openstreetmap/geofabrik` |
| job-runner | `ENRICHMENT_DISCARD_FILES` | Whose files not to keep: a whole type (`openstreetmap`) or one provider (`openstreetmap/geofabrik`) |
| job-runner | `ENRICHMENT_GEOFABRIK_URL` | Default `https://download.geofabrik.de`. An office can point it at its own copy, laid out the same way. |

`<SERVICE>` is `JOB_RUNNER` or `READER`. job-runner refuses to start if a name
is unknown, or if a provider is enabled without a bucket.

**`ENRICHMENT_DISCARD_FILES` applies to new downloads.** Files already stored
stay, since nothing here deletes them.

**A provider with credentials** gets its own settings when it's added. They're
never logged, returned by the API or stored in the database.

Deployments that enable Geofabrik also need:

- outbound HTTPS from job-runner to `download.geofabrik.de`;
- up to 10 GiB of temporary disk for job-runner;
- bucket access under `real_property_assessment/enrichment/*`: get and put for
  job-runner, get for the reader;
- job-runner's read access to `real_property_assessment/datasets/*`, which it
  only writes to today. The runs spec needs this too.

**Database grants:** `SELECT` and `INSERT` on the four tables for job-runner,
with `USAGE` on their sequences, and `SELECT` for the reader.

## Testing

No test reaches the internet. A local server stands in for Geofabrik, with a
small index and synthetic extracts.

**Unit:**
- each category's tags, and a feature in two categories;
- choosing regions: one that covers everything, a border needing two, overlapping
  larger regions, and none;
- settings that are refused at startup.

**Integration** (PostGIS and SeaweedFS):
- distances for a parcel that touches, overlaps, is inside, is near and is beyond
  the search distance of a feature, and a lake with an island;
- **openavmkit's own results** for the same synthetic parcels and features,
  stored with the test, match within 1 cm;
- a pond just under the minimum size is ignored, and a lake outside the parcels'
  extent is found;
- a parcel split after a sale has a row for each shape the dataset holds;
- a parcel outside the area has no row and is counted;
- calculating with the download, and later from the kept file, gives the same
  values;
- with storage off, nothing but the parcel enrichment set reaches the bucket,
  and no temporary files remain;
- an interrupted download resumes, a wrong MD5 fails, and a redirect to another
  host is refused;
- an attempt stopped after writing or after recording leads to one result;
- a dataset or enrichment set that's in use can't be deleted;
- **a second, made-up type with records instead of shapes** works without
  changing the shared code, and is built only into tests.

**End to end**, through the gateway: list the types, create a dataset, download
and calculate in one call, calculate again for a second dataset, and compare the
downloaded files' checksums.

**Once, by hand, before release:** a real extract with synthetic parcels.

## Acceptance criteria

1. With Geofabrik enabled, a user can go from nothing to a parcel enrichment set
   with one call and a dataset.
2. One enrichment set serves two datasets without a second download.
3. Distances match openavmkit's within 1 cm for the same parcels and features.
4. Every set shows its source's date, license and attribution.
5. With storage off, no OpenStreetMap shapes are stored, and the parcel
   enrichment set still names its source, date and checksums.
6. Adding a provider to a type changes no RPC's shape, table or parcel field.
   Adding a type adds only its options, its files and enum values.
7. The public README documents both kinds of set and the OpenStreetMap fields.

## Where this departs from the intent

- **Area and source-file checksums replace "each file's checksum"** when files
  aren't kept, since civil-os then never makes the set's own files.
- **Rivers are a category of their own**, separate from water, as in openavmkit.
- **Settings, not an in-app switch,** control what an admin enables.

It answers the intent's open questions, except how permits are matched to
parcels and whether fields can be per building. Those wait for a type that
needs them. Downloads are only on request, not on a schedule.

## Out of scope

- Deleting sets, and retention
  ([`../modeling-dataset-retention/intent.md`](../modeling-dataset-retention/intent.md)).
- Naming parcel enrichment sets in land table sets and runs.
- Other types and providers, and a screen for choosing them.
- Distances to individual named features, and distances along roads.
- Jurisdictions that cross the 180° meridian.

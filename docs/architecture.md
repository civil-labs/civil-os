# Architecture

civil-os is five services in front of one PostGIS database. Each deployment
serves one jurisdiction.

```
                 clients (web apps, scripts, SDKs)
                              │  HTTPS: Connect / gRPC / gRPC-Web, /tiles/
                              ▼
                     ┌─────────────────┐        ┌───────────────────┐
                     │     gateway     │───────▶│ OIDC issuer       │
                     │  auth, CORS,    │  JWKS  │ (the instance's   │
                     │  public API     │        │ IdP)              │
                     └─┬─────┬─────┬─┬─┘        └───────────────────┘
          mesh API     │     │     │ │  HTTP proxy
     (Connect, HTTP/1) │     │     │ └───────────────────────┐
             ┌─────────┘     │     └──────────┐              │
             ▼               ▼                ▼              ▼
     ┌───────────────┐ ┌───────────────┐ ┌─────────────┐ ┌─────────────┐
     │database-reader│ │database-writer│ │ job-runner  │ │ tile-server │
     │  *ReadService │ │ *WriteService │ │ *JobService │ │  (Martin)   │
     │               │ │               │ │ + workers   │ │             │
     └───────┬───────┘ └───────┬───────┘ └──────┬──────┘ └──────┬──────┘
             └─────────────────┴────────┬───────┴───────────────┘
                                        ▼
                              PostgreSQL + PostGIS
                  (bitemporal `core` schema, `jobs` queue)
```

| Service | Code | Default port | Role |
|---|---|---|---|
| gateway | `services/gateway` | 8080 | The only public entry point. Validates OAuth 2.0 access tokens for civil-os's audience, applies CORS, serves the public API, maps public requests to mesh calls, and proxies `/tiles/` to the tile server. |
| database-reader | `services/database-reader` | 50051 | Serves every mesh `*ReadService` with read-only SQL: parcels, improvements, land uses, zoning, affordance types, valuations, neighborhoods, real property transfers, addresses, parties, operations, and modeling datasets and runs, whose files it signs download URLs for. |
| database-writer | `services/database-writer` | 50052 | Serves `ParcelsWriteService` (the parcel writes), `AddressesWriteService` (the address, country and administrative area writes) `LandUsesWriteService` (the land use and land use type writes), `ImprovementsWriteService` (the improvement type writes), `AffordancesWriteService` (the affordance type writes), `PartiesWriteService` (the party writes) and `NeighborhoodsWriteService` (the neighborhood and definition writes). Optional: without it, the gateway answers writes with `Unavailable`. |
| job-runner | `services/job-runner` | 50053 | Runs batch jobs: claims queued operations from `jobs.operations`, runs them in a worker pool per module, and schedules periodic jobs, such as `core.operation_retention`. Serves `OperationsJobService` (cancelling) and each domain's `*JobService` (starting jobs): `ModelingDatasetsJobService`, and `ModelingRunsJobService`, which also signs the runs' upload URLs. Optional: without it, the gateway answers starting and cancelling jobs with `Unavailable`, and nothing runs queued jobs. See [Jobs](#jobs). |
| tile-server | `services/tile-server` | 3000 | [Martin](https://maplibre.org/martin/), serving vector tiles from the database's `core.get_parcel_tiles` function. |

## Public and mesh APIs

There are two sets of protobuf APIs, both under `api/proto`:

- **Public (`civil.public.*`)** is the contract for clients. It's versioned and
  released separately, and checked with `buf breaking`. See
  [`api/proto/public/README.md`](../api/proto/public/README.md). Its Go code in
  `api/gen/go` is importable by anyone.
- **Mesh (`civil.mesh.*`)** is internal traffic between the gateway and the
  database services. It carries no compatibility promise. Its Go code lives in
  `internal/gen/go`, so other modules can't import it.

The gateway owns the mapping between the two, which lets the mesh change
without breaking clients. Generated Go code for both is committed.
`mise run generate` rebuilds it, and CI fails if it's stale.

### Read/write split

A mesh service is its public service's domain plus `ReadService` (served by
the reader), `WriteService` (served by the writer) or `JobService` (served
by job-runner): `ParcelsService` has `ParcelsReadService` and
`ParcelsWriteService`, and `OperationsService` has `OperationsReadService`
and `OperationsJobService`. New public services take a
plural domain name unless the noun has none (`ZoningService`), so going from
a public service to its mesh service only swaps the suffix
(`docs/archive/mesh-plural-service-names/spec.md`). The write services are
`ParcelsWriteService`, `AddressesWriteService`, `LandUsesWriteService`,
`ImprovementsWriteService`, `AffordancesWriteService`, `PartiesWriteService`
and `NeighborhoodsWriteService`. The public API keeps one service for both
reads and writes: the gateway sends the parcel, address, country,
administrative area, land use, improvement type, affordance type, party,
neighborhood and neighborhood definition writes to the writer,
`CancelOperation`, the RPCs that start jobs (`CreateModelingDataset` and
`CreateModelingRun`) and `CreateModelingRunUploadUrls` to job-runner, and every other RPC to the reader.

Each service gets its own database credentials
(`CIVIL_OS_READER_DB_*`, `CIVIL_OS_WRITER_DB_*` and `CIVIL_OS_JOB_RUNNER_DB_*`). Deployments should give the
reader a read-only role. The roles themselves are created outside this repo.

## Data model in brief

The schema is authored in `database/schema/schema.pg.hcl`. Versioned SQL
migrations in `database/migrations/` are generated from it.
The database needs the `postgis`, `btree_gist`, `pgcrypto` and `pg_trgm`
extensions, all in the `extensions` schema.

- **Stable identity.** Entities (`core.parcels`, `core.improvements`, …) carry an
  internal key and a `public_id` UUID. Only the UUID appears in the API.
- **Legal time.** Facts that change in the real world, such as geometry,
  attributes, ownership and zoning, live in tables with a `legal_valid_range`.
  Exclusion constraints stop two facts about the same entity from overlapping
  in legal time. Reads return the row valid now.
- **System time.** Every such table has a `*_history` twin with a
  `system_valid_range`. Triggers copy the previous row there on every update or
  delete, so the database records what it believed and when. Every write
  carries a `trace_id`. The writer takes it from the request's W3C
  `traceparent` header, or generates one.
- **Modules.** Most tables are in `core`. The real property assessment
  module has its own schema, `real_property_assessment`, with no foreign
  keys to or from `core`. It holds modeling datasets
  (`modeling_datasets`, and `modeling_dataset_files`, their file catalog) and
  modeling runs (`modeling_runs`, `modeling_run_model_groups`, and
  `modeling_run_files`, their file catalog). A dataset or a run never changes
  once it's recorded, so none has a history twin
  ([`archive/modeling-datasets/spec.md`](archive/modeling-datasets/spec.md),
  [`archive/modeling-runs/spec.md`](archive/modeling-runs/spec.md)).
- **Voiding.** A parcel recorded in error is marked `is_voided`. Every current
  read hides voided parcels, and parcel writes treat them as not found.
- **Writes say which time they act in**
  ([`archive/address-writes/spec.md`](archive/address-writes/spec.md), the pattern for every
  write API). A *correction* ("we recorded it wrong") rewrites one legal row in
  place, and its bounds don't move: `CorrectAddress`, `CorrectParcel` and
  `CorrectParcelGeometry`. A *change* ("the world changed on date T") splits the
  row containing T: `ChangeAddress`, `ChangeParcel` and
  `ChangeParcelGeometry`. A *retirement* ends the record in legal time:
  `RetireAddress`, and `RetireParcel`, which also ends the parcel's child
  rows (ownership, geometry, valuations and so on) at T. *Voiding* says it
  never existed: `VoidAddress` and `VoidParcel`.
  *Boundary corrections* say a recorded boundary between rows was really
  elsewhere, or never real: `MoveAddressBoundary` and
  `RemoveAddressBoundary`, and for parcels `MoveParcelBoundary`,
  `RemoveParcelBoundary` and their `…ParcelGeometry…` twins, which move
  every row meeting there together. A parcel move that shortens its life
  trims its child rows as a retirement does. In
  every case the history trigger keeps what was there before.

Migrations are plain SQL. CI applies them in order to an empty PostGIS
container. [Atlas](https://atlasgo.io) is used only on a developer machine to
generate them (`mise run db:diff`) and to check `atlas.sum`
(`mise run db:validate`).

### Vector tiles

Tiles aren't an RPC. The gateway proxies `/tiles/` to Martin unchanged, behind
the same OIDC check as the public API, and Martin serves under the `/tiles`
base path (`services/tile-server/config.yaml`). Clients use:

- `/tiles/get_parcel_tiles/{z}/{x}/{y}`: a Mapbox Vector Tile of parcel
  geometries from `core.get_parcel_tiles`;
- `/tiles/get_parcel_tiles`: its TileJSON.

They're documented in prose in
[`api/proto/public/README.md`](../api/proto/public/README.md#vector-tiles),
not in the OpenAPI spec.

> **Known gap:** Martin publishes every geometry table it finds, not just
> `get_parcel_tiles`, including voided parcels and history. See
> [`docs/tile-source-allowlist/intent.md`](tile-source-allowlist/intent.md).

## Configuration

Every variable is named `CIVIL_OS_<SERVICE>_<SETTING>`, so all four services can
share one environment without collisions. `CIVIL_OS_LOG_LEVEL` is the only
variable shared on purpose.

The rules:

- **Fail fast.** A service exits at startup if a required variable is missing,
  a value doesn't parse, or any pre-rename `CIVIL_*` variable (one without the
  `OS_`) is set. The error names the variable.
- **Log levels** use `slog` syntax: `DEBUG`, `INFO`, `WARN` or `ERROR` in any
  case, or an offset such as `INFO+2`. A service's own
  `CIVIL_OS_<SERVICE>_LOG_LEVEL` overrides the shared one. The tile server uses
  Martin's `RUST_LOG` instead.
- **Bucket URLs** are one setting per object storage purpose a service runs:
  `CIVIL_OS_<SERVICE>_<MODULE>_<PURPOSE>_BUCKET_URL`, upper case with `-` as
  `_` (for example
  `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL`). Each
  is required. See [Object storage](#object-storage).

The Old name column maps each variable to the pre-monorepo name it replaced.
The rename isn't backwards compatible, so deployments must switch image names
and variables together.

| Service | Variable | Old name | Required | Default |
|---|---|---|---|---|
| all Go services | `CIVIL_OS_LOG_LEVEL`, overridden by `CIVIL_OS_<SERVICE>_LOG_LEVEL` | `CIVIL_VERBOSE` (`true` = `DEBUG`) | no | `INFO` |
| gateway | `CIVIL_OS_GATEWAY_PORT` | `CIVIL_PORT` | no | `8080` |
| gateway | `CIVIL_OS_GATEWAY_AUTH_SERVER`: the OIDC issuer. A bare host means `https://`, or give a full `http://` or `https://` URL. | `CIVIL_AUTH_SERVER` | yes | |
| gateway | `CIVIL_OS_GATEWAY_IDP_HOST`: where the gateway fetches the issuer's keys, if that differs from the issuer | `CIVIL_IDP_HOST` | yes | |
| gateway | `CIVIL_OS_GATEWAY_AUDIENCE`: civil-os's audience. A token's `aud` must contain it. With Dex, the ID of the client the apps name in `audience:server:client_id:<id>` | (new) | yes | |
| gateway | `CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS`: a JSON array of app (client) IDs. A token's `azp`, or `client_id` if it has no `azp`, must be one of them. Before v0.9.0 it listed accepted audiences. | `CIVIL_ALLOWED_CLIENT_IDS` | no; unset or `[]` accepts any app | |
| gateway | `CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN`: `true` requires the RFC 9068 header `typ: at+jwt`, refusing ID tokens. Leave it off with Dex, which doesn't set it | (new) | no | `false` |
| gateway | `CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL`: `file://`, `s3://`, `gs://` or `azblob://` | `CIVIL_INSTANCE_METADATA_URL` | yes | |
| gateway | `CIVIL_OS_GATEWAY_READER_HOST` | `CIVIL_DB_READER_HOST` | yes | |
| gateway | `CIVIL_OS_GATEWAY_WRITER_HOST` | (new) | no; unset disables writes | |
| gateway | `CIVIL_OS_GATEWAY_JOB_RUNNER_HOST` | (new) | no; unset disables starting and cancelling jobs | |
| gateway | `CIVIL_OS_GATEWAY_TILE_SERVER_HOST` | `CIVIL_TILE_SERVER_HOST` | yes | |
| gateway | `CIVIL_OS_GATEWAY_POLICY_DIR`: a directory of Rego files that replaces the default authorization policy, reloaded when it changes (see Authorization) | (new) | no; unset uses the embedded default | |
| reader | `CIVIL_OS_READER_PORT` | `CIVIL_PORT` | no | `50051` |
| reader | `CIVIL_OS_READER_DB_HOST` / `_PORT` / `_USER` / `_PASS` / `_NAME` | `CIVIL_DB_HOST` / `_PORT` / `_USER` / `_PASS` / `_NAME` | yes (port defaults to `5432`) | |
| reader | `CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL`: the bucket of modeling dataset files, which the reader signs downloads from | (new) | yes | |
| reader | `CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL`: the bucket of modeling run files, which the reader signs downloads from | (new) | yes | |
| writer | `CIVIL_OS_WRITER_PORT` | `CIVIL_PORT` | no | `50052` |
| writer | `CIVIL_OS_WRITER_DB_HOST` / `_PORT` / `_USER` / `_PASS` / `_NAME` | `CIVIL_DB_HOST` / `_PORT` / `_USER` / `_PASS` / `_NAME` | yes (port defaults to `5432`) | |
| job-runner | `CIVIL_OS_JOB_RUNNER_PORT` | (new) | no | `50053` |
| job-runner | `CIVIL_OS_JOB_RUNNER_DB_HOST` / `_PORT` / `_USER` / `_PASS` / `_NAME` | (new) | yes (port defaults to `5432`) | |
| job-runner | `CIVIL_OS_JOB_RUNNER_<MODULE>_WORKERS`: how many of a module's jobs run at once, for each module with job kinds (today `CORE` and `REAL_PROPERTY_ASSESSMENT`) | (new) | no | `2` |
| job-runner | `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_DATASETS_BUCKET_URL`: the bucket job-runner writes modeling dataset files to | (new) | yes | |
| job-runner | `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL`: the bucket of modeling run files, which job-runner signs uploads to, checks and copies | (new) | yes | |
| job-runner | `CIVIL_OS_JOB_RUNNER_SHUTDOWN_GRACE`: how long running jobs get to finish on `SIGTERM` | (new) | no | `30s` |
| job-runner | `CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION`: how long finished operations are kept | (new) | no | `720h` |
| job-runner | `CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION_INTERVAL`: how often retention runs | (new) | no | `1h` |
| tile-server | `CIVIL_OS_TILE_SERVER_DATABASE_URL` | `DATABASE_URL` | yes | |

job-runner's durations use Go's syntax (`30s`, `720h`). A value that doesn't
parse, or is zero or negative, stops it at startup, naming the variable.

`compose.yaml` is a complete working example of this configuration. Besides
the five services it runs PostGIS, Dex, and SeaweedFS, an S3-compatible
object store at `http://s3.localhost:8333`. The gateway reads its instance
metadata from SeaweedFS through an `s3://` URL with the local endpoint.
job-runner writes modeling datasets and runs to it, and the reader signs their
downloads, each with an identity of its own (`dev/seaweedfs/s3.json`).

## Jobs

Work that takes minutes runs in the background, in job-runner
(`docs/archive/batch-jobs/spec.md`). A client starts it with an RPC on the domain's
public service, which returns an **operation**, and follows it with
`OperationsService`: `GetOperation` (poll it, backing off from 1 second to
30), `ListOperations` and `CancelOperation`.

- **One table.** A job and the operation a client follows are one row of
  `jobs.operations`, in its own `jobs` schema. It isn't bitemporal and has
  no history twin. `core.operation_retention`, a periodic job, deletes
  finished operations after `CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION`.
- **Kinds.** Each job kind belongs to a module (`<module>.<name>`), is
  declared in Go and registered at startup (`internal/jobs`). Each module
  has its own worker pool (`CIVIL_OS_JOB_RUNNER_<MODULE>_WORKERS`), so one
  module's long jobs can't starve another's. A kind may name a concurrency
  key, and two jobs with the same key never run at once.
- **Claiming and leases.** A worker claims a queued job with
  `FOR UPDATE SKIP LOCKED` and holds a 60-second lease, renewed every 20
  seconds with any progress the job reported. If its worker dies, the lease
  runs out and the job is claimed again, so **every job must be safe to
  run twice**, or able to resume.
- **Retries.** A job that fails with `InvalidArgument`, `FailedPrecondition`,
  `NotFound`, `AlreadyExists`, `PermissionDenied`, `OutOfRange`, or an error
  wrapped with `jobs.Permanent`, fails at once with that error. Any other
  error is retried after 10 s, doubling to at most 10 minutes, up to the
  kind's attempts (5 by default). An error that isn't a `*connect.Error`
  is stored as `Internal` "job failed": its text may hold database detail,
  so it's only logged, with the operation's trace ID.
- **Cancellation** is cooperative. A queued job is cancelled at once. A
  running one is asked to stop, sees it at its next lease renewal, and ends
  `cancelled` unless it finishes first.
- **Connections.** job-runner's pool has room for every worker to hold a
  connection for its whole job, as an export does, and four more for lease
  renewals, scheduling and RPCs. Count them when raising a worker count.
- **Periodic jobs.** job-runner checks every 10 seconds and queues a
  periodic kind's next job once the last ended its interval ago. A unique
  index keeps it to one live job per kind across replicas.
- **Shutdown.** On `SIGTERM`, job-runner stops claiming and gives running
  jobs `CIVIL_OS_JOB_RUNNER_SHUTDOWN_GRACE`. Jobs still running then are
  stopped and left for their leases to run out. None is marked failed.
- **Responses.** A job's response is stored as a `google.protobuf.Any` of
  its mesh type. The gateway maps it to the kind's public message, and
  leaves out one with no mapping rather than show a mesh type.
- **Grants.** job-runner's role needs `USAGE` on `jobs`, and `SELECT`,
  `INSERT`, `UPDATE` and `DELETE` on `jobs.operations`, plus what each
  kind's spec lists: for `real_property_assessment.modeling_dataset`, see
  [Modeling datasets](#modeling-datasets), and for
  `real_property_assessment.modeling_run`, [Modeling runs](#modeling-runs). The reader's role needs `USAGE` on `jobs` and
  `SELECT` on `jobs.operations`.
- **Who can see an operation.** Anyone the policy lets call
  `OperationsService`, for now. Operation IDs are random, and a deployment
  that wants to limit `ListOperations` or `CancelOperation` does so in its
  policy.

## Modeling datasets

`real_property_assessment.modeling_dataset` is the kind behind
`CreateModelingDataset` ([`archive/modeling-datasets/spec.md`](archive/modeling-datasets/spec.md)).
The files and columns are a public contract, described in
[`api/proto/public/README.md`](../api/proto/public/README.md#modeling-datasets).

- **The exporter** (`internal/datasetexport`) reads everything in one
  `REPEATABLE READ` transaction, streams each table into a Parquet file and
  stores it, then writes a manifest. No file is held in memory: a county of
  250,000 parcels takes about 300 MiB at its peak
  (`mise run perf:datasets`).
- **Recording.** The dataset and its catalog rows are inserted in one
  transaction at the end, so a dataset is complete or absent. An attempt
  that fails before that leaves files no row names.
- **One per operation.** A retry after the dataset was recorded returns
  that dataset.
- **job-runner's grants**, besides those for jobs:
  - `TEMPORARY` on the database, for the snapshot's temporary tables;
  - `USAGE` on the schemas `core`, `geo`, `extensions` and
    `real_property_assessment`;
  - `SELECT` on `geo.parcel_geometry` and, in `core`: `parcels`,
    `parcel_attributes`, `parcel_neighborhoods`, `parcel_improvements`,
    `improvements`, `improvement_attributes`, `improvement_types`,
    `improvement_conditions`, `improvement_condition_attributes`,
    `improvement_qualities`, `improvement_quality_attributes`, `land_uses`,
    `land_use_types`, `neighborhoods`, `neighborhood_definitions`,
    `addresses`, `address_attributes`, `countries`, `administrative_areas`,
    `real_property_transfers`, `real_property_transfer_party_parcels`,
    `real_property_transfer_party_improvements`,
    `real_property_transfer_code_assignments`,
    `real_property_transfer_codes`, `real_property_transfer_code_types`,
    `valuations`, `parcel_valuations` and `improvement_valuations`;
  - `SELECT` and `INSERT` on `real_property_assessment.modeling_datasets`
    and `modeling_dataset_files`.
- **The reader's grants:** `USAGE` on `real_property_assessment`, and
  `SELECT` on these two tables.

## Modeling runs

`real_property_assessment.modeling_run` is the kind behind `CreateModelingRun`
([`archive/modeling-runs/spec.md`](archive/modeling-runs/spec.md)). A tool uploads a run's files
with signed URLs, then registers them. The format is a public contract, described
in [`api/proto/public/README.md`](../api/proto/public/README.md#modeling-runs).

- **The job** checks each upload's size and SHA-256 and copies it to its
  permanent key. Then it checks the contents against the format's rules and the
  dataset's files (`internal/modelingruns`), never the live tables. It reads
  Parquet files from the bucket by range, one column at a time
  (`mise run perf:runs`).
- **Recording.** The run, its model groups and its files' catalog rows are
  written in one transaction at the end, so a run is complete or absent. A
  failed check leaves its copies in the bucket, and no row names them.
- **One per set of uploads.** The transaction locks the uploads' rows. A retry,
  or another operation for the same uploads, returns the run already recorded.
- **job-runner's grants**, besides those for jobs:
  - `USAGE` on the schema `real_property_assessment`;
  - `SELECT` on `modeling_datasets` and `modeling_dataset_files`;
  - `SELECT` and `INSERT` on `modeling_runs`, `modeling_run_model_groups` and
    `modeling_run_files`, and `USAGE` on their sequences;
  - `UPDATE` on `modeling_run_files`.
- **The reader's grants:** `USAGE` on `real_property_assessment`, and `SELECT`
  on the three run tables.

## Object storage

Files too large for the API or for rows (certified rolls, modeling runs,
exports) are kept in buckets. `internal/objectstore` is the only code that
talks to them. Clients upload and download directly to the store through
short-lived signed URLs. A service never streams a client's file through
itself, and clients never get store credentials. The design is in
`docs/archive/object-storage/spec.md`.

**Purposes.** A purpose is one kind of object a module stores, with one
policy: a maximum size (at most 5000 MiB), the content types and checksum
algorithms it accepts, and its catalog table. The module that owns it
declares it in Go and registers it at startup. A service refuses to start
if a registered purpose's bucket URL is missing or can't be opened, and
names every such setting.

| Purpose | Services | Holds |
|---|---|---|
| `real_property_assessment/datasets` | job-runner writes and reads, the reader signs downloads | Modeling dataset files. Written by the job, never uploaded by a client. |
| `real_property_assessment/modeling-runs` | job-runner signs uploads and records them, the reader signs downloads | Modeling run files, uploaded by the tool that made the run. |

**Buckets are opaque and may be shared.** Each purpose has its own bucket
URL setting, and a deployment may point any number of purposes, across
modules, at one bucket. civil-os keeps them apart by a reserved key layout:

| Prefix | Holds |
|---|---|
| `pending/<module>/<purpose>/<upload_id>` | Uploads not yet recorded. One lifecycle rule on `pending/` expires them for every purpose. |
| `<module>/<purpose>/<feature path>/<upload_id>[.<ext>]` | Recorded objects. Immutable, and every key names its upload, so two uploads never share one. |

`pending`, `tmp` and `system` can't be module names. civil-os never lists,
changes or deletes keys outside its own prefixes, so a bucket may hold
other objects too.

**Catalog.** Each feature keeps a catalog table in its module's schema, one
row per upload: a `bigint` identity primary key, `public_id` (the upload
ID), `object_key`, `status` (`pending` or `recorded`, tied to `object_key`
and `recorded_at` by a check constraint), `size_bytes`,
`checksum_algorithm`, `checksum`, `content_type`, `created_at`,
`recorded_at`, `system_updated_at` and `trace_id`. The package runs the
SQL for those columns inside the feature's transaction.

**Uploads.** The client declares the size, content type and one or more
checksums. The server picks the purpose's preferred algorithm among them
(SHA-256 only, today), inserts a pending row, and returns a signed `PUT`,
valid for 15 minutes. Recording streams the object and checks its size
and checksum, copies it to its permanent key, and marks the row recorded
in the feature's transaction. The read and the copy are pinned to the
object's ETag, so the bytes copied are the bytes checked. Recording is safe
to run twice and to resume. Downloads are a signed `GET` for a recorded
row, also valid for 15 minutes.

**Bucket URLs** are `gocloud.dev/blob` URLs with no path:

| Host | URL |
|---|---|
| AWS S3 | `s3://<bucket>?region=<region>&request_checksum_calculation=when_required` |
| S3-compatible | `s3://<bucket>?endpoint=<url>&region=<region>&use_path_style=true&request_checksum_calculation=when_required` |
| Azure Blob | `azblob://<container>`, with the account in `AZURE_STORAGE_ACCOUNT` (or `storage_account=`), and optionally `domain=` and `protocol=` |

`request_checksum_calculation=when_required` is required on S3: without it
the AWS SDK adds a CRC32 checksum to every request, which a presigned URL
can't carry from a browser. Azure URLs must give a production-style host
(`<account>.<domain>`). The SDK signs for the account named by the host's
first label, so the emulator's path-style form (`localemu`, a `localhost`
domain) is refused. Only `s3://` and `azblob://` buckets can be signed.

### Host requirements

What a deployment provides for each bucket. Infrastructure code creates all
of it; civil-os creates nothing.

| | AWS S3 | S3-compatible | Azure Blob |
|---|---|---|---|
| Identity | EKS Pod Identity (or IRSA) for each service that runs a module's storage code. | An access key and secret per service, in a Kubernetes secret, as `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. | AKS workload identity (a managed identity) per service, found by `DefaultAzureCredential`. No account keys. |
| Object grants | `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject` on `<bucket>/pending/<module>/*` and `<bucket>/<module>/*` for each module the service runs (or the whole bucket); `s3:ListBucket` on the bucket, so a missing key reads as not found. | The store's equivalent. | `Storage Blob Data Contributor` on the container, optionally narrowed by an ABAC condition to the module's prefixes. |
| Signing | No extra grant: the URL acts as the signing identity. | Signed with the access key. | `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey` on the account (in `Storage Blob Delegator`), for user delegation SAS. |
| Pending expiry | Lifecycle rule: prefix `pending/`, expire after 7 days. | The store's lifecycle or TTL on `pending/`, if any; otherwise the deployment clears it until the cleanup job exists. | Lifecycle management rule: `prefixMatch` `<container>/pending/`, delete 7 days after creation. |
| Unfinished multipart | Lifecycle rule: abort incomplete multipart uploads after 7 days. job-runner writes large files in parts, and one it stops while writing leaves them. | The equivalent, if supported. | None needed. |
| Encryption | On by default (SSE-S3). With SSE-KMS, the identity also needs `kms:GenerateDataKey` and `kms:Decrypt` on the key. Block SSE-C. | The store's at-rest encryption, if any. | On by default. A customer-managed key is set on the account and needs nothing from the service. |
| CORS | `PUT` and `GET` from the gateway's allowed origins. Allow header `Content-Type`. Expose `ETag`. | The same, where supported. | `PUT` and `GET` from the gateway's allowed origins. Allow headers `Content-Type`, `x-ms-blob-type` and `x-ms-version`. Expose `ETag`. |
| Public access | Blocked. | Off. | Off. |

**A purpose that isn't uploaded to needs less.** For
`real_property_assessment/datasets`, on
`<bucket>/real_property_assessment/datasets/*`:

- job-runner writes, and reads to check modeling runs: `s3:PutObject`,
  `s3:AbortMultipartUpload` and `s3:GetObject` on S3;
  `Storage Blob Data Contributor` on Azure.
- the reader signs downloads: `s3:GetObject` on S3; `Storage Blob Data
  Reader` and `generateUserDelegationKey` on Azure.

**For `real_property_assessment/modeling-runs`:**

- job-runner: get, put and delete on
  `<bucket>/pending/real_property_assessment/modeling-runs/*`, and get and put
  on `<bucket>/real_property_assessment/modeling-runs/*`. It signs uploads, so on
  Azure it also needs `generateUserDelegationKey`.
- the reader: get on `<bucket>/real_property_assessment/modeling-runs/*`, as for
  datasets.

On S3 the signed URL binds the content type and length as signed headers,
and the SHA-256 checksum in its query string, so the store refuses a
mismatched upload. Clients send only `Content-Type`. Allowing
`x-amz-checksum-*` headers in CORS does no harm, but no client needs them.
A SAS on Azure can't bind the size or checksum, so recording's own check is
the only one there. The gateway allows any origin today, so the bucket
rule is `*` until the gateway's origins become configurable. A signed URL
is the credential, so an open origin lets no one upload without one.

In compose, SeaweedFS serves the `civil-os-dev` bucket at
`http://s3.localhost:8333`, and feature purposes point their URLs at it.

## Request log

The gateway logs one JSON line per request on stdout, at `INFO`, with `msg` set to
`request`, after the response finishes. Health checks (`/readyz`,
`/livez` and `grpc.health.v1.Health`) aren't logged. The keys follow OpenTelemetry's semantic
conventions where one exists:

| Key | Value |
|---|---|
| `trace_id`, `span_id` | From a well-formed W3C `traceparent` header. Left out otherwise. |
| `user.id`, `user.email` | The caller's `sub` and email, once authenticated. |
| `http.request.method` | `GET`, `POST`, `OPTIONS`, … |
| `url.path` | The path only, never the query string. |
| `rpc.system`, `rpc.service`, `rpc.method` | `connect_rpc` and the RPC's service and method, for a request routed to an RPC. Left out for tiles and unknown paths. |
| `http.response.status_code` | The HTTP status sent. For gRPC and streaming, the RPC's own status travels in a trailer and isn't logged. |
| `duration_ms` | From receiving the request to finishing the response. |
| `authz.decision` | `allow` or `deny`. Left out when no policy was evaluated: a 401, an unknown path, or a public endpoint. |
| `authz.rule` | The policy's `rule`, if it set one. |
| `authz.policy_revision` | The revision of the policy that decided. |

**Never logged:** the `Authorization` header or any token, other headers, request or
response bodies, and query strings. Tests enforce the token rule.

The lines are `slog` JSON, not the OpenTelemetry log data model, so a collector maps
them. For example, with the OpenTelemetry Collector's `filelog` receiver on a
Kubernetes node:

```yaml
receivers:
  filelog:
    include: [/var/log/pods/*/civil-os-gateway/*.log]
    operators:
      - type: container                  # strip the container runtime's framing
      - type: json_parser                # slog's JSON into attributes
        parse_to: attributes
        timestamp:
          parse_from: attributes.time
          layout_type: gotime
          layout: "2006-01-02T15:04:05.999999999Z07:00"
        severity:
          parse_from: attributes.level
      - type: trace_parser
        trace_id:
          parse_from: attributes.trace_id
        span_id:
          parse_from: attributes.span_id
      - type: move
        from: attributes.msg
        to: body
```

## Health checks

Every Go service answers two checks on its own port, with no authentication:

| | `GET /readyz` | `GET /livez` |
|---|---|---|
| **Means** | This service can do its job now. | This process is running and answering HTTP. |
| **Use it to** | Decide whether to send it traffic. | Decide whether to restart it. |
| **200** | `{"status":"OK"}` | `{"status":"OK"}` |
| **503** | `{"status":"UNAVAILABLE"}` | Never sent: a stuck process doesn't answer. |

**Never restart a service on `/readyz`.** It fails while the database is down,
and a restart doesn't bring the database back.

| Service | `/readyz` is 200 when |
|---|---|
| gateway | It's answering. It doesn't check the services behind it: when one is down, the gateway still answers, with `Unavailable`. |
| database-reader, database-writer | The database answers a ping. |
| job-runner | It has started, isn't shutting down, and the database answers a ping. |
| tile-server | It has neither. Martin's `GET /tiles/health` is a fixed 200 that doesn't check the database, so it suits both uses, but never shows an outage. |

- **The ping has 2 seconds**, so a check that allows more than that always gets
  an answer. It runs for each request, and nothing is cached.
- **It has its own connection**, one for each process, outside the pool that
  serves requests. A busy service isn't a broken one.
- **Object storage isn't checked.** Losing it only affects modeling datasets and
  runs.
- **`grpc.health.v1.Health`** gives the same answer as `/readyz`.
- A service logs `not ready`, with the error, when its answer changes, and
  `ready again` when it recovers. The checks themselves aren't logged.

`internal/health` holds the code.

## Authorization

The gateway is the only place civil-os authorizes requests. After authentication,
it evaluates an [OPA](https://www.openpolicyagent.org/) policy, embedded in the
gateway through OPA's Go library, for every authenticated RPC and tile request:

```
request ─► request log ─► CORS ─► authentication ─► authorization ─► handler or tile proxy
```

- **RPCs** are authorized by a Connect interceptor that runs before request
  validation, so a denied caller learns nothing from validation errors. A deny is
  `permission_denied` in every protocol (Connect, gRPC, gRPC-Web), with the message
  `not allowed`. A path that isn't a known RPC is a 404, and no policy is evaluated.
- **Tiles and TileJSON** under `/tiles/` are authorized by middleware. A deny is HTTP
  403 `not allowed`.
- **Not authorized:** `InstanceService` (public, so clients can find the issuer before
  signing in) and the [health checks](#health-checks).

### Input and output

The gateway evaluates `data.civil_os.authz` with this input:

```json
{
  "caller": {
    "sub": "…",
    "email": "…",
    "email_verified": true,
    "preferred_username": "…",
    "groups": ["…"],
    "roles": ["…"],
    "entitlements": ["…"],
    "client_id": "…",
    "scopes": ["…"],
    "claims": {"name": "…"}
  },
  "request": {
    "kind": "rpc",
    "service": "civil.public.parcels.v1.ParcelsService",
    "method": "GetParcel",
    "http_method": "POST",
    "path": "/civil.public.parcels.v1.ParcelsService/GetParcel"
  }
}
```

For a tile, `request` is `{"kind": "tiles", "source": "get_parcel_tiles",
"http_method": "GET", "path": "/tiles/get_parcel_tiles/14/4512/6780"}`, where `source`
is the first path segment after `/tiles/`. `caller` is always present today, but
policies must not rely on that: a later version may leave it out for anonymous callers.
`groups` is an empty array when the token has none.

The caller comes from the access token:

| Field | From the token | When missing |
|---|---|---|
| `sub`, `email`, `email_verified`, `preferred_username` | The claims of the same name | `""` or `false` (`sub` is always there: a token without one is refused) |
| `groups` | `groups` | `[]` |
| `roles`, `entitlements` | RFC 9068's claims: an array of strings, or one string as a one-item array | `[]` |
| `client_id` | `azp`, or `client_id` if there's no `azp` | `""` |
| `scopes` | `scope`, split on spaces (an array `scope` is taken as it is) | `[]` |
| `claims` | Every other claim, as the token has it | `{}` |

`claims` leaves out the claims above (including `scope`, `azp` and
`client_id`) and the protocol claims, which are about the token rather than
the caller: `iss`, `aud`, `exp`, `nbf`, `iat`, `jti`, `nonce`, `auth_time`,
`at_hash`, `c_hash`, `acr`, `amr`, `sid`, `act`, `may_act` and `cnf`. Other
standard profile claims, such as `name`, are in `claims`
(`input.caller.claims.name`). Only the named fields have fixed types: a value
in `claims` is whatever the issuer sent. If `roles` or `entitlements` has an
entry that isn't a string (SCIM allows objects), the named field is `[]` and
the claim is in `claims` as sent.

The gateway reads two fields:

| Field | Type | Meaning |
|---|---|---|
| `allow` | boolean, required | Only `true` allows. A missing or non-boolean `allow`, or an evaluation error, denies and is logged at `ERROR`. |
| `rule` | string, optional | A short name for the rule that decided, logged as `authz.rule`. |

### The default policy

`services/gateway/policy/` is embedded in the gateway and used when
`CIVIL_OS_GATEWAY_POLICY_DIR` is unset. It allows any authenticated caller to do
anything, except call an admin service, which needs the `civil-os-admins` group
(`admin.rego`). The set of admin services is empty today. `mise run test:policy` runs
its `opa test` cases.

### A deployment's policy

Set `CIVIL_OS_GATEWAY_POLICY_DIR` to a directory of `.rego` files, for example a
mounted ConfigMap. The directory **replaces** the default policy, so it must declare
`package civil_os.authz` and define `allow` itself. `*_test.rego` files and hidden
files are ignored, so a deployment can keep its tests beside its policy and run them
with `opa test <dir>`, using the same OPA version as the gateway (`mise.toml`).

- **Startup:** a missing or empty directory, a parse or compile error, or no file
  declaring `package civil_os.authz` stops the gateway, with the file and the error.
- **Revision:** each loaded policy is identified by the first 12 hex characters of a
  SHA-256 over its sorted file names and contents (`embedded-<hash>` for the default),
  logged at load and on every request.
- **Reloading:** the gateway watches the directory and reloads it about a second after
  the last change, including a ConfigMap's symlink swap. A policy that loads replaces
  the old one atomically (`policy loaded`, `INFO`, with both revisions). One that
  doesn't is rejected (`policy rejected`, `ERROR`), and the last good policy keeps
  deciding.

## Load balancing

The gateway calls the reader and writer with Go's default HTTP client, using
the Connect protocol over plain HTTP/1.1 to the configured host name. It reuses
keep-alive connections: it opens more under concurrent load and keeps up to two
idle connections per host.

Kubernetes `ClusterIP` Services, and Istio ambient's ztunnel, balance
**connections, not requests**. Each gateway pod's traffic therefore goes to
whichever backend replicas its pooled connections happen to reach. Load spreads
across replicas only roughly, and new replicas get little traffic until
connections are reopened.

If that matters, run more gateway replicas, or add a request-level (L7)
balancer between the gateway and the backends, such as an Istio waypoint proxy.

## Releases

Two independent streams, both cut by
[release-please](https://github.com/googleapis/release-please) from
conventional commits on `main`:

| Stream | Path | Tag | Publishes |
|---|---|---|---|
| App | everything | `vX.Y.Z` | the four images at `ghcr.io/civil-labs/civil-os/<service>:vX.Y.Z`, promoted from the `main` build of the tagged commit (same digest as its `:sha-<short>`, nothing rebuilt), and the ConfigMap `civil-os-db-migrations-vX-Y-Z`, both as `migrations-configmap.yaml` on the GitHub Release and as the OCI artifact `ghcr.io/civil-labs/civil-os/db-migrations:vX.Y.Z` (a `manifests/` directory, for Argo CD's OCI sources) |
| Public API | `api/proto/public` | `public-api-vX.Y.Z` | `@civil-labs/civil-os-api` on npm with provenance, and `openapi.yaml` on the GitHub Release |

How versions move:

- **One change, two streams.** A change to a public proto touches both paths, so
  it releases both streams.
- **Before 1.0,** a breaking change bumps the minor version and a `feat` bumps
  the patch.
- **Every merge to `main`** builds and pushes `:sha-<short>` images, the only
  image builds. No `latest` tag is published.
- **A release promotes, not rebuilds.** The `vX.Y.Z` tag is added to the
  `main` image of the tagged commit, so the release is the tested image and
  its build provenance applies (`gh attestation verify
  oci://ghcr.io/civil-labs/civil-os/<service>:vX.Y.Z --repo civil-labs/civil-os`).
  Its `org.opencontainers.image.version` label reads `sha-<short>`; the
  release version is the tag, and `org.opencontainers.image.revision` has the
  full commit ([`archive/image-promotion/spec.md`](archive/image-promotion/spec.md)).

Cluster rollout (Helm values, applying migrations) happens outside this
repository.

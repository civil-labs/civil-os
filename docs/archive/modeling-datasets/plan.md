# Plan: modeling datasets

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `f71b5fd`, #236, and corrected with this plan), from [`intent.md`](intent.md) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-22 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in four PRs (PR 1–PR 4 below). Each
  is branched from `main` **after the previous one has merged**, never from
  another PR's branch. The agent never pushes to `main`. The owner merges
  each PR.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds (`go build ./...`) and passes `mise run check`. A proto
  change, its regenerated code and every handler it needs are one commit.
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit. If the departure changes the
  spec, the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks are run locally, and
  their output goes in the PR description.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`.
- **The schema changes in HCL only.** The owner reviews the HCL and
  generates the migration, following
  `.claude/skills/atlas-migrations/SKILL.md`. The agent never runs Atlas or
  writes in `database/migrations`.
- **Synthetic data only.**

## Environment

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. The default compose project holds
data the owner keeps, so it is never taken down. If it is running, it holds
the ports, and the agent asks the owner before stopping it.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/modeling-dataset-tables` | `feat: modeling dataset tables` | Go module minor, migration |
| 2 | `feat/modeling-dataset-exporter` | `feat: modeling dataset exporter` | Go module minor |
| 3 | `feat/modeling-datasets-api` | `feat: modeling datasets API` | public-api minor and Go module, new required settings |
| 4 | `docs/archive-modeling-datasets` | `docs: archive the modeling datasets docs` | none |

PR 1 is the schema alone, for the owner's Atlas review. PR 2 is the
exporter as a package that nothing calls yet, tested against PostGIS and
SeaweedFS. PR 3 makes it a job with an API. PR 4 moves the docs.

## Owner decisions

Both are written into the spec as recommended. Merging this plan accepts
them.

1. **One dataset per operation.** As first specified, a retry after
   job-runner stops between recording a dataset and finishing its operation
   would record and list a second dataset. A unique `operation_id` column
   on `modeling_datasets` prevents it.
2. **The memory test runs locally, not in CI**, as the address search
   performance check does. The spec had listed it with the integration
   tests, which CI runs.

## Findings from planning

Checked against the code on `main` at `131af3d`.

1. **The reader's settings prefix is `CIVIL_OS_READER_`**, not
   `CIVIL_OS_DATABASE_READER_`. The spec is corrected.
2. **Postgres refuses `CREATE TEMP TABLE` in a read-only transaction.**
   Tested on `postgis/postgis:18-3.6`: a `REPEATABLE READ` transaction can
   create temporary tables `ON COMMIT DROP`, run
   `SET TRANSACTION READ ONLY`, then fill and `ANALYZE` them, while writes
   to real tables are refused. One transaction leaves nothing behind on the
   pooled connection. The spec is corrected.
3. **`objectstore` refuses the module name.** Its pattern is
   `[a-z][a-z0-9-]*`, with no underscore, so `real_property_assessment`
   can't be registered. Step 3.1 allows `_`. `Register` already refuses two
   purposes whose settings would collide, which covers `a-b` and `a_b`.
4. **`Store.Write` doesn't check the purpose's maximum size.** The exporter
   counts bytes and stops at the limit itself.
5. **An export holds a database connection for its whole run**, and lease
   renewals need one too. job-runner uses pgx's default pool size, which
   more workers could use up, losing leases. Step 3.1 sizes the pool from
   the worker counts.
6. **job-runner's pool runs queries in `Exec` mode**, which returns results
   as text. The exporter asks for binary results per query, so WKB isn't
   sent as hex. pgx v5.9.1 ignores that request in `Exec` mode, so those
   queries also name `DescribeExec` mode (found in step 2.3).
7. **The fixtures can't show level memory**, since they don't fill one
   65,536-row batch. The memory test compares two generated counties. The
   spec is corrected.
8. **The gateway's `operationResponses` table is empty.** This is its first
   entry.
9. **SeaweedFS's local identities** are the gateway's (read-only) and the
   setup one. job-runner and the reader need their own (step 3.3).

## Reading the spec

Where the spec leaves room, this plan reads it as follows:

- A sale is left out when it has parcels or improvements and all of them
  are voided. One with no property recorded stays, with no `sale_parcels`
  or `sale_improvements` rows.
- An improvement that has only ever been on voided parcels is left out like
  a voided one, as reads hide it. It counts as voided for the rule above.
- A file's key to a lookup with legal time (`address_id`,
  `improvement_condition_id`, `improvement_quality_id`) is null when that
  record is voided, or has no version by `legal_as_of`, so every key
  resolves.
- `valid_from` is null when a version has no start, as `valid_to` is when it
  has no end.
- `properties` that aren't a JSON object have no keys. A key whose values
  are all null is a `string` column. A number too large for a double fails
  the job (`FAILED_PRECONDITION`, naming the key).
- The schema allows an improvement on one parcel at a time today. The files
  don't depend on that, and the test for two parcels drops the constraint.
- `parcel_improvements` holds only links whose parcel and improvement are
  both in the dataset, so every key in it resolves.
- `numeric(5,4)` columns are `decimal(5,4)`. `transferred_share`, a sum, is
  `decimal(9,4)`. Integers are `int32`, and other numbers `double`.
- `parcel_geometry`'s metadata names EPSG:4326 in full. Left out, GeoParquet
  defaults to OGC:CRS84, which geopandas reports as a different CRS.

## PR 1: tables (`feat/modeling-dataset-tables`)

**1.1 Schema** (`feat: modeling dataset tables`), in
`database/schema/schema.pg.hcl`:

- `schema "real_property_assessment"`;
- `modeling_datasets`, with the spec's columns, unique `public_id` and
  `operation_id`, the `sales_since`, `transfer_code_ids` and
  `schema_version` checks, and an index on
  `(created_at, modeling_dataset_id)`, newest first, for the list;
- `modeling_dataset_files`, with the catalog columns of the object storage
  spec, its foreign key, uniqueness of `(modeling_dataset_id, name)` and of
  `object_key`, and the check tying `status` to `object_key` and
  `recorded_at`;
- a `BEFORE UPDATE` trigger on each calling `core.touch_system_updated_at`,
  which `TestSystemUpdatedAtTriggers` requires.

`mise run check`, then the agent stops for the owner's review. The owner
runs `mise run db:diff` and `mise run db:validate`, and the agent reviews
the migration against the HCL before it is committed.

**1.2 Tests** (`test: modeling dataset constraints`):
`database/modeling_datasets_integration_test.go`. Each check refuses a row
that breaks it; duplicate operation IDs, and duplicate file names in one
dataset, are refused; an update sets `system_updated_at`.

**Checks:** `mise run check`; `mise run test:integration`.

## PR 2: exporter (`feat/modeling-dataset-exporter`)

All in a new `internal/datasetexport`. It knows nothing of jobs or buckets:
the caller gives it a connection and a function that stores one file, so
roll exports can reuse it.

**2.1 File definitions** (`feat: modeling dataset file schema`): adds
`github.com/apache/arrow-go/v18` (v18.9.0). One Go table defines every file
of schema `"1.0"`: its name, format, and columns with their types and
nullability. The queries, Arrow schemas and manifest all come from it. Also
the properties typing and the manifest, with the spec's unit tests for
both.

**2.2 Parquet writer** (`feat: streaming parquet writer`):

- Rows stream from pgx into Arrow batches, each written as a row group,
  with zstd. A batch ends at 65,536 rows or 64 MiB, whichever comes first,
  so detailed polygons can't make a huge one.
- Output goes through SHA-256 and a byte count to an `io.Pipe` that the
  store function reads. An error on either side stops both, and the first
  one is returned.
- Past the size limit, `FAILED_PRECONDITION` naming the file.
- The GeoParquet 1.1 `geo` metadata, with the bounding box gathered while
  streaming and added before the file closes.
- Unit tests: a round trip of every column type, both batch limits, the
  size limit, and an error from each side.

**2.3 The export** (`feat: modeling dataset exporter`):

- The snapshot of finding 2, with `read_at` from its `now()`.
- Temporary tables, in order: the improvements to hide; the sales; the
  dataset's parcels; (parcel, date) points, one for `legal_as_of` and one
  per sale; the improvements and their points the same way; the attribute
  versions of both, which the properties and lookups are found from; and the
  version of each address, condition and quality they refer to.
- A file of versions selects the rows whose `legal_valid_range` contains
  any of the record's points, with `EXISTS`, so each is written once.
- Every query hides voided records. PostGIS functions are called with their
  schema (`extensions.ST_AsBinary`).
- Files are written in turn, then the lookups they refer to, then the
  manifest. Progress is reported per file.
- Integration tests on PostGIS and SeaweedFS: every file-content and
  versions case in the spec's list. Each test adds the rows it needs to its
  own database, leaving the shared fixtures alone.

**2.4 Memory test** (`test: modeling dataset memory check`): build tag
`perf`, `mise run perf:datasets`. It generates counties of 100,000 and
250,000 parcels and exports each. Peak heap must stay under **512 MiB**. It
logs sizes and times, which go in the spec's
[Size and time](spec.md#size-and-time) section in the same commit.

The first plan also held the larger county's peak to 1.25 times the
smaller's. Repeated runs gave 1.0 to 1.6: the smaller county never fills the
batches and upload buffers, so the two differ though neither grows without
bound. So the counties, each exported twice, are held to 1.5 times, and
generated files of 500,000 and 2,000,000 polygons, which fill every buffer,
to 1.25 times.

**Checks:** `mise run check`; `mise run test:integration`;
`mise run perf:datasets`.

## PR 3: API (`feat/modeling-datasets-api`)

**3.1 Groundwork** (`feat: underscores in object storage module names`):
finding 3, with its tests; and finding 5, a pool of at least one connection
per worker plus four for renewals, the scheduler and RPCs, with a unit
test.

**3.2 Protos, job and handlers** (`feat: modeling datasets API`), one
commit:

- `civil.public.modeling.v1`, as the spec gives it, with the three reads
  marked idempotent so Connect accepts GET; and `civil.mesh.modeling.v1`
  with `ModelingDatasetsReadService` and `ModelingDatasetsJobService`. Then
  `mise run generate`. A request takes at most 1,000 transfer codes. The
  mesh has its own copy of the storage messages it carries
  (`civil.mesh.storage.v1`), as it does of `PageInfo`.
- The purpose, declared once in a package that job-runner and the reader
  both register it from (`internal/modelingdatasets`), with the file names'
  enum mapping and the dataset reads. Both open their buckets at startup, and refuse to
  start without the setting.
- job-runner: the kind `real_property_assessment.modeling_dataset` (3
  attempts, 4 hours), its request the mesh create request with
  `legal_as_of` resolved. It looks for its operation's dataset first, then
  exports, then inserts the dataset and file rows in one transaction.
  `CreateModelingDataset` checks the request as the spec says, removes
  duplicate transfer codes, then queues it. An empty code list is stored as
  null.
- Reader: get, list and download URLs. The list's cursor holds the last
  dataset's public ID, as for operations. Downloads go through
  `Store.IssueDownload`.
- Gateway: routing, `Unavailable` without job-runner's host, `traceparent`
  forwarded on create, and the `ModelingDataset` entry in
  `operationResponses`.
- Tests: request validation; the enum and the exporter's file names map
  both ways; the job end to end through a `Runner`, including a failed
  attempt retried, a retry after recording, and a correction made after the
  export; list pages; every `INVALID_ARGUMENT` of the download RPC; and the
  gateway's response mapping. `publicServices` gains the new service, so
  `TestPublicRPCs` covers it.

**3.3 Compose and e2e** (`test: modeling datasets through the gateway`):

- `dev/seaweedfs/s3.json` gains an identity for job-runner that can write
  to `civil-os-dev`, and one for the reader that can only read it. Both
  services get the bucket setting, credentials, and a dependency on
  `seaweedfs-init`.
- The e2e test creates a dataset, polls its operation, finds it in the
  list, downloads every file and checks each checksum. It then runs a
  Python script that reads every file with pandas and geopandas and matches
  the manifest's row counts. The script pins its packages inline and runs
  with `uv`, pinned in `mise.toml`.

**3.4 Docs** (`docs: modeling datasets`): everything in the spec's Docs
section, and `docs/architecture.md`'s example setting and its "No purpose
exists yet" note.
A unit test holds the README's columns to the exporter's schema, and an
integration test runs the job as a role with only the documented grants.

**Checks:** `mise run check`; `buf format --diff --exit-code` in `api/`;
generated-code freshness; `buf breaking`; `mise run test:integration`; e2e
in its own compose project.

**PR description**, for the owner to apply before upgrading a deployment:

- the two required bucket settings, without which job-runner and the reader
  don't start, and each one's bucket permissions;
- job-runner's grants: the spec's, `TEMPORARY` on the database, `USAGE` on
  `core`, `geo` and `extensions`, and `SELECT` on `geo.parcel_geometry` and
  these `core` tables:
  - `parcels`, `parcel_attributes`, `parcel_neighborhoods`,
    `parcel_improvements`;
  - `improvements`, `improvement_attributes`, `improvement_types`,
    `improvement_conditions`, `improvement_condition_attributes`,
    `improvement_qualities`, `improvement_quality_attributes`;
  - `land_uses`, `land_use_types`, `neighborhoods`,
    `neighborhood_definitions`;
  - `addresses`, `address_attributes`, `countries`,
    `administrative_areas`;
  - `real_property_transfers`, `real_property_transfer_party_parcels`,
    `real_property_transfer_party_improvements`,
    `real_property_transfer_code_assignments`,
    `real_property_transfer_codes`, `real_property_transfer_code_types`;
  - `valuations`, `parcel_valuations`, `improvement_valuations`;
- the reader's grants, as in the spec.

**After release, before wider rollout:** the release goes to one environment
first, where part 1 of the owner's manual AWS check (object storage spec,
acceptance criterion 9) must pass before any other environment gets it.

## PR 4: archive (`docs/archive-modeling-datasets`)

**4.1** (`docs: archive the modeling datasets docs`): move
`docs/modeling-datasets/` to `docs/archive/modeling-datasets/`, and fix
every link to it.

## Acceptance criteria → steps

| Spec criterion | Where |
|---|---|
| 1. A queued job's dataset reads back with pandas and geopandas | 3.2, 3.3 |
| 2. Sale-time characteristics by key and date, each version once | 2.3 |
| 3. Later corrections change none of a dataset's files | 3.2 |
| 4. Memory stays flat | 2.4 |
| 5. The reads work through the gateway, and URLs expire | 3.2, 3.3 |
| 6. The public README documents schema version `"1.0"` | 3.4 |
| 7. `buf breaking` passes, release is `feat:` | 3.2 |

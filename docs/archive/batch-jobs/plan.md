# Plan: a batch job service

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `8bce5a0`, #224), from [`intent.md`](intent.md) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-16 |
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
  their output goes in the PR description before the PR is reported as
  done.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`.
- **The schema changes in HCL only.** The agent edits
  `database/schema/schema.pg.hcl`, and the owner reviews it and generates
  the migration, following `.claude/skills/atlas-migrations/SKILL.md`. The
  agent never runs Atlas or writes in `database/migrations`.
- **Synthetic data only.** Test kinds and modules get made-up names
  (`testmod.echo`, say), registered only in test code.

## Environment

Docker is reachable from the session, so `mise run test:integration` and
the e2e tests run locally.

The e2e tests run in their own compose project:
`docker compose -p civil-os-e2e up --build --wait`, the tests, then
`docker compose -p civil-os-e2e down -v`. The default compose project holds
data the owner keeps, so it is never taken down. If it is running, it holds
the ports, and the agent asks the owner before stopping it. Before running
the e2e tests, check that nothing else holds port 8080.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/jobs-schema` | `feat: jobs schema and operations table` | Go module minor, migration |
| 2 | `feat/job-runner` | `feat: job-runner service with operation retention` | Go module minor, new image |
| 3 | `feat/operations-api` | `feat: operations API` | public-api minor and Go module |
| 4 | `docs/archive-batch-jobs` | `docs: archive the batch jobs docs` | none |

PR 1 is the `jobs` schema alone, so the owner can review and generate its
migration without the machinery in the same diff. PR 2 adds the queue
machinery in `internal/jobs`, the `job-runner` service, its image and its
compose service; it runs retention, but nothing outside can see operations
yet. PR 3 adds the public and mesh APIs, the gateway routing, the e2e test
and the docs. PR 4 moves the docs to the archive.

Nothing is breaking: the schema, the service and the API are all new.

## Owner decisions

None open. The spec merged on 2026-12-16 as written. The owner split the
schema into its own PR on 2026-12-16.

## Findings from planning

These were checked against the code on `main` at `8bce5a0`.

1. **Compose runs every service as `postgres`**, so no grants are needed
   locally. PR 1's description lists the reader's grants and PR 2's lists
   job-runner's (spec, Database grants), for the owner to apply elsewhere.
   Nothing here touches the deployment repos, and the Helm chart's
   job-runner deployment follows in the chart repo.
2. **`traceIDFromTraceparent` is in the writer's `package main`**
   (`services/database-writer/parcels.go`). job-runner needs the same
   parsing, so step 2.1 moves it to a new `internal/tracectx` package, and
   the writer calls it from there. Behaviour is unchanged.
3. **No module registers anything yet.** `objectstore.Registry` is the
   pattern (`Register` validates and refuses duplicates), but no purpose is
   registered in a build. job-runner's modules are the modules of its
   registered kinds: today only `core`. `CIVIL_OS_JOB_RUNNER_<MODULE>_WORKERS`
   is read for each of them, so today `CIVIL_OS_JOB_RUNNER_CORE_WORKERS`.
4. **Timings in tests.** The spec's lease (60 s), renewal (20 s), reaper
   (15 s), idle poll (2 s) and scheduler tick (10 s) are fixed in
   production, not settings. The runner takes them as options so the
   integration tests can shorten them to milliseconds; `services/job-runner`
   always passes the spec's values.
5. **Images.** `.github/workflows/images.yml` lists the services in two
   matrices, `build` and `promote`. Step 2.5 adds `job-runner` to both.
6. **The gateway wires an optional backend** as it does the writer: a
   config field (`DBWriterHost`), a client created only when it's set, and
   `Unavailable` from the handler when it's nil. `CIVIL_OS_GATEWAY_JOB_RUNNER_HOST`
   follows the same shape in PR 3, and the job-runner forward copies the
   writer's `traceparent` forwarding (`services/gateway/addresses.go`).
7. **`TestMeshServiceNames`** (`services/gateway/handlers_test.go`) maps
   each mesh service back to a public one by stripping `ReadService` or
   `WriteService`. PR 3 adds `JobService` to the suffixes it strips.
8. **`system_updated_at` needs a trigger.** `TestSystemUpdatedAtTriggers`
   (`database/migrations_integration_test.go`) fails for any table with the
   column and no `BEFORE UPDATE` row trigger calling
   `core.touch_system_updated_at` (or a history function). Operations have
   no history twin, so step 1.1 adds a `touch_operations_system_updated_at`
   trigger calling the `core` function.

## PR 1: jobs schema (`feat/jobs-schema`)

**1.1 Schema** (`feat: jobs schema and operations table`):

- `database/schema/schema.pg.hcl`: `schema "jobs"`, with a comment saying
  why it isn't `core` (spec, Decisions: Schema), and `jobs.operations` with
  every column, check constraint and index of the spec's operations table:
  - `state` in the five values;
  - `ended_at` set exactly when the state is final;
  - `response` set only when `succeeded`, `error` only when `failed` or
    `cancelled`;
  - `lease_owner` and `lease_expires_at` set exactly when `running`;
  - the six indexes, two of them unique and partial;
  - the `system_updated_at` trigger of finding 8.
- `mise run check`. Then the agent stops and gives the owner the HCL to
  review. Once the owner approves, they run `mise run db:diff` and
  `mise run db:validate`, and the agent reviews the generated migration
  against the HCL before it goes in the commit.

**1.2 Tests** (`test: jobs operations constraints`): a new
`database/jobs_integration_test.go`, against the migrated empty database:

- each check constraint refuses a row that breaks it, with SQLSTATE
  `23514`;
- a second `running` row with the same `concurrency_key`, and a second
  live periodic row of one kind, are refused with `23505`; a finished one
  is not;
- `public_id` defaults to a v4 UUID;
- an update sets `system_updated_at`.

`database/neighborhoods_migration_integration_test.go` required the
neighborhood change's two migrations to be the last. It now takes the
first two from that change on, so later migrations, this one first, don't
break it.

**Checks:** `mise run check`; `mise run test:integration`, including
`TestMigrationsApplyToEmptyDatabase` and `TestSystemUpdatedAtTriggers`.

**PR description:** the reader's grants (`USAGE` on `jobs`, `SELECT` on
`jobs.operations`), needed from PR 3 on.

## PR 2: job-runner (`feat/job-runner`)

**2.1 Trace IDs** (`refactor: share traceparent parsing`): finding 2.

**2.2 Kinds** (`feat: job kinds and error classification`), in a new
`internal/jobs`:

- `Kind`: module, name, request and response types, `Run`, `MaxAttempts`
  (default 5), `Timeout` (default 1 h), `ConcurrencyKey`, `Interval`, as
  the spec's Job kinds table says. `Run` gets a `Job` with the request,
  attempt, trace ID, pool and `Progress(done, total)`.
- `Registry.Register` refuses a bad name, a duplicate, and a periodic
  kind with a request.
- `jobs.Permanent(err)`, and `classify(err)`: permanent, retryable, or
  `Internal` "job failed" for a non-Connect error, whose text is logged
  with the trace ID.
- `backoff(attempt)`: 10 s × 2^(attempt−1), capped at 10 minutes.
- Unit tests for each.

**2.3 The queue** (`feat: operations queue with leases`), `internal/jobs`:

- `Enqueue`, used by starting RPCs in later specs and by the tests.
- `claim`, for one module: the spec's statement, split into a
  `SELECT … FOR UPDATE SKIP LOCKED` and an `UPDATE` in one transaction,
  with the update under a savepoint. On `23505` from the
  one-running-per-key index, the worker then knows which row clashed: it
  moves that row's `run_after` 5 s on and claims again. A claim also takes
  only the kinds this job-runner has registered (`kind = ANY($kinds)`), so
  during a rolling deploy an older replica leaves a newer kind's jobs
  queued instead of failing them.
- Lease renewal, writing progress in the same statement. A renewal that
  finds the row no longer leased to it, or with `cancel_requested_at`
  set, cancels the job's context.
- Running a claimed attempt: decode the request, call `Run` (a panic
  counts as an error), and classify its result. A timed-out attempt is
  stored as `DeadlineExceeded` and is retryable.
- `finish`, only `WHERE lease_owner = $worker`: succeeded with the
  response, failed with the error, or back to `queued` with the backoff.
- The reaper. An expired lease goes back to `queued` after the backoff;
  on the last attempt it fails with `Unavailable` ("the job's worker
  stopped before it finished"); and with a cancel requested it becomes
  `cancelled`.
- The backoff's base and cap are in the timings of finding 4, so tests
  can shorten them too.
- Integration tests 1–3 of the spec, with test-only kinds.

**2.4 Workers, cancellation and periodic jobs** (`feat: job worker pools and periodic jobs`):

- `Runner`: one pool per module with its worker count, polling when idle
  and claiming again at once after a job. Timings per finding 4.
- `Cancel(ctx, publicID)`: queued → `cancelled` at once; running → sets
  `cancel_requested_at`; final → unchanged. The operation is returned as it
  now is. It's served over the mesh in PR 3. A final operation isn't
  written at all, so its `system_updated_at` doesn't move. An ID that
  isn't a UUID is `InvalidArgument`, and an unknown one `NotFound`.
- Shutdown: stop claiming, wait for the grace, then cancel the jobs'
  contexts and leave their leases to expire.
- The periodic scheduler, with the spec's insert.
- Integration tests 4–7 and 9.

**2.5 Retention and the service** (`feat: job-runner service with operation retention`):

- `core.operation_retention`, in `services/job-runner/retention.go`:
  deletes final operations older than the retention, 1000 at a time, one
  transaction each, reporting progress against a total counted at a fixed
  cutoff when it starts. The batch size is a parameter, so the test uses
  2. Integration test 8, and a second test that runs it through a
  `Runner`.
- `internal/envconfig`: `JobRunner`, and `Duration` and `Count`, which
  refuse zero and negative values, naming the variable.
- `services/job-runner`: `main.go`, `config.go` (every job-runner
  variable of the spec's Configuration table, refusing pre-rename
  `CIVIL_*` variables like the other services), `grpc.health.v1.Health`
  and `GET /health`, serving once the database pings, and a `dockerfile`
  like the writer's. The worker counts of finding 3 are read by
  `LoadWorkers` once the kinds are registered, since the retention kind
  needs the rest of the config first. Config unit tests, including bad,
  zero and negative durations, and `SharedEnv` gains job-runner's
  variables. The writer serves only gRPC health, not `/health` as the
  spec says; job-runner serves both, as the spec asks.
- `compose.yaml`: a `job-runner` service with the writer's database
  settings and `CIVIL_OS_JOB_RUNNER_OPERATION_RETENTION_INTERVAL=5s`, and a
  health check on port 50053. The gateway doesn't depend on it yet.
  Retention then runs at every scheduler check, about every 10 s.
- `images.yml`: finding 5. `README.md`'s image list and `.gitignore`'s
  binaries gain `job-runner` too.
- `docs/architecture.md`: the new variables in the configuration table,
  as `CLAUDE.md` requires when one is added. The rest of the doc changes
  in PR 3.

**Checks:** `mise run check`; `mise run test:integration`; the stack
starts in its own compose project, job-runner reports serving, and its
logs show retention succeeding about every 10 s.

**PR description:** job-runner's grants (spec, Database grants), and that
the chart's deployment follows in the chart repo.

## PR 3: operations API (`feat/operations-api`)

**3.1 Protos and handlers** (`feat: operations API`), one commit:

- `api/proto/public/civil/public/operations/v1`: `OperationsService`,
  `Operation`, `State`, `Progress` and the request and response messages,
  as the spec's Public API section says, with `GetOperation` and
  `ListOperations` marked idempotent so Connect accepts GET.
- `api/proto/mesh/civil/mesh/operations/v1`: `OperationsReadService` (get,
  list) and `OperationsJobService` (cancel), with the mesh response type in
  the `Any`.
- `mise run generate`.
- Reader: `GetOperation` and `ListOperations` over `jobs.operations`, with
  the spec's ordering, filters, `first`/`after` pagination and `PageInfo`.
  The cursor holds the last row's public ID, as `id_cursor.go` does, so the
  internal `operation_id` stays out of the API. The next page looks that
  row's `created_at` and `operation_id` up through the unique `public_id`
  index, then reads on with `(created_at, operation_id) < ($1, $2)` from the
  list indexes. An `after` naming an operation retention has deleted is
  `InvalidArgument`. Integration test 10, including two operations created
  in one transaction falling on either side of a page boundary.
- job-runner: `OperationsJobService.CancelOperation`, calling `Cancel`.
- Gateway: `CIVIL_OS_GATEWAY_JOB_RUNNER_HOST` (finding 6); `GetOperation`
  and `ListOperations` to the reader, `CancelOperation` to job-runner with
  `traceparent` forwarded, `Unavailable` without a host; the mappers, with
  no kind's response mapping yet (retention has none).
  `TestMeshServiceNames` strips `JobService` (finding 7), and
  `TestPublicRPCs` covers the new RPCs. A handler test checks
  `CancelOperation` without a host, and that both reads accept GET.
- `compose.yaml`: the gateway gets the host and depends on job-runner
  being healthy.

As built:

- The enum values are `STATE_QUEUED` and so on, since buf's `STANDARD`
  lint requires the prefix. The `result` oneof declares `error` before
  `response` (numbers unchanged), so the gateway's generic RPC test fills
  the error arm, whose type the test can marshal.
- job-runner now stores a successful job's response as a
  `google.protobuf.Any`, so the reader can return it with its type without
  knowing the kind. No kind has a response yet, so nothing stored changes.
- `jobs.Get`, `jobs.List` and the conversion to the mesh message live in
  `internal/jobs`, shared by the reader and job-runner. `List` builds its
  `WHERE` from only the filters given, so the cursor is an index condition.
- The gateway maps a response through a table keyed by its mesh type,
  empty for now. A response with no mapping is left out and logged, never
  passed through with a mesh type.
- job-runner's gRPC health also answers for `OperationsJobService`.
- The default authorization policy needs no change: it lets any
  authenticated caller call any service that isn't an admin one.

**3.2 e2e** (`test: operations through the gateway`): in
`test/e2e/smoke_test.go`, list operations of kind
`core.operation_retention`, wait up to 30 seconds for one that
`SUCCEEDED`, read it with `GetOperation`, and check that
`CancelOperation` on an unknown ID is `NotFound`.

**3.3 Docs** (`docs: batch jobs`), as the spec's Docs section says:

- `docs/architecture.md`: job-runner in the diagram and service table,
  the `JobService` suffix, the gateway's new variable, and a "Jobs"
  section on operations, retries, cancellation and the grants.
- `CLAUDE.md`: the mesh naming rule gains `JobService`, and the RPC
  placement rule its exception for starting RPCs.
- `api/proto/public/README.md`: `OperationsService`, and how to poll an
  operation, backing off from 1 second to 30.

**Checks:** `mise run check`; `buf format --diff --exit-code` in `api/`;
generated-code freshness; `buf breaking` passes; `mise run test:integration`;
e2e in its own compose project (see [Environment](#environment)).

## PR 4: archive (`docs/archive-batch-jobs`)

**4.1** (`docs: archive the batch jobs docs`): move `docs/batch-jobs/` to
`docs/archive/batch-jobs/`, and fix every link to it, including the
intents that the spec's header lists as users of it.

## Acceptance criteria → steps

| Spec criterion | Where |
|---|---|
| 1. job-runner builds, starts, serves; refuses bad settings | 2.5 |
| 2. `operations.v1`, `buf breaking` passes | 3.1 |
| 3. gateway routing, `Unavailable` without job-runner | 3.1 |
| 4. integration tests | 2.3, 2.4, 2.5, 3.1 |
| 5. retention runs in compose, seen through the gateway | 2.5, 3.2 |
| 6. `JobService` naming, docs | 3.1, 3.3 |
| 7. `jobs` schema in HCL, migration by the owner | 1.1 |

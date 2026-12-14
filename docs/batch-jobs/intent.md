# Intent: a batch job service

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft, written with [`../archive/object-storage/intent.md`](../archive/object-storage/intent.md). Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

Every civil-os call today is short and synchronous: the gateway calls the
database-reader or database-writer and waits. Some planned work takes minutes:

- **Certifying a roll:** read a parquet file of hundreds of thousands of rows,
  check every parcel and improvement public_id, and load the roll in one
  transaction.
- **Registering a modeling run:** check its files' keys and checksums, and
  record the catalog rows.
- **Upkeep:** removing orphaned objects, expired request IDs
  ([`../request-ids/intent.md`](../request-ids/intent.md)), and similar.

A call held open that long runs into proxy and client timeouts, and the work is
lost if a pod restarts partway through. Nothing in the stack runs jobs or
schedules them.

## Proposed outcome

- **A new service** (working name `job-runner`) runs batch jobs. It owns the
  buckets they use ([`../archive/object-storage/intent.md`](../archive/object-storage/intent.md))
  and issues their signed URLs. database-writer stays the home of short
  synchronous writes.
- **A queue in Postgres** that workers claim with `FOR UPDATE SKIP LOCKED`, or
  [River](https://riverqueue.com), so there's no broker to deploy on every host.
- **Long-running operations ([AIP-151](https://google.aip.dev/151)).** An RPC
  that starts a job (e.g. `CertifyRoll`) returns an `Operation`. Clients poll
  `GetOperation` through the gateway, and get the result, or the error and
  validation details, when it's done.
- **Jobs that survive restarts.** A claimed job whose worker dies is picked up
  again, so each job must be safe to run twice, or able to resume.

## Questions for the spec

- **River or a plain table.** River gives retries, scheduling and periodic jobs,
  but adds a dependency and its own migrations. Those would have to fit with Atlas.
- **Mesh naming.** The current rule is that the reader serves `*ReadService` and
  the writer serves `*WriteService`. Is the new service's mesh API
  `OperationsService`, plus a `*JobService` per domain (e.g. `ValuationsJobService`)?
  The rule and `TestMeshServiceNames` need the new case.
- **The public `Operation`:** one `OperationsService` with `GetOperation` (and
  `ListOperations`? `CancelOperation`?), how long operations are kept, and who
  may read one. Probably only its creator and administrators.
- **Progress.** Should an operation report progress (rows checked out of total),
  so Roll Reviewer can show it?
- **Concurrency.** How many workers, and whether some jobs must run one at a
  time (two certifications at once must not race on a roll's timeframe).
- **Periodic jobs** (cleanup) need a schedule. Should this service own it?
- **Database role.** The service needs write access to the tables its jobs
  load. Does it get its own role, or share the writer's?
- **Optional, as the writer is:** without the service, the gateway answers job
  RPCs with `Unavailable`.
- **Compose and e2e:** the service joins the stack, with MinIO, and the smoke
  tests cover one job from start to finish.

## Out of scope

- Moving existing synchronous writes into jobs.
- Running openavmkit models. Modelers run them on their own machines and
  register the results ([`../modeling-runs/intent.md`](../modeling-runs/intent.md)).

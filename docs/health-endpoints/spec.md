# Spec: every service answers `GET /readyz` and `GET /livez`

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2027-01-01 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) (#229) |

Every Go service gets two endpoints on its existing port. `/readyz` says
whether the service can do its job. `/livez` says only that its process is
answering. They replace `/health`. The order of the work goes in `plan.md`, written after this spec
is accepted.

## Problem

See the intent. In short: the services don't agree on how to say they're
healthy, and the reader and writer say they're fine while the database is
down.

## Decisions

| Question | Decision |
|---|---|
| One endpoint or two | **Two.** A stuck process should be restarted. A process whose database is down shouldn't be, since a restart fixes nothing. One endpoint can't tell a deployment which of the two it's looking at. |
| Names | **`/readyz` and `/livez`** (owner, 2027-01-01), the names Kubernetes uses for its own API server. The intent asked for `/health`; this replaces it. |
| The old `/health` | **Removed** from the gateway and job-runner (owner, 2027-01-01). civil-os isn't in production yet, so there's no need to keep it working. |
| How the database is checked | **A ping for each request, on a connection kept for it.** No background task, and nothing cached to go stale. |
| What the gateway checks | **Only itself.** See [The gateway](#the-gateway). |
| Response body | **The gateway's JSON, on every service.** Nothing in this repo reads the body, so callers should use the status code. |
| `grpc_health_probe` | **Removed from the images.** Nothing in this repo runs it, and it's downloaded with no checksum. |
| Configuration | **None added.** |

## The endpoints

| | `GET /readyz` | `GET /livez` |
|---|---|---|
| **Means** | This service can do its job now. | This process is running and answering HTTP. |
| **200** | `{"status":"OK"}` | `{"status":"OK"}` |
| **503** | `{"status":"UNAVAILABLE"}` | Never sent. A stuck process doesn't answer. |
| **Use it to** | Decide whether to send it traffic (readiness). | Decide whether to restart it (liveness). |

What each service checks:

| Service | `/readyz` is 200 when | `/livez` |
|---|---|---|
| gateway | It's answering. | The same. |
| database-reader | Its database answers a ping. | Always 200. |
| database-writer | Its database answers a ping. | Always 200. |
| job-runner | It has started, isn't shutting down, and its database answers a ping. | Always 200, including while it waits for the database at startup. |

- Both are unauthenticated, aren't authorized, and aren't logged. They say
  nothing about why a check failed: the service logs that.
- The body ends in a newline and is `application/json`.
- Other methods than `GET` and `HEAD` get a 405.
- `/health` is a 404 on every Go service.
- **Object storage isn't checked.** The reader and job-runner use it for
  modeling datasets only, and losing it shouldn't take every read offline.

### The database check

- Each request pings the database with a **2 second** limit. So a service
  reports an outage, or a recovery, on the first request after it, within
  2 seconds.
- **The ping has its own connection**, outside the pool that serves queries:
  a second pool with the same settings and a maximum of one connection. On
  the main pool, a ping would wait behind slow queries, and a busy service
  would report itself down and lose its traffic just when it's needed.
- The cost is one more database connection for each reader, writer and
  job-runner process.
- A service logs one line when its database stops answering, with the error,
  and one when it answers again. It doesn't log every failed check.

### The gateway

The gateway's `/readyz` stays a check of the gateway alone. It doesn't ask
the reader, writer, job-runner, tile server or the issuer.

- If it did, a reader outage would take the gateway out of service too.
  Clients would then get a bare 503 from whatever is in front of it, with no
  CORS headers, instead of the API's own `Unavailable`.
- Parts that still work, such as `InstanceService`, would go down with it.
- The reader reports its own health, so the outage is still visible.

For the gateway, "can do its job" means it can take a request and give a
correct answer, including an `Unavailable` one.

### gRPC health

`grpc.health.v1.Health` keeps working, for the same service names as today.
On the reader, writer and job-runner it runs the same check as `/readyz`, so
the two can't disagree: `SERVING` with 200, `NOT_SERVING` with 503.

**This changes what it means on the reader and writer**, where it's always
`SERVING` today. A deployment that uses it to decide on restarts must move to
`/livez`, or a database outage will restart those services over and over. The
release notes say so.

### The tile server

Martin isn't ours to change, so it keeps its own endpoint,
`GET /tiles/health`. It's a fixed 200 that doesn't check the database, so it's
closer to `/livez` in meaning. `docs/architecture.md` says so. It has no
`/readyz` or `/livez`.

## Code

- **`internal/health`**, a new package, holds the check, both HTTP handlers
  and the gRPC checker. The four services use it, and job-runner's own
  `health.go` and the gateway's are removed.
- job-runner keeps waiting for the database before it runs jobs.
- The gateway's request log skips `/readyz` and `/livez`, as it does `/health`
  today.
- The e2e tests wait on the gateway's `/readyz`.

## Compose

- The four Go services' checks become a plain
  `wget -q -O /dev/null http://127.0.0.1:<port>/readyz`.
- The tile server's check stays on `/tiles/health`.

## Images

The reader, writer and job-runner images stop downloading
`grpc_health_probe`. Alpine's `wget`, which compose uses, stays.

## Docs and release notes

- `docs/architecture.md` gets a "Health checks" section: the two tables
  above, the 2 seconds, the gateway's rule, and Martin's endpoints. Its
  request log and authorization sections name `/readyz` and `/livez` in place of
  `/health`.
- The release notes tell deployments four things:
  - `/readyz` and `/livez` are there, and what each is for;
  - `/health` is gone from the gateway and job-runner;
  - gRPC health now fails when the database is down;
  - `grpc_health_probe` is gone from the images.
- The last three can break a deployment, so they're marked as breaking changes.

## Testing

| What | How |
|---|---|
| Both endpoints, each service | Handler tests: status, body, content type, 405 on `POST`. |
| Database down and back | Integration test: stop PostGIS. Within 2 seconds of each request, `/readyz` is 503, gRPC health is `NOT_SERVING`, and `/livez` is still 200. Start it again, and `/readyz` returns to 200 without a restart. Run for the reader, writer and job-runner. |
| A busy pool | Integration test: hold every connection in the main pool. `/readyz` is still 200. |
| job-runner | `/readyz` is 503 and `/livez` 200 before the database first answers, and while it shuts down. |
| Gateway with no backends | `/readyz` and `/livez` are 200. |
| Not logged, not authorized | The gateway's tests for `/health` move to `/readyz` and `/livez`. |
| The old endpoint | `/health` is a 404. |
| Compose | The stack comes up healthy, and `mise run test:e2e` passes. |

## Success criteria

The intent's, with `/readyz` in place of `/health`, and its open time filled in:
with the database stopped, the
reader, writer and job-runner answer non-200 and `NOT_SERVING` **within 2
seconds of being asked**, and recover the same way.

## Not in scope

- The Helm chart and deployments, which set their own probes.
- Public API changes. Neither endpoint is part of the public proto.
- A page or RPC showing every service's health together.
- Martin checking its database.

## Risks

| Risk | Answer |
|---|---|
| With one reader, a short database outage takes it out of service. | Its queries would fail anyway. The gateway answers `Unavailable`, and the reader returns without a restart. |
| `/livez` misses some kinds of stuck. It proves the HTTP server answers, not that every query or job is moving. | Accepted. Anything deeper risks restarting a service that's only slow. |
| A deployment restarts services on gRPC health. | The release notes say to move to `/livez` first. |

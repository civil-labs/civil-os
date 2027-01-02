# Intent: every service answers `GET /health`

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-16 |
| **Status** | Draft, written while building job-runner ([`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md)), at the owner's request. Accepted when merged. **Changed by the spec** ([`spec.md`](spec.md)): the owner chose `/readyz` and `/livez` in place of `/health` on 2027-01-01. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

civil-os's services don't agree on how to say they're healthy:

| Service | `grpc.health.v1.Health` | `GET /health` |
|---|---|---|
| gateway | yes | yes: always `200 {"status":"OK"}` |
| database-reader | yes | no |
| database-writer | yes | no |
| tile-server (Martin) | no | `/tiles/health`, under its base path |
| job-runner ([#228](https://github.com/civil-labs/civil-os/pull/228)) | yes | yes: `200` once the database answers, `503` before |

The batch jobs spec asked job-runner to serve `/health` "like the writer",
but the writer has none. That mismatch is how this came up.

Without a plain HTTP endpoint on the reader and writer:

- **Every check needs a gRPC client, or a gRPC call made by hand.** Compose's
  health checks for the reader and writer POST JSON to
  `/grpc.health.v1.Health/Check` with `wget`, and grep for `SERVING`.
  `curl`, a load balancer or an HTTP probe can't just `GET` a URL.
- **The reader's and writer's images download `grpc_health_probe`** from
  GitHub when they're built, for the probes that need it. Nothing in this
  repo runs it. It's a build-time network fetch, with no checksum, of a
  binary that ends up in the running image.
- **"Healthy" means different things.** The gateway's `/health` answers
  `200` as long as the process runs. job-runner's answers `200` only once
  its database answers. The reader's and writer's gRPC health is a static
  checker, so it reports serving whether or not the database is reachable.
  Someone reading a probe can't tell what it checked.

This affects whoever runs civil-os: the compose stack, the Helm chart's
probes, and any load balancer in front of a service.

## Proposed outcome

1. **Every Go service answers `GET /health`** on the port it already
   serves: the gateway, database-reader, database-writer and job-runner.
   A `200` means the service can do its job, and anything else means it
   can't.
2. **The same meaning everywhere.** Each service's docs say what its
   `/health` checks, and services with the same dependency check it the
   same way: a service that needs its database doesn't report healthy
   before the database answers.
3. **`grpc.health.v1.Health` keeps working**, and agrees with `/health`.
4. **Compose checks every service with a plain `GET`**, the same way.
5. **The images don't download a health probe at build time** if nothing
   needs it any more.

## Constraints

- No change to the public API. `/health` isn't a Connect RPC, and it isn't
  authorized or logged (`docs/architecture.md`, Logging).
- The tile server is Martin, which civil-os configures but doesn't build.
  Its `/tiles/health` stays as it is unless Martin's configuration can move
  it. Either way, the docs say where it is.
- Probes in the Helm chart and gitops repos aren't changed from here. The
  release notes say what changed, so the chart can follow.
- No new configuration unless the spec finds a need for it.

## Success criteria

- `GET /health` answers `200` on the gateway, reader, writer and
  job-runner in compose, and every compose health check uses it.
- With the database stopped, the reader, writer and job-runner answer
  `/health` with a non-`200` status, and gRPC health with `NOT_SERVING`,
  within the spec's stated time. Each is back to `200` once the database
  is back.
- Each service's `/health` behaviour is in `docs/architecture.md`.
- If `grpc_health_probe` is removed from the images, the release notes say
  so, for any deployment whose probes use it.

## Open questions (carry into spec)

- **Liveness or readiness?** A probe that fails when the database is down
  tells Kubernetes to stop routing traffic, which is right. But if it's
  also the liveness probe, Kubernetes restarts healthy pods during a
  database outage. Should there be two endpoints (say `/livez` and
  `/readyz`), or one `/health` that deployments use only for readiness?
- **How the database is checked.** A ping on each request, or a cached
  result refreshed in the background so a burst of probes doesn't open
  connections? job-runner checks once at startup and then stays healthy,
  so it doesn't notice a database lost later.
- **What the gateway checks.** It depends on the reader (required), the
  writer, the tile server and job-runner (optional), and the issuer's keys.
  Should its `/health` reflect any of them, or only the gateway itself, so
  that one backend's outage doesn't take the gateway out of a load
  balancer?
- **The response body.** Keep the gateway's `{"status":"OK"}` JSON for all,
  or plain text? Is there a client that reads the gateway's body today?
- **`grpc_health_probe`:** remove it from the images, or keep it for
  deployments whose probes use it?

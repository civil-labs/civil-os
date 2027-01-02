# Plan: `/readyz` and `/livez`

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `d2bdb7a`, #257), from [`intent.md`](intent.md) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2027-01-01 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Two PRs, each branched from `main`, the second after
  the first has merged. The agent never pushes to `main`. The owner merges.
- **Each step is one commit** with a conventional-commit message, and every
  commit builds and passes `mise run check`.
- **Plan and code stay in sync.** If the work departs from this plan,
  `plan.md` is updated in the same commit. If that changes the spec, the agent
  stops and asks the owner first.
- **Verification before "done".** Each PR's checks are run locally, and their
  output goes in the PR description.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/health-endpoints` | `feat!: serve /readyz and /livez on every Go service` | Breaking for deployments: the next minor version |
| 2 | `docs/archive-health-endpoints` | `docs: archive the health endpoints docs` | none |

The code is one PR because compose, the e2e tests and all four services move
off `/health` together.

## Findings since the spec

| # | Finding | Effect on the plan |
|---|---|---|
| F1 | **A hung connection attempt outlives its ping.** pgx carries on connecting after the ping's 2 seconds are up, for up to 2 minutes by default. With one connection allowed, that attempt holds the only place, so `/readyz` could keep failing for minutes after the database is back. | The check's pool sets a 2 second connect timeout. A test covers it (step 1.1). |
| F2 | **Tests can't stop PostGIS.** All of a package's tests share one container, and a restarted one gets a new port. | Tests reach the database through a small TCP proxy they can cut and restore. It can also hang without answering, which stopping a container can't show. The real stop is checked once in compose (step 1.6). |
| F3 | **Every writer and reader test calls `newHandler(pool, …)`.** | `newHandler` keeps its parameters. `run` adds the health endpoints, and the new tests call `run`, so they test the service as it starts. |
| F4 | **Found in step 1.1: F1's fix wasn't enough.** When a database stops answering, pgx's pool also keeps the dead connection's place for up to 15 seconds while it cleans up. `/readyz` failed for more than 5 seconds after the database was back. | The check keeps one plain connection instead of a pool of one, and drops it as soon as it fails. The spec said "a second pool", and is corrected. What was decided, a connection outside the main pool, is the same. |

## PR 1: `feat/health-endpoints`

**1.1 The package** (commit `feat: add a health package for readiness and liveness`).

`internal/health`:

- `New(check, logger, services...)` takes a check, `func(context.Context) error`,
  and the gRPC service names. A nil check always passes: that's the gateway.
- `Register(mux)` adds `GET /readyz`, `GET /livez` and `grpc.health.v1.Health`.
  It returns the patterns, for the gateway's request log to skip.
- `/readyz` and gRPC health call the same method, which applies the 2 second
  limit and logs when the answer changes.
- `NewDatabase(config)` holds the check's one connection, and opens it again when
  it fails (F4).

`internal/testutil` gains the proxy (F2), with `Cut()` (refuse connections and
close open ones), `Hang()` (accept and never answer) and `Restore()`.

Tests:

- Unit: status, body and content type for both endpoints; `HEAD`; 405 on
  `POST`; gRPC status for the server, a known name and an unknown one; one log
  line for each change, not each failure.
- Integration: after `Cut()` and after `Hang()`, the check fails within 2
  seconds. After `Restore()` it passes again within 5 seconds. Both leave
  `/livez` at 200.

**1.2 Gateway** (commit `feat!: serve /readyz and /livez from the gateway`).

- `services/gateway/main.go` uses the package with no check. `health.go` is
  deleted.
- The request log skips the new patterns.
- `TestHealth`, `TestRequestLogSkipsHealthChecks` and
  `TestAuthzSkipsPublicEndpoints` cover `/readyz` and `/livez`. A new test
  checks that `/health` is a 404.
- `compose.yaml`'s gateway check and the e2e tests' `waitHealthy` use `/readyz`.

**1.3 Reader and writer** (commit
`feat!: report the database's state from the reader and writer`).

- Each `run` opens the check's connection and registers the endpoints, with today's
  gRPC service names. The static checkers go.
- The ping at startup stays, for its log line.
- `compose.yaml` checks both with a plain `GET /readyz`.
- Integration tests, one for each service, start `run` through the proxy:
  - down and back, for `/readyz`, gRPC health and `/livez`;
  - `/readyz` still passes with every connection in the main pool held, by
    requests waiting on a locked table.

**1.4 job-runner** (commit `feat!: serve /readyz and /livez from job-runner`).

- Its check fails before the database first answers and once shutdown starts.
  In between it pings. `health.go` is deleted.
- The check's connection is outside `poolSize`'s count.
- `compose.yaml` checks it with `GET /readyz`.
- Integration tests, through the proxy: not ready but live while the database
  hasn't answered yet; down and back; not ready but live while shutting down
  with a job still running.

**1.5 Images and docs** (commit `build!: remove grpc_health_probe from the images`).

- The reader, writer and job-runner dockerfiles lose the download.
- `docs/architecture.md` gets the "Health checks" section, and its request log
  and authorization sections name the new endpoints.

**1.6 Verify.**

- `mise run check`, and `mise run test:integration`.
- Every image builds, and none of them has `grpc_health_probe`.
- The e2e tests, in their own compose project, `civil-os-e2e`. If the default
  stack is running, the agent asks the owner before stopping it.
- In that project, with real containers:
  - stop `db`: the reader, writer and job-runner answer 503 on `/readyz` and
    200 on `/livez`, and the gateway stays at 200 on both. An RPC through the
    gateway fails with `Unavailable` or the reader's own error, whichever it
    is today;
  - start `db`: all three return to 200, and no container restarted.
- No mention of `/health` is left outside `docs/archive`, this folder,
  changelogs and Martin's `/tiles/health`.

**The PR description** holds a `BEGIN_COMMIT_OVERRIDE` block with the title and
these `BREAKING CHANGE` notes, so a squash merge can't lose them:

- `GET /health` is removed from the gateway and job-runner. Use `/readyz` for
  readiness and `/livez` for liveness, on every Go service.
- gRPC health on the reader and writer now fails while the database is down,
  and on job-runner at any time, not only at startup. Don't restart on it. Use
  `/livez`.
- `grpc_health_probe` is no longer in the images.

**Gate:** the owner merges, then merges the release PR. Deployments need the
release's version number.

## PR 2: archive

`docs/health-endpoints/` moves to `docs/archive/health-endpoints/`, and links to
it are fixed.

## Spec coverage

| Spec | Step |
|---|---|
| The endpoints, and the body | 1.1 |
| The database check | 1.1, 1.3, 1.4 |
| The gateway | 1.2 |
| gRPC health | 1.1, 1.3, 1.4 |
| The tile server | 1.5 (docs only) |
| Compose | 1.2–1.4 |
| Images, docs, release notes | 1.5, PR description |
| Testing | 1.1–1.4, 1.6 |

## Risks

| Risk | Answer |
|---|---|
| Other work touches the same files, job-runner's `main.go` most of all. | Short-lived branch. It's updated from `main` before review. |
| The timing tests are flaky on a slow CI machine. | They allow a margin over 2 seconds, and poll for recovery rather than sleeping. |

## Rollback

Revert PR 1 and release. There's no data or schema change. A deployment already
probing `/readyz` must stop doing so first.

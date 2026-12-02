# Plan: authorization through OPA in the gateway

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted, merged in `2d7bb5c`, #120) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-01 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** Two PRs. PR 2 is branched from `main` **after PR 1 has
  merged**, never from PR 1's branch. The agent never pushes to `main`. The owner
  merges each PR.
- **Each step is one commit** with a conventional-commit message, and every commit
  builds (`go build ./...`).
- **Plan and code stay in sync.** If implementation departs from this plan, `plan.md`
  is updated in the same commit, under "Departures during implementation". If the
  departure changes the spec, the agent stops and asks the owner first.
- **Verification before "done".** Each PR's checks are run locally, and their output
  goes in the PR description.
- **Generated code is never edited by hand.** This plan changes no protos.
- **Public repo.** No deployment names, hostnames or policies from a real deployment in
  code, tests, docs or PR descriptions. Test policies use made-up groups.

## Environment

As in [`../address-writes/plan.md`](../address-writes/plan.md#environment): Docker is
available, and the e2e tests run in their own compose project
(`docker compose -p civil-os-e2e`) after checking that nothing holds port 8080.

## Findings since the spec

| # | Finding | Effect on the plan |
|---|---|---|
| F1 | **Writing a correct Connect error from plain HTTP middleware is fiddly.** A denied RPC must be `permission_denied` in each protocol the gateway serves: Connect (HTTP 403 with a JSON body), gRPC and gRPC-Web (HTTP 200 with `grpc-status: 7` in trailers). A Connect **interceptor** gets this right for free (`connect.NewError(connect.CodePermissionDenied, …)`), and reads the procedure from `req.Spec().Procedure` instead of parsing the path. | **Departure from the spec, approved by approving this plan:** RPCs are authorized by a Connect interceptor, and tiles by HTTP middleware. One effect: a path that isn't a known procedure never reaches an interceptor, so it gets the mux's 404, not a 403. Unknown paths are still never served, and no policy is evaluated for them. The spec's sentence is corrected in PR 2. |
| F2 | **CI doesn't run `mise run check`.** Its Go job runs `go build`, `go vet` and `go test` directly. | PR 2 adds an `opa test` step to that job, as well as to `mise run check`. |
| F3 | **mise installs `opa`** (`aqua:open-policy-agent/opa`), latest 1.23.0, and the Go module `github.com/open-policy-agent/opa` is at v1.23.0. | Both are pinned to 1.23.0, so `opa test` and the gateway evaluate policies with the same version. |
| F4 | **Size.** The gateway is 59 MB stripped today. A minimal program that uses only OPA's `rego` package is 23 MB stripped; some of that is shared with the gateway's dependencies. The chart limits the gateway to 128Mi of memory. | PR 2 measures the gateway's memory in the e2e stack before and after (see PR 2 checks). |
| F5 | **The local test user has no groups** (the local issuer's password users carry none). The e2e test calls `DexService.ListClients` and expects it to succeed. | PR 2 changes that e2e step to expect `permission_denied`. The allowed-admin path is covered by `opa test` and the gateway's unit tests. |
| F6 | **Context flows inward only.** The request log is the outermost middleware, but the caller and the decision are found further in. | The request log puts a mutable record in the context; authentication and authorization fill it in. |

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/gateway-request-log` | `feat: log one line per gateway request` | Go module (gateway image) |
| 2 | `feat/gateway-opa-authorization` | `feat: authorize gateway requests with OPA` | Go module (gateway image) |

PR 1 is useful on its own and makes PR 2 smaller. PR 2 adds the `authz.*` fields.

## PR 1: `feat/gateway-request-log`

**1.1** `feat: log one line per gateway request`
- `services/gateway/requestlog.go`:
  - `requestRecord` (caller `sub` and email, `rpc.service`, `rpc.method`, and the
    `authz.*` fields PR 2 fills), stored in the context by the middleware;
  - a `ResponseWriter` wrapper that records the status and keeps `http.Flusher` working
    and `Unwrap` available, so streaming RPCs and the tile proxy still flush;
  - W3C `traceparent` parsing: `trace_id` and `span_id` only from a well-formed
    header (version `00`, lowercase hex, not all zeros); anything else is ignored;
  - the middleware: skips `/health` and the gRPC health service's path, logs one
    `msg: "request"` line at INFO with the keys in spec § Request log, after the
    response finishes.
- `services/gateway/auth.go`: on success, `RequireAuth` fills the record's caller.
- `services/gateway/main.go`: `newHandler` wraps the whole mux in the request log.
  `rpc.service` and `rpc.method` come from the path in PR 1; PR 2's interceptor sets
  them from the procedure.

**1.2** `test: request log in the gateway`
- `services/gateway/requestlog_test.go`, with a DEBUG logger writing to a buffer:
  - an authenticated RPC: one line, every key present with the right value;
  - a 401: a line with no `user.*` and no `authz.*` keys;
  - `/health` and the gRPC health check: no line;
  - `traceparent`: a valid header gives `trace_id` and `span_id`; malformed ones give
    neither;
  - streaming: a handler that writes, flushes and writes again still reaches the client
    in two parts through the wrapper;
  - no token anywhere in the output, and no query string in `url.path`.

**1.3** `docs: the gateway's request log`
- `docs/architecture.md`: a "Request log" section, with the keys, what's never logged,
  and an example OpenTelemetry collector `filelog` receiver that parses the JSON and
  maps `time`, `level`, `msg`, `trace_id` and `span_id`.

**Checks (in the PR description):**
- `mise run check`;
- `mise run test:e2e`, in its own compose project, then a few lines of the gateway's
  output from that run, showing the `request` lines (synthetic users only).

## PR 2: `feat/gateway-opa-authorization`

Branched from `main` after PR 1 merges.

**2.1** `feat: default authorization policy`
- `services/gateway/policy/authz.rego`, `admin.rego` and `authz_test.rego`, exactly as
  spec § The default policy describes. `admin_services` holds
  `civil.public.dex.v1.DexService`.
- `mise.toml`: `opa = "1.23.0"` under `[tools]`, a `test:policy` task running
  `opa test services/gateway/policy -v`, added to `check`'s dependencies.
- `.github/workflows/ci.yml`: an `opa test services/gateway/policy` step in the Go job
  (mise-action already installs `mise.toml`'s tools).

**2.2** `feat: load and reload the gateway's authorization policy`
- `go.mod`: `github.com/open-policy-agent/opa v1.23.0`, and `github.com/fsnotify/fsnotify`
  as a direct dependency.
- `services/gateway/policy.go`:
  - `//go:embed policy/*.rego`, filtering out `*_test.rego` when loading;
  - loading from an `fs.FS`, so the embedded files and a directory go through the same
    code; an empty set of files is an error;
  - the revision, per spec § Loading and reloading (`embedded-` prefix for the
    embedded policy);
  - the current policy as an `atomic.Pointer` to a prepared query for
    `data.civil_os.authz` plus its revision;
  - a watcher on the directory, debounced by 1 second, that reloads, logs
    `policy loaded` (INFO, old and new revisions) or `policy rejected` (ERROR, error,
    revision kept), and stops when the gateway's context ends.
- `services/gateway/config.go` and `config_test.go`: `CIVIL_OS_GATEWAY_POLICY_DIR`
  (optional).
- `services/gateway/main.go`: load the policy before serving; a load error makes `run`
  return it, so the gateway exits.

**2.3** `feat: authorize gateway requests with the policy`
- `services/gateway/authz.go`:
  - `decide(ctx, input)`: evaluates the current policy; returns allow only for a
    boolean `true` `allow`, and reads `rule` if it's a string. An evaluation error, a
    missing `allow` or a non-boolean one is a deny, and the error is logged at ERROR
    once per request, without the input;
  - a Connect interceptor (unary and streaming handlers) that builds the RPC input
    from the claims and `req.Spec().Procedure`, decides, records `rpc.*` and
    `authz.*` in the request record, and returns `connect.CodePermissionDenied` with
    the message "not allowed" on a deny (F1);
  - tile middleware that builds the tile input from the path, decides, records, and
    writes 403 "not allowed" on a deny.
- `services/gateway/main.go`: the interceptor goes **first** in each authenticated
  handler's interceptors, before validation, so a denied caller learns nothing from
  validation errors. `InstanceService` doesn't get it. The tile middleware wraps the
  proxy inside `auth(...)`.

**2.4** `test: authorization in the gateway`
- `services/gateway/authz_test.go`, with small test policies written to temp
  directories:
  - allow and deny for an RPC, over the Connect, gRPC and gRPC-Web protocols, each
    returning `permission_denied` on a deny;
  - allow and deny for a tile and for a TileJSON request; a deny is 403;
  - the exact input the policy gets, for an RPC and a tile (a test policy that echoes
    `input` through `rule`, or a test hook on `decide`);
  - `InstanceService` and health checks are never evaluated;
  - an evaluation error, a missing `allow` and `allow: "yes"` are denied;
  - the interceptor runs before validation: an invalid, denied request gets
    `permission_denied`, not `invalid_argument`;
  - loading: a missing directory, an empty one and a compile error each fail;
  - reloading: a valid edit takes effect; an invalid one is rejected, logged, and the
    old revision still decides; a ConfigMap-style update (files under a `..data`
    symlink that's swapped) is picked up;
  - the request log's `authz.decision`, `authz.rule` and `authz.policy_revision` for an
    allowed and a denied request;
  - `BenchmarkDecide` on the default policy, for the PR description.
- `test/e2e/smoke_test.go`: the "dex admin API" step expects `permission_denied` for
  the test user (F5). Reads, writes and tiles stay as they are, and pass under the
  default policy.

**2.5** `docs: authorization in the gateway`
- `docs/architecture.md`: an "Authorization" section (the flow, the input and output,
  the default policy, writing a deployment policy and testing it with `opa test`,
  reloading), the `CIVIL_OS_GATEWAY_POLICY_DIR` row in the config table, and the
  `authz.*` keys in the request log section.
- `docs/archive/opa-authorization/spec.md`: the sentence on malformed paths, corrected for F1.

**Checks (in the PR description):**
- `mise run check`, including `opa test`;
- `mise run test:e2e`, in its own compose project;
- `BenchmarkDecide` output;
- **memory:** the gateway container's memory in the e2e stack after the smoke tests
  (`docker stats --no-stream`), on `main` and on the branch. If the branch is above
  about 96Mi (75% of the chart's 128Mi limit), the PR says so and the owner decides on
  a chart change before deploying.

## After this plan

- **Owner / charts:** mount a deployment's policy (a ConfigMap) and set
  `CIVIL_OS_GATEWAY_POLICY_DIR`, if it wants more than the default policy. Until then,
  deployments run the embedded default policy.
- **`DexService` removal spec:** when it ships, it empties `admin_services` and drops
  the e2e step.

## Risks

- **Memory.** If OPA pushes the gateway near its 128Mi limit, pods could be
  OOM-killed under load. The PR 2 memory check catches it before deploy.
- **Log volume.** Every tile is a request line at INFO. A map view fetches dozens of
  tiles. The owner may want the collector to sample or drop tile lines; that's
  collector config, not civil-os.
- **ConfigMap updates are delayed.** The kubelet syncs ConfigMap volumes periodically
  (about a minute by default), so a policy change takes up to that long, plus the 1
  second debounce, to apply. That's expected and documented.
- **A policy that allows too much.** The default policy allows everything to any
  authenticated caller except admin APIs, as decided. Deployments that need less must
  supply their own.

## Departures during implementation

| Date | Where | Departure | Why |
|---|---|---|---|
| 2026-12-01 | PR 1, 1.1 | The CORS middleware's "CORS middleware activated" line moves from INFO to DEBUG. | It was logged at INFO on every request. The request line replaces it, and keeping both would double the gateway's INFO volume. |
| 2026-12-01 | PR 1, 1.1 | `rpc.service` and `rpc.method` come from the mux: a request routed to a Connect handler's pattern (`/<package>.<Service>/`) gets them from its path, before authentication, so a 401 on an RPC is logged with its service and method too. | The plan said "from the path". This keeps unknown paths (404) free of `rpc.*` keys, and needs no change to each `mux.Handle` call. |
| 2026-12-01 | PR 2, 2.1 | `admin_services` is empty. The policy tests use a made-up admin service, and one test checks the default set is empty. | #126 removed `DexService` from the public API, so there's no admin service to list. |
| 2026-12-01 | PR 2, 2.2 | `loadPolicy` also fails when no file declares `package civil_os.authz`. | Otherwise `allow` is undefined, every request is denied, and the policy still loads. Failing at load tells the operator at once, and a reload keeps the last good policy. |
| 2026-12-01 | PR 2, 2.2 | The authorizer is built in `newHandler`, which now takes the server's context, rather than in `run`. | `run` calls `newHandler` before serving, so a load error still stops the gateway. The handler tests get the embedded policy, and the watcher stops with `t.Context()`. |
| 2026-12-01 | PR 2, 2.2 | `go get` of OPA v1.23.0 upgrades about 35 existing modules (for example `google.golang.org/protobuf` v1.36.11 → v1.36.12, `google.golang.org/grpc`). | They're OPA's minimum versions. No code change was needed. |
| 2026-12-01 | PR 2, 2.4 | No e2e change. | The "dex admin API" step that F5 would have changed was removed by #126. |

## Verification summary

| Spec item | Where |
|---|---|
| One request line per request, with the agreed keys, no tokens | PR 1: 1.2 |
| Health checks unlogged | PR 1: 1.2 |
| Default policy: callers can do anything but admin APIs | PR 2: `opa test`, 2.4, e2e |
| Deny on errors, missing or non-boolean `allow` | PR 2: 2.4 |
| `permission_denied` for RPCs in every protocol, 403 for tiles | PR 2: 2.4 |
| `CIVIL_OS_GATEWAY_POLICY_DIR` replaces the default | PR 2: 2.4 |
| Reload on change; invalid reload keeps the last good policy | PR 2: 2.4 |
| Invalid policy at startup stops the gateway | PR 2: 2.4 |
| Decision fields in the request log | PR 2: 2.4 |
| `opa test` in CI | PR 2: 2.1, CI run |
| Nothing else changes for callers | PR 2: e2e |

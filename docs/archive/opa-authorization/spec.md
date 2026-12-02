# Spec: authorization through OPA in the gateway

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-01 |
| **Status** | Draft. Decisions chosen by the owner on 2026-12-01. |
| **Intent** | None. Started directly from a spec, as the SDLC allows. |

This spec covers v1 of authorization: the gateway asks an Open Policy Agent (OPA)
policy whether each authenticated request may go ahead, and logs one line per
request. Record-based rules, field hiding, anonymous access and policy bundles are v2
([`docs/opa-authorization-v2/intent.md`](../../opa-authorization-v2/intent.md)). The order
of the work goes in `plan.md`, written after this spec is accepted.

## Problem

The gateway checks that a caller holds a valid ID token for an allowed client, and
nothing more. Every authenticated caller can call every RPC and fetch every tile,
including writes. The address-writes spec, the live-updates intent and the monorepo
migration intent all deferred authorization to "a future OPA intent".

Who may do what differs by deployment. One might have read-only staff, read-write
staff, data researchers and admins; another might group people differently, under
different names. So civil-os can't hard-code roles. Each deployment needs to write its
own rules, in its own files, outside this repo.

The gateway also doesn't log requests. There's no record of who called what, or, once
there are rules, what was allowed or denied.

## Decisions

| Question | Decision |
|---|---|
| Where it's enforced | **The gateway is the only enforcement point.** The reader, the writer and the tile server trust the gateway, as they do today. |
| What's checked | **Every request the gateway authenticates:** every public RPC, reads and writes, and every `/tiles/` request. Allow or deny the whole request. No field hiding in v1. |
| What stays open | Requests the gateway doesn't authenticate today stay open and unchecked: `InstanceService`, `/health` and the gRPC health service. |
| How OPA runs | **Embedded:** OPA's Go `rego` package inside the gateway. No sidecar, no network hop per request. |
| Policy language and entry point | Rego. The gateway evaluates one package, `data.civil_os.authz`, and reads `allow` (required) and `rule` (optional) from it. A policy can be split across any number of files and packages, as long as that package gives the answer. |
| What the policy sees | The caller's identity claims, and the request: the RPC's service and method, or the tile path and source. No record data (that's v2). See [Policy input](#policy-input). |
| Default policy | **Embedded in the gateway binary.** Any authenticated caller may do anything, except admin APIs, which need the admin group named in the policy files. |
| Deployment policy | `CIVIL_OS_GATEWAY_POLICY_DIR`, a directory of `.rego` files that **replaces** the default policy entirely. In v1 it's a mounted directory, for example a ConfigMap. OPA bundles are v2. |
| Reloading | **The gateway reloads the directory when its files change.** A policy that fails to load or compile is rejected: the last good policy stays in force and the gateway logs an error. |
| Startup with a bad policy | If `CIVIL_OS_GATEWAY_POLICY_DIR` is set and its policy fails to load or compile at startup, **the gateway refuses to start.** No pod ever serves without a policy. During a rolling update, the old pods keep serving. |
| Evaluation errors | If evaluating the policy fails, or `allow` is missing or isn't a boolean, the request is **denied**. |
| Denials | A denied RPC gets Connect's `permission_denied` (HTTP 403). A denied tile gets HTTP 403. The body says only that the request isn't allowed, never why. |
| Logging | **One slog JSON line per request on stdout**, with OpenTelemetry semantic-convention attribute names, the trace context, and the decision. No separate decision log. See [Request log](#request-log). |
| Personal data in logs | The caller's `sub` and email are logged. |
| Policy tests | The default policy ships with `opa test` tests, and CI runs them. |
| `DexService` | Its removal from the public API is a separate spec. Until it's removed, the default policy treats it as an admin API. |

## Design

### Request flow

```
request ─► request log ─► CORS ─► authentication ─► authorization ─► handler or tile proxy
              (outermost: logs every request,           (new)
               including 401s and 403s)
```

- **Request log** is a new middleware around everything the mux serves, except the
  health endpoints. It records the response status and duration, and reads the caller
  and the decision that the inner middlewares leave in the request context.
- **Authorization** is a new middleware, right after `RequireAuth`, wrapping the same
  handlers `auth(...)` wraps today. It builds the policy input, evaluates the current
  policy, records the decision in the context, and either calls the next handler or
  denies.

### Policy input

```json
{
  "caller": {
    "sub": "…",
    "email": "…",
    "email_verified": true,
    "preferred_username": "…",
    "groups": ["…"]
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

For a tile request, `request` is:

```json
{
  "kind": "tiles",
  "source": "get_parcel_tiles",
  "http_method": "GET",
  "path": "/tiles/get_parcel_tiles/14/4512/6780"
}
```

- `caller` comes from the claims `RequireAuth` already parses. In v1 it is always
  present, but policies must not rely on that: v2 may add anonymous callers by leaving
  it out. The default policy checks for it explicitly.
- `service` and `method` come from the request path, which for Connect, gRPC and
  gRPC-Web is `/<service>/<method>`. A path that isn't a known RPC never reaches
  authorization: it gets the mux's 404, and no policy is evaluated (plan F1).
- `source` is the first path segment after `/tiles/`: the Martin source, for both
  tiles and TileJSON.
- Adding fields to the input later is not a breaking change. Removing or renaming one
  is, and needs `!` in the PR title.

### Policy output

The gateway evaluates `data.civil_os.authz` and reads:

| Field | Type | Meaning |
|---|---|---|
| `allow` | boolean, required | Whether the request may go ahead. |
| `rule` | string, optional | A short name for the rule that decided, logged as `authz.rule`. For example `admin`, `staff-write`, `default-deny`. |

### The default policy

In `services/gateway/policy/`, embedded with `go:embed`:

| File | What |
|---|---|
| `authz.rego` | `package civil_os.authz`. `default allow := false`. Allows a request with a `caller` unless it's an admin request; allows an admin request only if the caller is in `admin_group`. Sets `rule`. |
| `admin.rego` | `admin_group := "civil-os-admins"` and the set of admin services. In v1 that set is `civil.public.dex.v1.DexService`, until the `DexService` removal spec empties it. |
| `authz_test.rego` | `opa test` cases: a caller can read and write; a caller can fetch tiles; a caller without the admin group is denied an admin service; a caller with it is allowed; a request without a caller is denied. |

A deployment's directory follows the same shape. It replaces these files rather than
adding to them, so it must define `data.civil_os.authz.allow` itself.

### Loading and reloading

- **Startup:** without `CIVIL_OS_GATEWAY_POLICY_DIR`, the gateway compiles the
  embedded policy. With it, the gateway reads every `*.rego` file in the directory,
  ignoring `*_test.rego`, and compiles them together. A compile error, an empty
  directory or a directory that doesn't exist makes the gateway refuse to start, naming
  the file and the error.
- **Revision:** each loaded policy gets a revision: the first 12 hex characters of a
  SHA-256 over the sorted file names and contents. It's logged on every load and on
  every request (`authz.policy_revision`). The embedded policy's revision is
  `embedded-<hash>`.
- **Watching:** the gateway watches the directory itself (not single files), because a
  ConfigMap volume updates by swapping a symlink. On any change, after a short debounce
  (about 1 second), it reloads the whole directory.
- **Swapping:** a reload compiles a new prepared query. Only if that succeeds does it
  replace the current one, atomically. Requests in flight finish with the policy they
  started with. On success, the gateway logs `policy loaded` at INFO, with the old and
  new revisions. On failure, it logs `policy rejected` at ERROR, with the error, and
  keeps the old revision.

### Request log

One line per request, at INFO, with `msg` set to `request`, through the gateway's
existing `slog` JSON handler:

| Key | Value |
|---|---|
| `trace_id`, `span_id` | From the request's W3C `traceparent` header, if it has one. Left out otherwise. |
| `user.id` | The caller's `sub`, if authenticated. |
| `user.email` | The caller's email, if authenticated. |
| `http.request.method` | `GET`, `POST`, `OPTIONS` and so on. |
| `url.path` | The request path. Never the query string or headers. |
| `rpc.system` | `connect_rpc` for an RPC. Left out for tiles. |
| `rpc.service`, `rpc.method` | For an RPC. |
| `http.response.status_code` | The HTTP status the gateway sent. |
| `duration_ms` | Time from receiving the request to finishing the response. |
| `authz.decision` | `allow` or `deny`. Left out if the request never reached authorization (for example a 401). |
| `authz.rule` | The policy's `rule`, if it set one. |
| `authz.policy_revision` | The revision that decided. |

- slog's own `time`, `level` and `msg` stay as they are. An OpenTelemetry collector
  maps them, and the attributes above, through its `filelog` receiver. The docs include
  an example receiver config.
- Health checks aren't logged: they'd be most of the volume and say nothing about
  callers.
- **Never logged:** the `Authorization` header or any token, request or response
  bodies, query strings. A test enforces the token rule, as
  `TestRequireAuthNeverLogsTokens` does for authentication.
- For gRPC and streaming responses, the HTTP status is 200 even when the RPC fails,
  because the error travels in a trailer. v1 logs the HTTP status only. A denial is
  still visible through `authz.decision`.

### Configuration

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `CIVIL_OS_GATEWAY_POLICY_DIR` | no | the embedded default policy | A directory of `.rego` files that replaces the default policy and is reloaded when it changes. |

`docs/architecture.md` gets this row in its config table and a short "Authorization"
section: the request flow, the input and output, and how to write a deployment policy.

## Tests

- **Policy:** `opa test services/gateway/policy` runs in `mise run check` and in CI.
  `opa` is added to `mise.toml`'s tools.
- **Gateway unit tests**, with small test policies:
  - allowed and denied RPCs, and allowed and denied tiles; a denied RPC gets
    `permission_denied`, a denied tile gets 403;
  - the input the policy receives, for an RPC and for a tile;
  - a path that isn't `/<service>/<method>` is denied;
  - an evaluation error, a missing `allow` and a non-boolean `allow` are denied;
  - reloading: a valid change takes effect; an invalid change is rejected, logged, and
    the last good policy still decides;
  - startup: a missing directory, an empty one and an invalid policy each make loading
    fail;
  - the request log: one line per request with the keys above, including for a 401
    and a 403, no line for health checks, and no token anywhere in the output.
- **e2e** (compose, embedded default policy): reads, writes and tiles still work for
  the test user. If `DexService` still exists, a call to it returns `permission_denied`
  for the test user, who isn't in `civil-os-admins`.

## Rollout

- With the embedded default policy, every deployment behaves as before, except that
  admin APIs need `civil-os-admins`. If `DexService` is removed first, nothing changes
  for callers at all.
- The request log is new output at INFO in every deployment.
- A deployment adopts its own policy by mounting a directory and setting
  `CIVIL_OS_GATEWAY_POLICY_DIR`. That's chart work, outside this repo.

## Non-goals

- Record-based rules, field hiding, anonymous callers and OPA bundles (v2 intent).
- Authorization in the reader, the writer or the tile server, or network policies
  between them and the gateway.
- Removing `DexService` (its own spec).
- Changing how the gateway authenticates.
- Generating trace IDs for requests that arrive without one (`docs/request-ids/intent.md`).
- Metrics for decisions or request durations.

## Open questions

- None yet.

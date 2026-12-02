# Spec: remove `DexService` from the public API

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-01 |
| **Status** | Draft. Decisions chosen by the owner on 2026-12-01. |
| **Intent** | None. Started directly from a spec, as the SDLC allows. |

This spec covers removing `civil.public.dex.v1.DexService` from civil-os: the proto,
the gateway's handler and its setting, and the tests. It also takes Dex out of
civil-os's current-facing docs, because Dex isn't part of the civil-os stack. The order
of the work goes in `plan.md`, written after this spec is accepted.

## Problem

When `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS` is set, the gateway serves `DexService`, which
passes calls through to a Dex server's gRPC admin API. Any authenticated caller of an
allowed client can call every RPC:

- `GetClient` and `ListClients` return OAuth clients, and `GetClient` returns a client's
  **secret**. The gateway passes it through (`services/gateway/dex.go`, with a comment
  that this "does not seem like great prod practice").
- `CreateClient` and `UpdateClient` can register a client, or change one, so it sends
  users' sign-ins to any redirect URI.
- `DeleteClient` can remove a client that a deployment's applications sign in with.
- `ListRefresh` and `RevokeRefresh` act on any user's refresh tokens.

These are identity-provider administration, not parcel data. They don't belong in
civil-os's public API:

- **Dex isn't part of civil-os.** civil-os works with any OpenID Connect issuer. Dex is
  only what some deployments, and the local compose stack, happen to use. A public API
  for one product's admin functions ties civil-os to it.
- **Nothing needs it.** The only callers are civil-os's own tests. A deployment that
  runs Dex can declare its OAuth clients in Dex's own configuration, and an
  administrator can reach Dex's gRPC API directly, inside the cluster, for the rare
  runtime job such as revoking a user's refresh tokens.
- **Authorization would only narrow it.** The OPA work
  ([`docs/archive/opa-authorization/spec.md`](../opa-authorization/spec.md)) would limit
  `DexService` to an admin group. Removing it closes the exposure entirely, and leaves
  the default policy with no admin APIs.

## Decisions

| Question | Decision |
|---|---|
| The API | **Removed:** `api/proto/public/civil/public/dex/v1/dex.proto` and its generated Go and JS code. A breaking change to the public API: the PR title takes `feat!:`. |
| The gateway | `services/gateway/dex.go`, its tests and its registration in `newHandler` are removed. A call to a `DexService` path gets the mux's 404, like any unknown path. |
| `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS` | **Removed, with no startup check.** The gateway ignores `CIVIL_OS_*` variables it doesn't know, so a deployment that still sets it keeps running. Deployments drop it in their own time. |
| The Dex Go dependency | `github.com/dexidp/dex/api/v2` leaves `go.mod`, since nothing else imports it. |
| Dex in the local stack | **Stays**, as the compose stack's local OpenID Connect issuer for development and e2e tests. Its gRPC API is no longer used, so `dev/dex.yaml` drops its `grpc` block and compose drops the gateway's Dex variable. |
| Dex in docs | **Removed from current-facing docs:** `README.md`, `docs/architecture.md`, `api/proto/public/README.md`, and code comments. They describe "the OIDC issuer". Where the local stack is described, Dex is named as its local issuer. **Merged intents, specs and plans, and changelogs, aren't changed:** they record past decisions. |
| How administrators reach Dex | Outside civil-os: OAuth clients in the deployment's Dex configuration, and runtime jobs through Dex's gRPC API from inside the cluster. civil-os's docs don't describe this, because it's specific to Dex. |
| Dex's gRPC port in deployments | Outside civil-os. Deployments should restrict it with a network policy so only an administrator's port-forward reaches it. Listed under Follow-ups. |

## Design

### Removed

| Path | What |
|---|---|
| `api/proto/public/civil/public/dex/v1/dex.proto` | The service and its messages. |
| `api/gen/go/civil/public/dex/` | Generated Go. Removed by `mise run generate`, never by hand. |
| `sdk/js/gen/civil/public/dex/` and the SDK's index entries | Generated JS. Removed by `mise run generate`. |
| `services/gateway/dex.go`, `services/gateway/dex_test.go` | The handler and its tests. |

### Changed

| Path | Change |
|---|---|
| `services/gateway/main.go` | The `DexService` block in `newHandler` goes, with its imports and its log lines. The comment listing what the gateway serves drops "the optional Dex admin API". |
| `services/gateway/config.go`, `config_test.go` | `DexGrpcAddress` and `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS` go. |
| `internal/testutil/env.go` | The variable goes from the test environment. |
| `services/gateway/auth.go` | Comments name "the OIDC issuer" instead of Dex or LLDAP. No code change. |
| Unit tests' example hosts | Example values like `http://dex:5556` become `http://idp:5556`, so the tests don't suggest civil-os needs Dex. |
| `test/e2e/smoke_test.go` | The "dex admin API" step goes. The e2e login still gets its token from the local Dex. |
| `compose.yaml` | The gateway's `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS` goes. The `dex` service stays. |
| `dev/dex.yaml` | The `grpc` block and its comment go. |
| `docs/architecture.md` | The diagram's issuer box says "OIDC issuer". The config table loses the `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS` row. Any other mention of Dex outside the local stack goes. |
| `api/proto/public/README.md` | The `civil.public.dex.v1` row goes. |
| `README.md` | Dex stays only where it describes the local stack's issuer. |

### The OPA work

If this ships before the OPA plan's PR 2, PR 2's default policy starts with an empty
set of admin services, and its e2e step for `DexService` is never written. The admin
rule itself stays, tested in `opa test` and the gateway's unit tests with a made-up
admin service.

## Tests

- `mise run check`: the gateway builds and its tests pass without `DexService`.
- `mise run generate` leaves no stale generated code: CI's freshness check passes.
- `buf breaking` fails for the removed file, as expected, and passes because the PR
  title is `feat!:`.
- `mise run test:e2e` passes, still signing in through the local Dex.
- A gateway unit test checks that a request to a `DexService` path gets 404.
- `git grep -i -w dex`, outside `docs/*/{intent,spec,plan}.md`, changelogs and the local
  stack's files (`compose.yaml`, `dev/`, `mise.toml`, `README.md`'s local-stack section,
  `test/e2e`), finds nothing.

## Release

`feat!:` with public API versions below 1.0 and `bump-minor-pre-major`: the public API
goes from 0.6.x to 0.7.0, and the npm SDK with it. The civil-os module gets a minor
release. The changelog's breaking-change note says `DexService` is removed and that
deployments can drop `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS`.

## Follow-ups outside civil-os

- Deployments drop `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS` from the gateway's environment.
- Deployments that run Dex restrict its gRPC port with a network policy, so it's
  reachable only through an administrator's port-forward. Check that the cluster's
  network plugin enforces network policies.

## Non-goals

- Replacing `DexService` with another admin API.
- Changing how the gateway authenticates (`docs/archive/access-token-authentication/intent.md`).
- Replacing Dex in the local stack.
- Editing merged design docs or changelogs that mention Dex.

## Open questions

- None yet.

# Plan: remove `DexService` from the public API

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted, merged in `4c53fae`, #124) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-01 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** One PR, branched from `main`. The agent never pushes to
  `main`. The owner merges.
- **Each step is one commit** with a conventional-commit message, and every commit
  builds (`go build ./...`).
- **Plan and code stay in sync.** If implementation departs from this plan, `plan.md`
  is updated in the same commit, under "Departures during implementation". If the
  departure changes the spec, the agent stops and asks the owner first.
- **Verification before "done".** The PR's checks are run locally, and their output
  goes in the PR description.
- **Generated code is never edited by hand.** The proto is deleted, then
  `mise run generate` removes its generated code.

## Environment

As in [`../address-writes/plan.md`](../address-writes/plan.md#environment): the e2e
tests run in their own compose project (`docker compose -p civil-os-e2e`), with the
default stack stopped (`docker compose stop`, never `down`) and started again
afterwards. Stopping and starting the default stack needs the owner's go-ahead in the
session, or the owner runs those two commands.

## Findings since the spec

| # | Finding | Effect on the plan |
|---|---|---|
| F1 | **Generated code is cleaned for free.** `mise run generate` runs `rm -rf` on `api/gen/go`, `internal/gen/go`, `gen/openapi` and `sdk/js/gen` before regenerating. The JS SDK's generated code and its `index.js` and `index.d.ts` (written by `sdk/js/scripts/gen-index.mjs`) aren't committed, so they need no change in the PR. | Step 1 deletes the proto and runs `mise run generate`. Only `api/gen/go/civil/public/dex/` disappears from the diff. |
| F2 | **Only the Dex code imports `google.golang.org/grpc` directly** (`services/gateway/dex.go`, `dex_test.go`, `main.go`), and only it imports `github.com/dexidp/dex/api/v2`. | `go mod tidy` drops the Dex module. `grpc` may stay as an indirect dependency of other modules; that's fine. |
| F3 | **`dex_test.go`'s helpers aren't shared.** `startFakeDex` and `without` are only used there. The `fill` helper it calls lives in `mappers_test.go` and stays. | `dex_test.go` is deleted whole. |
| F4 | **Squash merges use the PR title and a blank body** (the repo's `squash_merge_commit_message` is `BLANK`). A `BREAKING CHANGE:` paragraph in the PR description wouldn't reach the commit, so release-please's changelog would show only the title. | **For the owner at merge:** paste the `BREAKING CHANGE:` footer from the PR description into the squash commit's body, so the changelog tells deployments to drop `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS`. Without it, the release still bumps correctly (the title's `!` is enough), but the note is missing. |
| F5 | **The README's Dex mentions are all about the local stack** (the compose services list, `dev/dex.yaml`, `mise run token`), which the spec keeps. | `README.md` doesn't change. |
| F6 | **The OPA request-log branch (`feat/gateway-request-log`) also edits the end of `newHandler`**, next to the Dex block this PR deletes. | Whichever PR merges second rebases onto `main`. The conflict, if any, is a few lines in `main.go`. |

## PR: `feat/remove-dex-service`

Title: `feat!: remove DexService from the public API`. Release effect: public API
0.6.x → 0.7.0 (and the npm SDK), and a minor release of the civil-os module.

**1** `feat!: remove DexService from the public API`

Everything that must go together for the build to pass:

- delete `api/proto/public/civil/public/dex/v1/dex.proto`, then `mise run generate`
  (F1);
- delete `services/gateway/dex.go` and `services/gateway/dex_test.go` (F3);
- `services/gateway/main.go`: the `DexService` block in `newHandler`, its imports
  (`dexv1connect`, `github.com/dexidp/dex/api/v2`, `google.golang.org/grpc` and its
  `insecure` credentials), and "the optional Dex admin API" in `newHandler`'s comment;
- `services/gateway/config.go`: `DexGrpcAddress` and its variable;
  `config_test.go`: the field and the variable in its fixtures;
- `internal/testutil/env.go`: `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS`;
- `test/e2e/smoke_test.go`: the "dex admin API" step and the `dexv1` imports;
- `compose.yaml`: the gateway's `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS`;
- `dev/dex.yaml`: the `grpc` block and its comment;
- `go mod tidy` (F2).

**2** `test: a DexService path gets 404`
- `services/gateway/handlers_test.go`, `TestDexServiceRemoved`: a Connect `POST` to
  `/civil.public.dex.v1.DexService/ListClients`, authenticated, gets 404. It uses the
  path as a string, since the generated client is gone.

**3** `test: neutral IdP hosts in the gateway's unit tests`
- `services/gateway/auth_test.go` and `config_test.go`: example values `dex`,
  `http://dex:5556` and `dex:5556` become `idp`, `http://idp:5556` and `idp:5556`
  (keeping the `/dex` path case in `TestIssuerURL` as a generic `/oidc` path).

**4** `docs: describe the OIDC issuer without naming Dex`
- `docs/architecture.md`: the diagram's issuer box reads "OIDC issuer (the
  instance's IdP)"; the config table loses the `CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS`
  row.
- `api/proto/public/README.md`: the `civil.public.dex.v1` row goes.
- `services/gateway/auth.go`: comments say "the OIDC issuer" instead of naming Dex or
  LLDAP. No code change.

**Checks (in the PR description):**
- `mise run check`;
- `mise run generate`, then `git diff --exit-code api/gen/go internal/gen/go`: clean;
- `buf format --diff --exit-code` in `api/`;
- `buf breaking` against `main`: fails for the deleted file, as expected (CI accepts it
  because of the `!` in the title);
- `mise run test:e2e` in its own compose project (see Environment);
- `git grep -n -i -w dex` outside merged design docs, changelogs and the local stack's
  files (`compose.yaml`, `dev/`, `mise.toml`, `README.md`, `test/e2e`, `.gitignore`):
  no matches. Its output goes in the description.

The description ends with the `BREAKING CHANGE:` footer for the owner to paste at merge
(F4):

```
BREAKING CHANGE: DexService (civil.public.dex.v1) is removed from the public API.
Deployments can drop CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS; the gateway ignores it.
```

## After this plan

- **charts** (`docs/dex-admin-api-lockdown/intent.md`) and **gitops**
  (`docs/dex-admin-api-rollout/intent.md`): drop the variable, close Dex's gRPC port,
  roll out the release, audit Dex's clients.
- **OPA plan, PR 2:** starts with an empty set of admin services and no e2e step for
  `DexService`.

## Risks

- **A client outside civil-os calls `DexService`.** None is known: the only callers were
  civil-os's own tests. Such a client would get 404 (Connect `unimplemented`) after the
  upgrade. The breaking-change note warns deployments.
- **A deployment upgrades the gateway but keeps the variable.** Harmless: the gateway
  ignores unknown `CIVIL_OS_*` variables.

## Departures during implementation

| Date | Where | Departure | Why |
|---|---|---|---|
| 2026-12-01 | Step 3 | `internal/testutil/env.go`'s example hosts change from `dex` to `idp` too. | `config_test.go` compares against the values it provides, so the two must change together. |

## Verification summary

| Spec item | Where |
|---|---|
| Proto and generated code removed | 1; generate freshness check |
| Gateway handler, setting and tests removed; builds and passes | 1; `mise run check` |
| A `DexService` path gets 404 | 2 |
| Dex dependency gone from `go.mod` | 1 |
| Local stack still signs in through Dex | e2e |
| Dex gone from current-facing docs and comments | 3, 4; `git grep` |
| Breaking change marked | PR title; `buf breaking`; footer at merge (F4) |

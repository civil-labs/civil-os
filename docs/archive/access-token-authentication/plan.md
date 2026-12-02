# Plan: authenticate API calls with access tokens, not ID tokens

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted, merged in `fb3c3ad`, #135) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-02 |
| **Status** | Draft. Accepted when merged. |

## Context

The spec moves the gateway from ID tokens with a client's audience to access tokens with
civil-os's audience:

- **New settings:** `CIVIL_OS_GATEWAY_AUDIENCE` (required) and
  `CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN`.
- **Changed setting:** `ALLOWED_CLIENT_IDS` becomes an optional check on `azp` or
  `client_id`.
- **Refused:** tokens without `sub`, and tokens with `act`.
- **Policy input:** `input.caller` gains `client_id`, `scopes`, `roles`, `entitlements`
  and `claims`.
- **Tile proxy:** it drops `Authorization` and `Cookie`.

The local stack, the e2e login, `mise run token` and the docs move with it. It ships as a
breaking minor release (v0.9.0).

## Ground rules

- **Branches and PRs.** The change lands on a short-lived branch off `main`, through a PR.
  The owner merges. Nothing is pushed to `main`, and PRs aren't stacked.
- **One PR, squash-merged.** Its title is `feat!: authenticate API calls with access
  tokens`, so release-please cuts v0.9.0. The squash commit's body must end with a
  `BREAKING CHANGE:` paragraph carrying the spec's upgrade steps in short, as #126's did.
  release-please copies it into the CHANGELOG. The PR description gives that paragraph
  ready to paste, and the 1.3 commit carries it too. The steps below are the PR's
  commits, in order.
- **Plan and code stay in sync.** If the implementation departs from this plan, `plan.md` is
  updated in the same PR, under "Departures during implementation". If the departure changes
  the spec, the agent stops and asks the owner.
- **Verification before "done".** The PR's checks are run, and their output is pasted into
  its description.
- **The default compose stack belongs to the owner.** It may hold a long local load. The
  agent never runs `mise run up`, `mise run test:e2e` (which depends on `up`) or
  `mise run down` against it. e2e runs in a separate project, `civil-os-e2e`. The owner
  stops and restarts the default stack (`! docker compose stop` / `! docker compose start`)
  around it.
- **Public repo.** No deployment names, hostnames or configs in code, docs, commits or the
  PR. Other repos are referred to generically ("client apps", "deployments").

## Findings since the spec

| # | Finding | Effect on the plan |
|---|---|---|
| F1 | **`RequireAuth(authServer, idpHost, allowedClientIDs, logger)`** is called from `main.go` and from 4 test files, with 16 uses of `testClientID` or `Audience:`. The handler harness (`handlers_test.go`) mints every token with `Audience: []string{testClientID}`. | `RequireAuth` takes an `AuthConfig` struct instead, so later settings don't change its signature again. The harness gets a `testAudience` constant, and its tokens get `Audience: {testAudience, testClientID}` and `AuthorizedParty: testClientID`, which is what Dex issues. |
| F2 | **`parseAllowedClientIDs` rejects an empty list**, and `LoadConfig` requires the variable. | Both change. Unset or `[]` now means "any client". Invalid JSON still stops startup. The fail-fast config test is rewritten to match. |
| F3 | **go-oidc's verifier doesn't expose the JOSE header.** `testutil` already depends on `github.com/go-jose/go-jose/v4`. | The type check parses the header with `jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})` after go-oidc has verified the token, and reads `typ` from `Signatures[0].Protected.ExtraHeaders`. No new dependency. |
| F4 | **The `Claims` struct is decoded with `json` tags**, and `callerInput` (`authz.go`) copies its five fields. | `Claims` gains `ClientID`, `Scopes`, `Roles`, `Entitlements` and `Extra map[string]any`. `RequireAuth` builds them once, from the raw claims map, so `authz.go` only copies them. |
| F5 | **`testutil.Token` signs with header `typ: JWT`** and always sets `email`, `email_verified` and `groups`. | `TokenOptions` gains `AuthorizedParty`, `ClientID`, `Scope` (any, so a test can send a string or an array), `Roles`, `Entitlements`, `Type`, `Actor` and `Extra`. `Type` defaults to `JWT`. Empty `Email` and `Groups` keep today's output, so existing tests don't change. |
| F6 | **`mise run up`'s banner prints `scope openid email profile`** for Bruno or Postman. | The banner prints the audience scope too, and names the `access_token`. |
| F7 | **OpenCAMA Record Keeper requests `openid profile email offline_access` and sends the `id_token`** (`src/auth.ts`, `src/api/transport.ts`). It can't be configured to ask for the audience. | The spec's acceptance step with Record Keeper needs a change in that repo, which goes through its own intent. It's not part of this PR. See "After this plan". The other acceptance steps don't depend on it. |
| F8 | **`dev/dex.yaml` uses in-memory storage**, so the new static client needs no migration. Dex accepts a static client with no redirect URIs. | The `civil-os` client is added with a throwaway secret and `trustedPeers`. |

## PR 1: `feat/access-token-authentication`

**1.1** `test: mint access-token shapes in testutil`

- `internal/testutil/oidc.go`: the new `TokenOptions` fields (F5). `Type` goes through
  `jose.SignerOptions.WithType`. `Actor` (a `map[string]any`) is set as `act`, and `Extra`
  is merged last. The comment says "a signed JWT", not "an ID token".
- `internal/testutil/env.go`: `CIVIL_OS_GATEWAY_AUDIENCE: civil-os`.

**1.2** `feat: read the gateway's audience and access-token settings`

- `services/gateway/config.go`:
  - `AUDIENCE` is required.
  - `ALLOWED_CLIENT_IDS` is optional, and unset or `[]` means any client (F2).
  - `REQUIRE_JWT_ACCESS_TOKEN` parses `true` or `false`, defaults to `false`, and any
    other value is an error.
  - `Config` gains `Audience` and `RequireJWTAccessToken`.
- `config_test.go`, from the spec's config cases:
  - a missing `AUDIENCE` stops startup;
  - a missing or empty `ALLOWED_CLIENT_IDS` is accepted;
  - `REQUIRE_JWT_ACCESS_TOKEN=yes` stops startup;
  - the shared-env test still reads only gateway names.

**1.3** `feat!: authenticate API calls with access tokens for civil-os's audience`

- `services/gateway/auth.go`:
  - `RequireAuth(cfg AuthConfig, logger)` (F1). An empty audience is an error, like an
    empty auth server.
  - The spec's checks run in order: verify, then type (F3), audience, client, subject,
    actor. Each failure gives 401, and logs a `DEBUG` line with `reason`, never the token.
  - After the checks, it decodes the raw claims into a map and builds `Claims` (F4):
    - `client_id`: `azp`, then `client_id`, then `""`.
    - `scopes`: a string split on spaces, an array kept, missing gives `[]`.
    - `roles` and `entitlements`: a string becomes one item, an array of strings is
      kept, and missing gives `[]`. An array with any non-string entry gives `[]`, the
      claim goes into `Extra`, and a `DEBUG` line is logged.
    - `Extra`: every claim except the named fields and the spec's protocol claims, which
      are two package-level sets so the tests can list them.
  - The audience failure's body becomes "Unauthorized: Token is not for this API".
- `services/gateway/main.go`: passes `AuthConfig` from `Config`.
- `services/gateway/auth_test.go`: the spec's table, one subtest per row. The never-logs
  test covers every new failure (wrong audience, client, type, subject, actor) and greps
  the logs for the token's signature.
- The harness and the other test files move to `testAudience` (F1).

**1.4** `feat: give the policy the caller's client, scopes, roles, entitlements and claims`

- `services/gateway/authz.go`: `callerInput` adds `client_id`, `scopes`, `roles`,
  `entitlements` and `claims`, with `[]`, `""` and `{}` for missing values. The existing
  five fields don't change.
- `authz_test.go` `TestAuthzInput`, from the spec's policy-input cases:
  - `scope` as a string, an array, or missing;
  - `roles` and `entitlements` as an array, as one string, missing, or as SCIM objects
    (which land in `claims`);
  - `claims` holding `name` and a nested custom claim, with no protocol claims and no
    named fields;
  - no extra claims giving `{}`.
- The default policy's `opa test` suite (`mise run test:policy`) still passes unchanged,
  which shows a v0.8.0-shaped policy keeps working.

**1.5** `fix: stop forwarding credentials to the tile server`

- `main.go`'s proxy `Director` deletes `Authorization` and `Cookie`.
- `TestTileProxy` (or a new sibling): the test tile backend sees neither header, and still
  gets `X-Forwarded-Host`, `X-Forwarded-Proto` and `X-Real-IP`.

**1.6** `build: issue civil-os access tokens in the local stack`

- `dev/dex.yaml`: the `civil-os` static client (F8), with a comment on its role. The
  header comment lists it.
- `compose.yaml`: the gateway gets `CIVIL_OS_GATEWAY_AUDIENCE: civil-os`.
  `ALLOWED_CLIENT_IDS` stays, with a comment that it now checks `azp`.
- `dev/token.sh`: asks for the audience scope, and prints `access_token`. Its comment and
  errors say "access token".
- `mise.toml`: the `up` banner's scope line and wording (F6).
- `test/e2e/smoke_test.go`:
  - `login` asks for the audience scope and returns `access_token`. Its comment says so.
  - A new case gets a token without the audience scope and expects 401 from an
    authenticated RPC.

**1.7** `docs: describe access-token authentication`

- `README.md`:
  - The quickstart's `curl` asks for the audience scope and reads `access_token`.
  - The comment by `TOKEN=$(mise run token)` says "access token".
  - A new "Tokens" section: what the gateway checks, the three settings, the Dex setup
    (`trustedPeers` and the scope), and the limitation with Dex.
- `docs/architecture.md`:
  - The gateway's row says it validates OAuth 2.0 access tokens.
  - The configuration table: `AUDIENCE`, `REQUIRE_JWT_ACCESS_TOKEN`, and the new meaning
    of `ALLOWED_CLIENT_IDS`, which is no longer required.
  - The policy-input section and its JSON gain `client_id`, `scopes`, `roles`,
    `entitlements` and `claims`, with the named-field and protocol-claim lists and the
    SCIM-object rule.
- `CLAUDE.md`: no change. Its `mise run token` line already says "bearer token".

**Checks (in the PR description):**

- `mise run check` (build, vet, buf lint, unit and handler tests): passing.
- `mise run test:policy`: passing, with the default policy unchanged.
- `mise run lint`: passing.
- `go test -count=1 ./services/gateway/... -run 'RequireAuth|Authz|TileProxy|Config|RequestLog' -v`:
  the new subtests are listed by name.
- **The new tests fail on `main`.** `auth_test.go`, `authz_test.go` and `config_test.go`
  from the branch, run against `main`'s gateway code in a worktree, fail to compile
  (new signature) or fail. The PR states which, without pasting full output.
- **e2e**, in the `civil-os-e2e` project, after the owner stops the default stack:
  1. `docker compose -p civil-os-e2e up --build --wait --wait-timeout 300`
  2. `go test -count=1 -tags e2e ./test/e2e/...`: passing, including the new 401 case.
  3. `TOKEN=$(mise run token)` decodes to a token with `aud` containing `civil-os` and
     `azp` `civil-os-dev`, and the README's quickstart `curl` calls succeed with it.
  4. A token from the old scope (`openid email profile`) gets 401 from a quickstart call.
  5. `docker compose -p civil-os-e2e down -v`. The owner then restarts the default stack.

  Each step runs as its own command.
- **Secret denylist:** the tree has no deployment names. The CI job checks this, and a
  local `git grep` for the new Dex client's comment confirms it has only synthetic values.

**Acceptance (in the PR description):** spec § Acceptance:

- the `mise run token` and quickstart steps above;
- `docs/architecture.md` and `README.md` describe access tokens and the audience setting.

The Record Keeper step waits for Record Keeper's change (F7), and the PR says so.

## After this plan

1. **The v0.9.0 release.** release-please opens its release PR after this merges. The
   owner merges it when ready.
2. **OpenCAMA Record Keeper** (its own repo and intent): it asks for the civil-os audience
   scope and sends the `access_token`. Then the spec's Record Keeper acceptance step runs
   against the local stack.
3. **Deployments** (the deployment repos, not civil-os) follow the spec's upgrade order:
   - the issuer's `civil-os` client with `trustedPeers`;
   - Record Keeper's release with the audience scope;
   - then civil-os v0.9.0 with `CIVIL_OS_GATEWAY_AUDIENCE` set.
4. **Agentic authentication** (`docs/agentic-authentication/intent.md`) builds on this,
   starting from the `act` refusal.

## Risks

- **A deployment upgrades civil-os before its apps ask for the audience.** Every call then
  gets 401 until the apps move over. The CHANGELOG's breaking note puts the order first,
  and a missing `AUDIENCE` stops startup, so a deployment can't upgrade by accident
  without reading it. With a rolling update, the old pods keep serving while new ones
  fail to start.
- **`ALLOWED_CLIENT_IDS` changes meaning while keeping its name.** A deployment that keeps
  its old value gets the same set of apps, now checked against `azp`. If an issuer leaves
  `azp` out when there's a single audience, which OpenID Connect allows, and also sets no
  `client_id`, every token is refused while the list is set. Dex always sets `azp` with
  the cross-client scope. The README says to unset the list if the issuer sends neither
  claim.
- **Claims a policy reads from `claims` are whatever the issuer sends.** They aren't
  normalized. The docs say only named fields have fixed types.
- **ID tokens with the audience are still accepted with Dex** (spec § Limitation with
  Dex). This is the accepted trade-off. No code mitigates it.
- **Tests that build tokens by hand.** Any test that doesn't go through `testutil.Token`
  would miss the new audience. A `git grep` for `Bearer ` across test files during 1.3
  finds them.

## Departures during implementation

| Date | Where | Departure | Why |
|---|---|---|---|
| 2026-12-02 | 1.1, `testutil` | `TokenOptions` also gained `NoSubject` and `Roles`/`Entitlements` as `any`. | The "no `sub`" row needs a token without one, because `Subject` defaults to `test-user`. The SCIM-object cases need non-string values. |
| 2026-12-02 | 1.3, `auth.go` | A `scope` array with a non-string entry gives `scopes: []` and a `DEBUG` line, and isn't copied into `claims`. | The spec doesn't cover this case. The policy still sees a list, as it does for `roles`. |
| 2026-12-02 | Checks, e2e | The owner didn't need to stop the default stack. | No compose project was running, and ports 8080 and 5556 were free. The run used the separate `civil-os-e2e` project as planned, and was torn down with `down -v`. |

## Verification summary

| Spec item | Where |
|---|---|
| Audience required and checked | 1.2 config tests; 1.3 `auth_test` rows; e2e 401 case |
| `ALLOWED_CLIENT_IDS` optional, checked against `azp` / `client_id` | 1.2; 1.3 rows |
| `REQUIRE_JWT_ACCESS_TOKEN` and `typ` | 1.2; 1.3 rows |
| `sub` required; `act` refused | 1.3 rows |
| No token in logs on any failure | 1.3 never-logs test |
| Policy input: `client_id`, `scopes`, `roles`, `entitlements`, `claims` | 1.4 `TestAuthzInput` |
| Existing policies unaffected | 1.4 `test:policy` |
| Tile proxy drops `Authorization` and `Cookie` | 1.5 |
| Local stack, `mise run token`, e2e use access tokens | 1.6; e2e run |
| README and architecture describe it | 1.7 |
| v0.9.0, breaking, with upgrade steps | PR title and `BREAKING CHANGE:` footer; release PR |
| Record Keeper signs in with an access token | After this plan, step 2 |

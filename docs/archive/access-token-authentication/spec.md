# Spec: authenticate API calls with access tokens, not ID tokens

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-02 |
| **Status** | Draft. Decisions chosen by the owner on 2026-12-02. |
| **Intent** | [`intent.md`](intent.md) |

This spec covers how the gateway authenticates API calls and tile requests: which tokens
it accepts, what it checks, what it gives the authorization policy, and how the local
stack, tests and docs change. The order of the work goes in `plan.md`, written after this
spec is accepted.

## Problem

From the intent: the gateway accepts an OpenID Connect ID token, sent as
`Authorization: Bearer <token>`, if its signature, issuer and expiry are valid and its
`aud` is one of `CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS` (`services/gateway/auth.go`). The
audience is the client application, not civil-os, so the gateway trusts any token issued
to any listed client, for any purpose.

### What Dex issues

The local stack's issuer is Dex. Its tokens were checked directly against Dex v2.45.1
(password grant, 2026-12-02):

| Scope requested | `access_token` | `id_token` |
|---|---|---|
| `openid email profile groups` | JWT. Header `alg`, `kid`, no `typ`. `aud: "app"`, `email`, `email_verified`, `name`, `sub`, `at_hash` | The same header and the same claims |
| the above plus `audience:server:client_id:civil-os` | `aud: ["civil-os", "app"]`, `azp: "app"`, the same identity claims | The same |

So Dex can issue tokens whose audience is civil-os, through its cross-client trust: a
`civil-os` client lists each calling app in `trustedPeers`, and the app asks for scope
`audience:server:client_id:civil-os`. But Dex's access tokens and ID tokens can't be
told apart. Neither sets the RFC 9068 header `typ: at+jwt`, and both carry the same
claims. With Dex, the gateway can check the audience, but not the token's kind.

## Decisions

| Question (from the intent) | Decision |
|---|---|
| Token format | **JWTs only**, verified locally against the issuer's JWKS, as today. Opaque tokens and token introspection (RFC 7662) are out of scope. |
| Audience | **New required `CIVIL_OS_GATEWAY_AUDIENCE`.** A token's `aud` must contain it. |
| Client check | **`CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS` keeps its name and becomes optional.** When set, the token's `azp`, or `client_id` if it has no `azp`, must be in the list. A token with neither is refused. When unset, any client is accepted. |
| Telling access tokens from ID tokens | **New `CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN`, default `false`.** When `true`, the token's JOSE header must have `typ` `at+jwt` or `application/at+jwt` (RFC 9068 §2.1). Dex doesn't set it, so with Dex this stays off. Then an ID token requested with civil-os's audience is still accepted. See [Limitation with Dex](#limitation-with-dex). |
| Identity claims | **From the token only.** `sub` is required. `email`, `email_verified`, `preferred_username` and `groups` are empty when missing. There's no userinfo call. |
| Registered claims for the policy | **`scope`, `client_id`, `roles` and `entitlements` become named caller fields**: `input.caller.scopes`, `input.caller.client_id`, `input.caller.roles` and `input.caller.entitlements`. `roles` and `entitlements` are registered next to `groups` (RFC 9068 §7.2.1.1), and policies are their natural reader. |
| Other claims for the policy | **`input.caller.claims`**: an object with every claim that isn't a named field or a protocol claim. That includes the OpenID Connect profile claims without a named field (`name`, `given_name`, `locale` and so on). See [Policy input](#policy-input). |
| Scopes | **Nothing is required.** Dex tokens carry no `scope` claim. Policies can use `input.caller.scopes` later. |
| `act` (delegation) | **A token with an `act` claim is refused** (401), until delegation is specified. See [Actor claims](#actor-claims). |
| Tile proxy | **The gateway stops forwarding `Authorization` to the tile server.** The tile server doesn't use it. |
| Transition | **A hard switch.** The release that ships this needs `CIVIL_OS_GATEWAY_AUDIENCE` and stops accepting tokens without it. See [Upgrading](#upgrading). |
| Versioning | **A minor release (v0.9.0) marked breaking**, through a `feat!:` commit. civil-os is pre-1.0. The CHANGELOG's breaking note carries the upgrade steps. |

## Design

### Configuration

| Variable | Required | Meaning |
|---|---|---|
| `CIVIL_OS_GATEWAY_AUTH_SERVER` | yes | Unchanged: the issuer. |
| `CIVIL_OS_GATEWAY_IDP_HOST` | yes | Unchanged: where the gateway fetches the issuer's keys. |
| `CIVIL_OS_GATEWAY_AUDIENCE` | **yes (new)** | civil-os's audience, as the issuer writes it in `aud`. With Dex, the ID of the `civil-os` client. Empty or unset stops startup, as an empty `AUTH_SERVER` does today. |
| `CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS` | **no (was yes)** | A JSON array of client IDs, checked against `azp` or `client_id`. Unset or empty means any client. An invalid value still stops startup. |
| `CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN` | no | `true` or `false` (default). Any other value stops startup. |

`ALLOWED_CLIENT_IDS` keeps its name but changes meaning: it used to list accepted
audiences. In an upgraded deployment that keeps its old value, it now limits which apps
may call. That is the same set of apps as before, so no change is needed.

### Verification

For each request with `Authorization: Bearer <token>`, in this order. Any failure gives
401 with the existing response bodies:

1. **Signature, issuer, expiry and algorithm (RS256)**, as today, through go-oidc's
   verifier with `SkipClientIDCheck`.
2. **Type**, only if `REQUIRE_JWT_ACCESS_TOKEN` is `true`: the header's `typ`, compared
   case-insensitively, is `at+jwt` or `application/at+jwt`.
3. **Audience:** `aud` (a string or an array) contains `AUDIENCE`.
4. **Client**, only if `ALLOWED_CLIENT_IDS` is set: `azp`, or `client_id` when `azp` is
   missing or empty, is in the list.
5. **Subject:** `sub` is a non-empty string.
6. **No actor:** the token has no `act` claim.

The 401 bodies keep today's wording. For a wrong audience, the old "Unrecognized client
application" becomes "Unauthorized: Token is not for this API". Each failure is logged at
`DEBUG` with its reason (`audience`, `client`, `type`, `subject`, `actor`), never with the
token.

### Policy input

`input.caller` gains five fields:

```json
{
  "caller": {
    "sub": "…",
    "email": "…",
    "email_verified": true,
    "preferred_username": "…",
    "groups": ["…"],
    "roles": ["…"],
    "entitlements": ["…"],
    "client_id": "record-keeper",
    "scopes": ["openid", "email"],
    "claims": { "name": "…", "department": "…" }
  },
  "request": { "…": "unchanged" }
}
```

| Field | Source | When missing |
|---|---|---|
| `roles` | `roles` (RFC 9068 §7.2.1.1): an array of strings, or one string taken as a one-item array | `[]` |
| `entitlements` | `entitlements`, read the same way as `roles` | `[]` |
| `client_id` | `azp`, or `client_id` if there's no `azp` | `""` |
| `scopes` | `scope`, split on spaces (RFC 8693 §4.2). An array `scope`, which some providers send, is taken as it is. | `[]` |
| `claims` | Every claim that isn't a named field or a protocol claim, as the token has it (numbers, objects and arrays kept) | `{}` |

**Named fields**, which aren't repeated in `claims`: `sub`, `email`, `email_verified`,
`preferred_username`, `groups`, `roles`, `entitlements`, `scope`, `azp` and `client_id`.
These are the fields v0.8.0 already gave the policy, plus the registered claims about
the caller's access (`scope`, `client_id`, `roles`, `entitlements`). The other standard
profile claims stay in `claims`: they describe the person, and policies rarely need them.

SCIM (RFC 7643) allows `roles` and `entitlements` entries to be objects (`value`,
`display`, `type`, `primary`). If either claim has any entry that isn't a string, the
named field is `[]`, the claim goes into `claims` as the token has it, and the gateway
logs that at `DEBUG`. A policy that needs those objects reads them from `claims`.

**Protocol claims**, which aren't passed to the policy at all. They are about the token,
not the caller, and the gateway has already checked the ones that matter:

- RFC 7519: `iss`, `aud`, `exp`, `nbf`, `iat`, `jti`
- OpenID Connect Core: `nonce`, `auth_time`, `at_hash`, `c_hash`, `acr`, `amr`, `sid`
- RFC 9068 and RFC 8693: `act`, `may_act`, `cnf`

Everything else goes in `claims`, including standard OpenID Connect profile claims such
as `name` that have no named field. A policy reads them as `input.caller.claims.name`.
`act` never reaches the policy, because tokens that carry it are refused.

The existing fields keep their types and their rules for missing values (`groups` is
`[]`). Policies written for v0.8.0 keep working unchanged. The default policy doesn't
change.

### Actor claims

RFC 8693's `act` claim says that one party (`act.sub`, for example an agent) acts for the
subject (`sub`). If the gateway ignored it, a policy would treat an agent's token as the
user's own, and the request log would show the user. Until a spec decides how delegation
is shown to the policy and logged, the gateway refuses such tokens. Dex doesn't issue
`act`. Supporting it is a separate intent
([`docs/agentic-authentication/intent.md`](../../agentic-authentication/intent.md)).

### Limitation with Dex

With `REQUIRE_JWT_ACCESS_TOKEN` off, an ID token that carries civil-os's audience is
accepted, because Dex gives it the same claims as the access token. This is still
narrower than today:

- Only tokens an app requested for civil-os, with the audience scope, are accepted.
  Today, any token issued to a listed app is.
- A token for a different audience gets 401.

A deployment whose issuer sets `typ: at+jwt` (RFC 9068) turns the setting on, and ID
tokens then get 401. The intent's criterion "a request with an ID token gets 401" holds
only in that case. The README and `docs/architecture.md` say so.

### Tile proxy

The proxy's `Director` deletes the `Authorization` header (and `Cookie`, which the
gateway doesn't use either) before forwarding to the tile server.

### Request log

No change. `enduser.id` and the email still come from `sub` and `email`. `client_id` isn't
added to the log line in this spec.

## Local stack, tests and docs

- **`dev/dex.yaml`:** a new `civil-os` static client, with no redirect URIs, a throwaway
  secret, and `trustedPeers: [civil-os-dev, record-keeper-dev]`.
- **`compose.yaml`:** the gateway gets `CIVIL_OS_GATEWAY_AUDIENCE: civil-os` and keeps
  `ALLOWED_CLIENT_IDS: '["civil-os-dev", "record-keeper-dev"]'`, now checked against
  `azp`.
- **`dev/token.sh`** (`mise run token`): asks for
  `scope=openid email profile groups audience:server:client_id:civil-os` and prints the
  `access_token`. Its comment and error messages say "access token".
- **`test/e2e`:** `login` asks for the same scope and returns the `access_token`. A new e2e
  case asks without the audience scope and expects 401 from the gateway.
- **`internal/testutil/oidc.go`:** `TokenOptions` gains `AuthorizedParty`, `ClientID`,
  `Scope`, `Type` (the JOSE `typ`, default `JWT`), `Actor` and `Extra` (more claims).
  `Token` stays the minting function, and its comment no longer says "ID token".
  `internal/testutil/env.go` sets `CIVIL_OS_GATEWAY_AUDIENCE`.
- **`README.md`:** the quickstart gets an access token, with the audience scope. A short
  "Tokens" section covers what the gateway checks, the three settings, the Dex setup
  (`trustedPeers` and the scope), and the [Limitation with Dex](#limitation-with-dex).
- **`docs/architecture.md`:**
  - The gateway's row says it validates OAuth 2.0 access tokens.
  - The configuration table gets the new variables and the new meaning of
    `ALLOWED_CLIENT_IDS`.
  - The policy input section gets `client_id`, `scopes`, `roles`, `entitlements` and `claims`, and the two claim
    lists.
- **CHANGELOG:** release-please writes it from the `feat!:` commit. Its `BREAKING CHANGE:`
  footer carries the [upgrade steps](#upgrading) in short.

## Upgrading

A deployment moves over with no downtime if it goes in this order:

1. **Issuer.** Register civil-os's audience. With Dex, add a `civil-os` static client
   whose `trustedPeers` lists every app that calls civil-os.
2. **Apps.** Each app asks for the audience (with Dex, scope
   `audience:server:client_id:civil-os`) and sends the access token. The gateway that is
   running accepts these tokens, because their `aud` still contains the app's own ID.
3. **civil-os.** Upgrade to v0.9.0 with `CIVIL_OS_GATEWAY_AUDIENCE` set. Keep
   `ALLOWED_CLIENT_IDS` to limit callers to those apps, or unset it.

Apps that skip step 2 get 401 after step 3.

## Testing

### Unit tests (`services/gateway/auth_test.go`, `authz_test.go`, `config_test.go`)

Using `testutil.Issuer`:

| Case | Expect |
|---|---|
| `aud` is `[civil-os, app]`, `azp` `app`, in the allowed list | 200, and the caller has `client_id` `app` |
| `aud` is `civil-os` alone (a string) | 200 |
| `aud` is `app` only (today's ID token) | 401 |
| `aud` is another API | 401 |
| `azp` not in `ALLOWED_CLIENT_IDS` | 401 |
| No `azp`, and `client_id` in the list | 200 |
| No `azp` and no `client_id`, with the list set | 401 |
| No `azp` and no `client_id`, with the list unset | 200, and `client_id` is `""` |
| `typ` `JWT` with `REQUIRE_JWT_ACCESS_TOKEN=true` | 401 |
| `typ` `at+jwt`, and `application/AT+JWT`, with the setting on | 200 |
| No `sub` | 401 |
| An `act` claim | 401 |
| Expired, wrong issuer, bad signature | 401, as today |

Policy input:

- `scope: "openid email"` becomes `["openid", "email"]`, a `scope` array is kept, and no
  `scope` gives `[]`.
- `roles` and `entitlements` as arrays are kept, as one string become a one-item array,
  and when missing give `[]`. An array of SCIM objects gives `[]` and appears in
  `claims` under its own name.
- `claims` holds `name` and a custom claim (an object), and leaves out every protocol
  claim and named field.
- No extra claims gives `claims: {}`.
- A v0.8.0-shaped input still evaluates the same with the default policy.

Config:

- A missing `AUDIENCE` stops startup.
- A missing `ALLOWED_CLIENT_IDS` is accepted.
- `REQUIRE_JWT_ACCESS_TOKEN=yes` stops startup.

Tile proxy: a test backend gets no `Authorization` and no `Cookie` header.

Logging: the existing check that tokens are never logged covers every new failure path.

### e2e (`test/e2e`, local stack)

- The existing suite passes with `login` returning the access token.
- A token without the audience scope gets 401.

### Acceptance

- `TOKEN=$(mise run token)` and the README's quickstart calls succeed against the local
  stack.
- Record Keeper's dev server, configured to request the audience scope, signs in and
  loads parcels and tiles through the local gateway.
- `docs/architecture.md` and `README.md` describe access tokens and how to set the
  audience.

## Out of scope

- Opaque tokens and introspection.
- Userinfo lookups.
- Delegation and agent identities (`act`, token exchange):
  [`docs/agentic-authentication/intent.md`](../../agentic-authentication/intent.md).
- Changing the issuer, or a deployment's issuer configuration beyond the steps above.
- Client applications outside this repo. They follow the upgrade steps.
- Authorization rules, and the default policy.
- Authentication between the gateway and its backends.

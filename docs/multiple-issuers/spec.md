# Spec: accept tokens from more than one issuer

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft. Started without an intent, at the owner's request: the brainstorm on 2026-12-10 stands in for one. |
| **Intent** | None |

This spec covers how the gateway trusts any number of OAuth 2.0 issuers at once: how
they're configured, how a token is matched to its issuer, what the policy and the
request log see, and how apps find the issuers. The order of the work goes in
`plan.md`, written after this spec is accepted.

## Problem

Deployments need users from more than one directory. The first case is a jurisdiction
whose staff sign in through its employee directory, while members of the public sign in
through a separate customer identity platform. Others will follow: another agency's
staff, a vendor, or machine clients with an issuer of their own. All of them need to call
the same civil-os instance.

The gateway trusts exactly one issuer (`services/gateway/auth.go`):

- **Config.** `CIVIL_OS_GATEWAY_AUTH_SERVER`, `IDP_HOST`, `AUDIENCE`,
  `ALLOWED_CLIENT_IDS` and `REQUIRE_JWT_ACCESS_TOKEN` each describe one issuer.
- **Keys.** The key set URL is built as `"http://" + IDP_HOST + "/keys"`. That's Dex's
  path, over plain HTTP. Most providers publish their keys elsewhere (for example
  `/discovery/v2.0/keys` or `/protocol/openid-connect/certs`), and only over HTTPS.
- **Algorithms.** Only `RS256` is accepted.
- **Discovery.** `InstanceService.GetInstanceMetadata` returns one `auth_issuer_url`.
- **Policy.** `input.caller` doesn't say which issuer vouched for the caller, and `sub`
  is only unique within one issuer.
- **Default policy.** It lets any authenticated caller do anything except admin calls,
  and grants admin to anyone with the `civil-os-admins` group. With a second issuer
  trusted, every user of that issuer could write. Anyone who could put that group name
  in a token from it would be an admin.

## Decisions

All chosen by the owner on 2026-12-10.

| Question | Decision |
|---|---|
| How many issuers | **Any number, all treated the same.** civil-os gives no issuer, `id` or kind of user (staff, customers or any other) a meaning of its own. Who may do what is decided by each deployment's policy. |
| Telling issuers apart | **Only through the policy.** The gateway tells the policy which issuer vouched for the caller. There's no per-issuer trust setting in the config. |
| Claim mapping | **None.** Each deployment's policy reads each issuer's claims as they come (`groups`, `roles`, `claims`). |
| Token format | **JWTs only**, as now. No opaque tokens or introspection (RFC 7662). |
| Adding issuers | **Static**, from deploy-time config. No API to add or change them. |
| Apps | Most apps use one issuer, and some use several. Record Keeper uses one. Apps find the issuers through `GetInstanceMetadata`, which lists every issuer. None are hidden. |
| Matching a token to an issuer | **By its `iss`, exactly.** The gateway reads `iss` without trusting it, picks the configured issuer whose URL is equal, and verifies the token with that issuer's keys, algorithms, audience and client list only. An unknown `iss` is a 401. No wildcards and no prefix matches. |
| Naming an issuer | **A short `id`** chosen by the deployment, used by the policy, the request log and `GetInstanceMetadata`. The URL stays in config. |
| The primary issuer | **The first in the list.** `auth_issuer_url` keeps returning its URL, so apps written for one issuer keep working. |
| Keys | **Resolved and fetched for every issuer at startup.** An issuer's `jwks_url` is a full URL. When it's unset, the gateway reads `jwks_uri` from the issuer's discovery document. Either way, the gateway fetches each issuer's key set before it serves, and stops with an error if any issuer's can't be resolved or fetched. Nothing is looked up lazily. |
| Starting without an issuer | **`CIVIL_OS_GATEWAY_REQUIRE_ISSUERS_AT_STARTUP`, default `true`.** Set to `false`, an issuer that can't be resolved or fetched is logged and retried in the background, and the gateway starts anyway. Only network failures are relaxed: config errors always stop startup. |
| Algorithms | **Per issuer**, defaulting to `RS256`. |
| The old variables | **Kept, not deprecated.** They describe a single issuer. `IDP_HOST`, the only one that names a host, is replaced by `JWKS_URL`, a full URL. That's a breaking change. |
| The default policy | **Unchanged, and refused with more than one issuer.** With two or more issuers the gateway won't start unless `CIVIL_OS_GATEWAY_POLICY_DIR` is set, so every multi-issuer deployment must say what each issuer's callers may do. |
| Linking users to records | **Out of scope.** No record refers to a user. |
| Versioning | **`feat!:`**, because of `IDP_HOST`. A one-issuer deployment changes one variable. Everything else only adds. |

## Design

### Configuration

#### Several issuers: `CIVIL_OS_GATEWAY_AUTH_ISSUERS`

A JSON array of issuers. The ids, names and URLs below are examples only:

```json
[
  {
    "id": "employees",
    "display_name": "Employees",
    "issuer": "https://idp-a.example.com",
    "jwks_url": "http://idp-a.internal:5556/keys",
    "audience": "civil-os",
    "allowed_client_ids": ["records-app"]
  },
  {
    "id": "public",
    "display_name": "Residents",
    "issuer": "https://login.example.org/",
    "audience": "api://civil-os",
    "algorithms": ["RS256", "ES256"],
    "require_jwt_access_token": true
  },
  {
    "id": "partner-agency",
    "issuer": "https://sso.partner.example.net",
    "audience": "civil-os"
  }
]
```

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | Lowercase letters, digits and `-`, 1–32 characters, starting with a letter. Unique. Shown to the policy, the log and apps. |
| `display_name` | no | For an app's sign-in choice. Defaults to `id`. |
| `issuer` | yes | Compared exactly with a token's `iss`, after the scheme rule that `AUTH_SERVER` uses today (a bare host means `https://`). Unique. |
| `jwks_url` | no | The full URL of the issuer's key set, `http://` or `https://`, for example an in-cluster address. When unset, see [Keys](#keys). |
| `audience` | yes | A token's `aud` must contain it. |
| `algorithms` | no | The signing algorithms accepted for this issuer, from `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`, `ES256`, `ES384`, `ES512` and `EdDSA`. Default `["RS256"]`. |
| `allowed_client_ids` | no | As `ALLOWED_CLIENT_IDS` today, for this issuer only. |
| `require_jwt_access_token` | no | As `REQUIRE_JWT_ACCESS_TOKEN` today, for this issuer only. Default `false`. |

The third issuer sets only the required fields.

There's no limit on the number of issuers. Each one costs a key cache, a key set fetch
at startup and, without a `jwks_url`, a discovery request before it.

#### One issuer: the old variables

| Variable | Change |
|---|---|
| `CIVIL_OS_GATEWAY_AUTH_SERVER` | None. |
| `CIVIL_OS_GATEWAY_JWKS_URL` | **New**, optional: the full key set URL. When unset, the key set comes from discovery, as for a listed issuer. |
| `CIVIL_OS_GATEWAY_IDP_HOST` | **Removed.** If it's set, startup stops with a message naming `JWKS_URL`, as with the earlier `CIVIL_*` renames. The old value `dex:5556/dex` becomes `http://dex:5556/dex/keys`. |
| `CIVIL_OS_GATEWAY_AUDIENCE`, `ALLOWED_CLIENT_IDS`, `REQUIRE_JWT_ACCESS_TOKEN` | None. |

Together they make one issuer with `id` `default` and algorithm `RS256`. A one-issuer
deployment that needs other algorithms or a different `id` uses `AUTH_ISSUERS` with a
single entry.

#### Startup checks

| Variable | Required | Meaning |
|---|---|---|
| `CIVIL_OS_GATEWAY_REQUIRE_ISSUERS_AT_STARTUP` | no | `true` (default) or `false`. Any other value stops startup. It applies to every issuer, whether set by `AUTH_ISSUERS` or by the one-issuer variables. See [Starting without an issuer](#starting-without-an-issuer). |

#### Startup errors

Startup stops, naming the problem, when:

- `AUTH_ISSUERS` doesn't parse, has an unknown field, or is an empty list;
- an `id` or `issuer` repeats, an `id` is invalid, or an algorithm is unknown;
- `AUTH_ISSUERS` is set together with any of the one-issuer variables;
- neither `AUTH_ISSUERS` nor `AUTH_SERVER` is set;
- there's more than one issuer and `CIVIL_OS_GATEWAY_POLICY_DIR` is unset;
- an issuer's key set can't be resolved or fetched ([Keys](#keys)), unless
  `REQUIRE_ISSUERS_AT_STARTUP` is `false`.

A JSON variable matches the existing `ALLOWED_CLIENT_IDS`, and works as a Helm value
or a ConfigMap entry. The Helm chart (charts repo) needs a follow-up.

### Keys

At startup, before the gateway serves anything, it resolves every issuer, concurrently:

1. **Find the key set URL.** That's `jwks_url` when it's set. Otherwise the gateway
   fetches `<issuer>/.well-known/openid-configuration` and reads `jwks_uri`. The
   document's `issuer` must equal the configured `issuer` (OpenID Connect Discovery
   §4.3).
2. **Fetch the key set.** It must parse as a JWK set and hold at least one signing key
   for one of the issuer's `algorithms`. It seeds that issuer's key cache.

Each request has a timeout and a few retries, so startup time stays bounded however
many issuers there are and whatever state they're in
([`../idp-startup-resilience/intent.md`](../idp-startup-resilience/intent.md)). If any
issuer fails either step, startup stops. The error lists every issuer that failed, with
its `id`, the URL and the reason.

After startup:

- Each issuer keeps its own key cache (go-oidc's remote key set), refreshed when a
  token names a `kid` it doesn't have, so key rotation needs no restart.
- If a refresh fails, only that issuer's tokens are affected. They get a 401 and a log
  line naming the issuer, and the other issuers keep working.
- The key set URL isn't re-resolved while the gateway runs. Changing it takes a
  restart.

**Consequence:** by default, a gateway can't start while any trusted issuer is down. Pods that are
already running carry on, but a restart, a rollout or a scale-up during one issuer's
outage fails for every user, not just that issuer's. This is chosen deliberately: a
misconfigured or unreachable issuer is caught when it's deployed, not when its first
user signs in. The startup error and the readiness probe make the cause plain. A
deployment that prefers availability turns the check off.

#### Starting without an issuer

With `CIVIL_OS_GATEWAY_REQUIRE_ISSUERS_AT_STARTUP=false`, the startup steps are the
same, but a failure doesn't stop the gateway:

- Each failed issuer is logged at `ERROR` with its `id`, the URL and the reason, and
  the gateway starts and reports ready.
- Until it's resolved, that issuer's tokens get a 401, logged with reason
  `issuer-unavailable` and the issuer's `id`. Other issuers work normally.
- The gateway retries each failed issuer in the background, with exponential backoff
  capped at one minute, repeating both steps. Once both succeed, the issuer works,
  and the gateway logs it at `INFO`. No restart is needed.
- If every issuer fails, the gateway still starts, and every token gets a 401 until
  one resolves.
- `GetInstanceMetadata` still lists every configured issuer, resolved or not, since
  the list comes from config.

Errors in the config itself (bad JSON, repeated ids, a missing policy directory and the
others above) still stop startup. The setting only relaxes failures to reach an issuer.

### Verification

For each request with `Authorization: Bearer <token>`:

1. **Pick the issuer.** Decode the payload without verifying it, and read `iss`. If
   there's no `iss`, or no configured issuer with exactly that URL, the response is
   401 `Unauthorized: Invalid or expired token`, logged with reason `issuer`.
2. **Then everything as today**, with that issuer's settings only:
   - signature (with that issuer's keys and algorithms), issuer and expiry;
   - type, if `require_jwt_access_token`;
   - audience;
   - client;
   - `sub`;
   - `act`, which is still refused.

A token signed by one issuer but naming another in `iss` fails its signature check,
because only the named issuer's keys are tried.

### Policy input

`input.caller` gains one field:

| Field | Value |
|---|---|
| `issuer` | The `id` of the issuer that vouched for the caller. Always present. With the one-issuer variables, `"default"`. |

The raw `iss` stays out of `claims`, as today. Policies use the `id`, so changing an
issuer's URL doesn't change policies.

A caller is identified by `issuer` and `sub` together. The policy docs say so: a rule
that names a `sub`, a group or an email must also check `issuer`, or a user of another
issuer could match it.

### The example policy

An example policy for several issuers, with `opa test` cases run by
`mise run test:policy`, lives in `docs/examples/policy/multiple-issuers/`. It's
written so a deployment can add issuers by editing data, not rules:

```rego
# Each trusted issuer's access. Issuers not listed are denied.
issuer_access := {
	"employees": "full",  # everything; admin services need civil-os-admins
	"public": "read",     # reads only; never admin services
}
```

Its tests cover a `full` issuer, a `read` issuer, a third listed issuer, an issuer not
listed, and a `read` caller whose token carries `civil-os-admins`, which gets no admin.

### Request log

Each request line gains `user.issuer` (the `id`) next to `user.id` and `user.email`.

### Discovery

`GetInstanceMetadataResponse` gains:

```proto
message AuthIssuer {
  // The deployment's name for the issuer.
  string id = 1;
  // For a sign-in choice.
  string display_name = 2;
  // The issuer URL, with its scheme. Append /.well-known/openid-configuration to discover its endpoints.
  string issuer_url = 3;
}

// Every issuer the gateway trusts, primary first.
repeated AuthIssuer auth_issuers = 3;
```

`auth_issuer_url` stays and is the primary (first) issuer's URL. Its description says
so and points to `auth_issuers`. The audience isn't published, because an app gets it
from its own configuration, as now. Apps pick an issuer by `id` from their own
configuration, so no `id` needs a fixed meaning.

### Local stack

The compose stack runs two issuers, so the multi-issuer path is what developers use
every day:

- The existing Dex, as `id` `local`, unchanged.
- A second Dex, `dex-alt` (`dev/dex-alt.yaml`), as `id` `local-alt`, with one static
  user and a client. The gateway waits for both to be healthy, since it fetches both
  key sets at startup.
- The gateway uses `AUTH_ISSUERS` with both, and mounts the example policy (with
  `local` as `full` and `local-alt` as `read`) as `POLICY_DIR`.
- `mise run token` prints a token from `local`, as now. `mise run token local-alt`
  prints one from the second issuer.

## Testing

### Unit tests (`services/gateway`)

- **Config:** a valid list of three issuers; every startup error above; the one-issuer
  variables make one issuer `default`; `IDP_HOST` stops startup with the message about
  `JWKS_URL`.
- **Keys:**
  - discovery fills in `jwks_uri` when `jwks_url` is unset;
  - each issuer's key set is fetched at startup, with or without `jwks_url`;
  - startup stops, within the time bound, for: an unreachable discovery document, one
    without `jwks_uri`, one whose `issuer` differs from the configured one, an
    unreachable key set, one that doesn't parse, and one with no key for the issuer's
    algorithms;
  - with several issuers failing, the error names each of them;
  - after startup, a failed refresh for one issuer doesn't affect the others;
  - with `REQUIRE_ISSUERS_AT_STARTUP=false`: a failed issuer is logged and the gateway
    starts; its tokens get a 401 with reason `issuer-unavailable`; others work; once
    the issuer becomes reachable, a background retry resolves it and its tokens are
    accepted without a restart; config errors still stop startup; an invalid value
    for the variable stops startup.
- **Verification**, with three `testutil.NewIssuer` issuers:
  - a token from each is accepted, with `caller.issuer` set;
  - an unknown `iss` and a missing `iss` are refused;
  - a token signed by one issuer that names another is refused;
  - audience, client list, token type and algorithms are checked against the matched
    issuer only;
  - an `ES256` token is accepted only by an issuer that allows it;
  - after startup, one issuer's keys becoming unreachable doesn't affect the others.
- **Policy input:** `issuer` is present and correct.
- **Request log:** `user.issuer` is logged.
- **Instance metadata:** `auth_issuers` in config order, and `auth_issuer_url` is the
  first issuer's URL.
- **Example policy:** the `opa test` cases above.

`testutil.NewIssuer` gains an option to sign with an EC key.

### e2e (local stack)

- A `local` token reads and writes.
- A `local-alt` token reads, and its write is denied with `permission_denied`.
- `GetInstanceMetadata` lists both issuers.

### Acceptance

- A one-issuer deployment upgrades by replacing `IDP_HOST` with `JWKS_URL` (or
  dropping it to use discovery), and otherwise behaves exactly as before.
- A deployment can trust any number of issuers, and its policy can tell their callers
  apart by `id`.
- A token from one issuer can never be taken for another's: not with a colliding
  `sub`, not with a copied group name, and not when signed by one issuer while naming
  another.
- Nothing in civil-os's code gives a particular issuer `id` or kind of user a meaning.

## Docs

- `docs/architecture.md`: `AUTH_ISSUERS`, `JWKS_URL` and `REQUIRE_ISSUERS_AT_STARTUP` in the config table, with
  `IDP_HOST` removed; a section on several issuers; `caller.issuer` in the policy
  input; `user.issuer` in the request log.
- The README's authentication notes, and how to get a token from each local issuer.
- The CHANGELOG's breaking note: replace `IDP_HOST` with `JWKS_URL`.
- The public proto descriptions for `auth_issuers` and `auth_issuer_url`.

## Out of scope

- Telling issuers apart in config (trust levels, per-issuer allowed services). The
  policy does this.
- Mapping claims between issuers.
- Opaque tokens and introspection.
- Adding or changing issuers at runtime.
- Hiding an issuer from apps.
- Linking users to records.
- Delegation (`act`) and agents
  ([`../agentic-authentication/intent.md`](../agentic-authentication/intent.md)). Its
  `act.iss` check would use this list of issuers.
- Record-level rules and anonymous access
  ([`../opa-authorization-v2/intent.md`](../opa-authorization-v2/intent.md)).
- The Helm chart and deployment config (charts and gitops repos).

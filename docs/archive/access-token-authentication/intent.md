# Intent: authenticate API calls with access tokens, not ID tokens

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-01 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

The gateway authenticates each request with an OpenID Connect **ID token**, sent as
`Authorization: Bearer <id_token>` (`services/gateway/auth.go`). It verifies the
signature, the issuer and the expiry, then accepts the token if its `aud` is one of
`CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS`.

An ID token tells a client application who signed in. It isn't meant to authorize calls
to an API. An access token is: its audience is the API being called. Using ID tokens
for API calls means:

- **The audience is the client, not civil-os.** The gateway can't check that a token
  was issued for civil-os. Instead it keeps a list of client applications and trusts
  any token issued to any of them. Every new client means changing that list, and a
  token issued to one of those clients for some other purpose is valid at the gateway.
- **No scopes or resource limits.** A client can't ask for a token that may only read,
  or only reach civil-os. Everything rests on identity claims.
- **Tokens travel too far.** An ID token is meant to stay with the client. Sending it to
  the API, and from there to the tile server (the tile proxy forwards the
  `Authorization` header), widens where a leaked token can be replayed.
- **It's the less common pattern for an API.** Clients built against OAuth 2.0 libraries
  expect to send an access token, and third-party integrations will expect to as well.

Everything in this repo assumes ID tokens: the gateway, `dev/token.sh`
(`mise run token`), the e2e login in `test/e2e/smoke_test.go`, `README.md` and
`docs/architecture.md`.

## Proposed outcome

1. The gateway authenticates API calls and tile requests with **OAuth 2.0 access
   tokens** whose audience is civil-os, and checks that audience.
2. The gateway no longer needs a list of trusted client applications to decide whether
   a token is meant for it.
3. The gateway still gets the caller's identity (`sub`, email, groups), so the
   authorization policy (`docs/archive/opa-authorization/spec.md`) keeps its input.
4. civil-os works with any OpenID Connect provider that can issue access tokens with
   an audience for civil-os. It doesn't depend on one product.
5. The local stack, `mise run token` and the e2e tests use access tokens.

## Success criteria

- A request with a valid access token for civil-os's audience succeeds.
- A request with an ID token, or with an access token for a different audience, gets
  401.
- The authorization policy receives the same caller fields as before.
- `mise run token` prints an access token, and the e2e tests pass with it.
- `docs/architecture.md` and `README.md` describe access tokens, and how a deployment
  sets civil-os's audience.
- Deployments can move over without downtime (see the transition question below).

## Questions for the spec

- **Token format.** JWT access tokens (RFC 9068), verified locally like ID tokens
  today? Or opaque tokens checked through token introspection (RFC 7662), which costs a
  call to the provider per request unless cached? Must civil-os support both, or require
  JWTs?
- **Audience.** One configured audience for civil-os (a new
  `CIVIL_OS_GATEWAY_AUDIENCE`)? Does `CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS` go away, or
  stay as an optional check on the client (`azp` or `client_id`)?
- **Identity claims.** Access tokens don't always carry `email` or `groups`. If a
  provider leaves them out, does the gateway call the userinfo endpoint (and cache it),
  or require providers that put them in the token?
- **Provider support.** Which providers can issue access tokens with a custom audience
  and the needed claims, and what does a deployment configure on its side? This
  decides what the local stack's issuer must do, and whether it needs replacing.
- **Scopes.** Should the gateway require a scope (for example `civil-os`), or pass
  scopes to the policy as input for later rules?
- **Transition.** Accept both ID tokens and access tokens for a while, behind a setting,
  so clients can switch one at a time? For how long, and how does a deployment turn ID
  tokens off?
- **Tile proxy.** Should the gateway stop forwarding the `Authorization` header to the
  tile server? It doesn't use it.
- **Breaking change.** Clients must change what they send. Does this count as a
  breaking change for the public API's versioning, or only for deployments?

## Out of scope

- Which OpenID Connect provider a deployment uses, and its configuration.
- Changes in client applications outside this repo. They follow once the gateway
  accepts access tokens.
- Authorization rules (`docs/archive/opa-authorization/spec.md` and its v2 intent).
- Service-to-service authentication between the gateway and its backends.

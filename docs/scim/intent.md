# Intent: civil-os as a SCIM 2.0 service provider

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-11 |
| **Status** | Draft. Depends on [`../users/intent.md`](../users/intent.md) and builds on [`../multiple-issuers/spec.md`](../multiple-issuers/spec.md). Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

With users as records ([`../users/intent.md`](../users/intent.md)), civil-os creates a
user the first time a person calls. It learns nothing more until their next call:

- **Leaving isn't seen.** An employee who leaves is disabled in their directory, but
  civil-os still holds their user as `active`. Any token they still hold keeps
  working until it expires, and their records still look like they belong to someone
  current.
- **Users can't be prepared ahead of time.** Staff can't be given access or records
  before their first sign-in.
- **Profile changes aren't seen.** Name and email changes reach civil-os only through
  the token, if at all.

Identity providers already solve this with SCIM 2.0 (RFC 7643 and RFC 7644): the
provider creates, updates and deactivates users in each app it connects to. Entra ID,
Okta, Google Workspace, Keycloak (through extensions) and others all act as SCIM
clients. civil-os doesn't provide a SCIM endpoint today.

## Proposed outcome

1. **civil-os is a SCIM 2.0 service provider** for users. It serves the endpoints that
   identity providers' SCIM clients use:
   - `ServiceProviderConfig`, `ResourceTypes` and `Schemas`;
   - `Users`, with create, read, replace, patch and delete, and list with
     `filter=userName eq "…"` and paging.
2. **Each issuer provisions its own users.** A SCIM client is tied to one configured
   issuer ([`../multiple-issuers/spec.md`](../multiple-issuers/spec.md)). The users it
   creates belong to that issuer, and it can't see or change any other issuer's users.
3. **Provisioned users match sign-ins.** A user created by SCIM is the same user the
   person gets when they first call with a token, matched by an attribute each issuer
   configures (e.g. `externalId` against the token's `sub` or `oid`).
4. **Deactivation takes effect.** `active: false` or a delete disables the user, and
   their tokens are refused from then on ([`../users/intent.md`](../users/intent.md)).
5. **It works with the main providers' SCIM clients**, tested against their documented
   behaviour, and with a SCIM client in the local stack or e2e tests.

## Questions for the spec

- **Groups.** Is the `Groups` resource in scope? The policy reads groups from the
  token today. Groups stored by SCIM would be a second source. Which wins, and does
  the policy see them?
- **Matching SCIM users to tokens.** Providers differ: Entra's `sub` is per app, and
  its stable ID is `oid`. Which SCIM attribute and which token claim match, per
  issuer? And what happens when a token arrives for a user that SCIM never created
  (create it, or refuse it for issuers that provision)?
- **How SCIM clients authenticate.** Most providers send a long-lived bearer token
  configured in the provider. Some can use OAuth client credentials. Does civil-os
  issue and store SCIM tokens per issuer (hashed, rotatable), or require a token from
  the issuer itself?
- **Where it's served.** SCIM is REST with `application/scim+json`, not Connect. Is it
  a plain HTTP handler in the gateway under `/scim/v2/<issuer id>/`, or its own
  service?
- **Which attributes are stored.** `userName`, `externalId`, `active`, `name`,
  `emails`? The users intent wants as little personal data as possible.
- **Delete:** a hard delete, a disable, or the users intent's anonymization?
- **Optional features:** `Bulk`, `ETag`s, `sort` and `changePassword`. Which are
  supported, as declared in `ServiceProviderConfig`?
- **Customer issuers.** SCIM is for staff directories in practice. Do customer issuers
  simply not use it?

## Out of scope

- civil-os as a SCIM client, pushing users to other systems.
- Provisioning anything other than users (and groups, if the spec includes them).
- Sign-up or passwords. Issuers own those.

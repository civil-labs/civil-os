# Intent: users as records, and the caller's identity in the backends

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-11 |
| **Status** | Draft, from the parking MVP brainstorm. Builds on [`../multiple-issuers/spec.md`](../multiple-issuers/spec.md). Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

civil-os knows who is calling only in the gateway. The gateway verifies the token,
gives the claims to the policy and logs `user.id`. Then it calls the database-reader
or database-writer with nothing but the trace context. No record refers to a person
who uses civil-os.

That was enough while civil-os only held public property records. It isn't for the
first domain beyond assessment, parking, or for those after it (permits, service
requests):

- **Records belong to people.** A parker's vehicles and sessions are theirs, and
  calls like "list my vehicles" or "start a session for my car" act on the caller's
  own records.
- **The backends must know the caller**, so they can scope those calls and record who
  made a change. That has to come from the gateway in a way an outside caller can't
  forge.
- **A person needs a stable ID in civil-os** that doesn't change when their issuer's
  URL changes or when they're provisioned by SCIM ([`../scim/intent.md`](../scim/intent.md)).
  `sub` is only unique within one issuer ([`../multiple-issuers/spec.md`](../multiple-issuers/spec.md)),
  so the key is the issuer and the subject together.

## Proposed outcome

1. **A `users` table, shared by every domain**, in a schema of its own (e.g.
   `identity`) rather than `core` or a domain's schema. A user has a `public_id`, the
   issuer `id` and `sub` (unique together), a status (`active`, `disabled`), and as
   little personal data as possible.
2. **Users are created on first use.** The first call that needs a user record
   creates one from the token, so no sign-up step is needed. SCIM can also create
   users ahead of time ([`../scim/intent.md`](../scim/intent.md)).
3. **The caller reaches the backends.** The gateway sends the verified caller (issuer
   `id` and `sub`, and the user's `public_id` once it's resolved) to the mesh in a
   header that it strips from every incoming request, so it can't be forged from
   outside.
4. **"My" calls are scoped in the service.** An RPC that acts on the caller's own
   records reads and writes only rows owned by the caller's user. The policy still
   decides who may call which RPC. Record-level rules in the policy stay with
   [`../opa-authorization-v2/intent.md`](../opa-authorization-v2/intent.md).
5. **A disabled user is refused.** A token whose user is `disabled` gets a 401 or 403,
   even though the token itself is valid.

## Questions for the spec

- **Personal data.** Is the email, the name, or neither copied from the token? Copied
  on every call, it goes stale only between calls but is written often. Copied once,
  it goes stale. Or is it left to SCIM and the issuer, and never stored?
- **Who resolves the user.** Does the gateway look the user up (and create it) on
  every request, a cost on calls that don't need it, or do backends resolve it only
  when a call needs it?
- **The mesh header's shape** and how backends trust it: the gateway is the only
  public entry point, but is the mesh network trusted, or does the header need
  signing or mTLS?
- **Recording who changed what.** Should writes record the user (`system_updated_by`)
  next to `trace_id` in every table, or only in the new domains' tables?
- **Deleting a person.** Privacy laws and parkers will ask for it. Is it a hard delete,
  or anonymization that keeps the rows other records need (payments for revenue
  reports)?
- **Users of more than one issuer.** One person with a staff account and a customer
  account is two users. Is that acceptable, or is linking them ever needed?
- **Machine clients.** Is a client-credentials caller (no person, e.g. a payment
  backend) a user, or a separate kind of caller? This touches
  [`../agentic-authentication/intent.md`](../agentic-authentication/intent.md).
- **Who can read users:** admins only, and through which API?
- **Schema change:** the owner generates the migration
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Out of scope

- Provisioning users from an identity provider ([`../scim/intent.md`](../scim/intent.md)).
- Passwords, sign-up or sign-in in civil-os. Issuers own that.
- Roles or groups stored in civil-os. Those come from the token, for the policy.
- Parking records themselves.

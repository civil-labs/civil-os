# Intent: authorization v2 — record rules, field hiding, anonymous callers and bundles

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-01 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

v1 ([`docs/archive/opa-authorization/spec.md`](../archive/opa-authorization/spec.md)) lets a
deployment's policy allow or deny each request by who the caller is and which RPC or
tile source they asked for. That leaves four needs:

- **Rules about the record.** A deployment may need "this caller may edit parcels in
  their district, but not others", or "researchers may read sales, but not ones flagged
  confidential". v1's policy never sees the record, so it can't decide this.
- **Hiding fields.** A deployment may want some callers to see a record without some
  of its fields, for example a parcel without its owners' names. v1 can only allow or
  deny the whole response.
- **Anonymous callers.** Public viewers shouldn't need an account to see what a
  jurisdiction already publishes. v1 still requires a token on every checked request.
  Opening the API to callers without a token exposes it to abuse, so it needs rate
  limiting that holds up before it's safe.
- **Changing policy without a deploy.** v1 reads policies from a mounted directory.
  A deployment that wants to publish policy changes on its own schedule, without a
  chart sync, needs OPA bundles.

The live-updates stream also needs the policy to decide which events each subscriber
may see (`docs/live-updates/intent.md`).

## Proposed outcome

1. A deployment's policy can decide using the record a request reads or writes, not
   only the RPC.
2. A deployment's policy can hide fields from a response, per caller, and the gateway
   removes them before the response leaves.
3. A deployment can let callers without a token reach the RPCs and tiles its policy
   allows, with rate limits that stop one source from overwhelming the service.
4. A deployment can serve its policy as an OPA bundle, which the gateway pulls and
   reloads, as well as from a mounted directory.
5. Live-update events are filtered by the same policy.

## Success criteria

- A deployment can write, and test with `opa test`, a rule that allows an edit to one
  parcel and denies it for another, for the same caller and RPC.
- A deployment can write a rule that removes a named field from a response for one
  group, and an e2e test shows the field missing for that group and present for
  another.
- With anonymous access on, a request without a token reaches the policy as a caller
  with no identity, and the policy decides. Requests from one source above the limit
  are refused before they reach civil-os's backends.
- A bundle change takes effect without restarting or redeploying the gateway, and a
  bad bundle leaves the last good policy in force, as a bad directory does in v1.
- With all of this unused, a deployment behaves exactly as under v1.

## Questions for the spec

- **Where record data comes from.** Should the gateway fetch the record and pass it in
  the input, or should the policy ask for it? Fetching costs a read per request; which
  RPCs need it, and can list and search RPCs be filtered rather than checked one by one?
- **Writes.** Is a write checked against the record as it is before the change, as it
  would be after, or both?
- **How fields are named.** Field paths in the public protos (for example
  `parcel.owners`), so a policy names them the way the API does? Does hiding apply to
  nested messages and to lists?
- **Rate limiting anonymous callers.** Cloudflare rate-limiting rules at the edge are
  the expected first layer, with DDoS protection. Is anything needed in the gateway as
  well, for deployments without Cloudflare, and how does it find the client's real IP
  address safely?
- **Anonymous and tiles.** Tiles are the heaviest requests. Do they need their own
  limits, or caching at the edge?
- **Bundles.** Signed bundles, and where they're served from (S3, or an OPA bundle
  server)? Can a deployment use a directory and a bundle together, or one at a time?
- **Logging.** With several decisions per request (the RPC, the record, fields), is one
  log line per request still enough, or does this need a separate decision log?
- **Performance.** What does a record-based check add to a read, and what's acceptable?

## Out of scope

- Authorization in the reader, the writer or the tile server. The gateway stays the
  only enforcement point.
- Authentication changes beyond letting a request through without a token.
- Row-level security in Postgres.

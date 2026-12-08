# Intent: etags that identify their record

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft, written at the owner's request to track the question. The owner may or may not take it further. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

An etag names a row's **kind** and **version**, not its record. The
`v1.` token (`internal/etag`) holds a kind byte, a flag byte, the row's
`legal_valid_from` (for rows with legal time), and its `system_updated_at`.
The record comes from the request: `CorrectLandUse` names it with
`land_use_id`, `CorrectAddress` with `address_id`, and so on. The writer
compares the token against that record's rows.

`system_updated_at` defaults to `now()`, the start time of the transaction.
So rows of one kind written in one transaction share a version, and when
they also share a legal start, or have no legal time, **their etags are the
same string**. A loader that inserts a jurisdiction's land uses, countries
or parcels in one transaction gives many records identical etags. So do the
synthetic fixtures. The package already adds the kind for a related reason:
rows of two kinds written in one transaction would otherwise match too
(`docs/archive/administrative-area-writes/spec.md`, Etag).

This is not a lost-update bug. When a client sends record A's etag on a
write to record B and the two match, the check still guarantees that B is
at the version in the token, so B hasn't changed since then. The write is
no less safe than one without an etag. A stale or mismatched version still
fails with `ABORTED`.

But it has costs:

- **A client mistake goes unnoticed.** Sending the wrong record's etag is
  usually a client bug, such as a mixed-up form or cache. It's caught only
  when the versions happen to differ.
- **Etags aren't unique.** A client that caches, deduplicates or keys state
  by etag alone conflates records. The API calls etags opaque, but nothing
  tells clients they may collide.
- **Tests can't tell "this record's etag" from a sibling's** when the
  fixtures give them the same version, so a writer bug that checks the
  wrong record could pass.

## Proposed outcome

1. **A token identifies its record.** A new token format carries the
   record's identity, the public ID or a digest of it, alongside the kind,
   legal start and version. Etags of different records differ.
2. **The writer rejects another record's token** with `INVALID_ARGUMENT`,
   as it does a token of another kind, before comparing versions.
3. **Old tokens keep working for a while, or are refused clearly.** Clients
   hold etags between a read and a write, so a release that changes the
   format mustn't fail writes in flight without a clear error.
4. **Every kind changes together**: addresses, countries, administrative
   areas, parcel attributes and geometry, land uses and land use types, and
   whatever kinds exist by then. One package, one rule.
5. **The API docs say what an etag is**: opaque, per record and row, and
   not to be parsed.

## Constraints

- **Tokens stay opaque and unsigned.** Adding the ID doesn't make a token a
  credential. A forged one can still only fail the caller's own write.
- **No proto change.** `etag` stays a `string`. The format is the
  package's, versioned by its prefix (`v1.` today).
- **The reader and writer must agree.** Both use `internal/etag`, so they
  change in one commit, and a deployment upgrades both together.
- **Token length.** A UUID adds 16 bytes before encoding. Clients store
  etags; the spec should say whether a shorter digest is enough.
- **Synthetic data only.**

## Success criteria

- Two records written in one transaction, with the same legal start, read
  back with different etags.
- Sending one record's etag on a write to another is `INVALID_ARGUMENT`, for
  every kind, even when their versions match.
- A token from the previous format either still works, until a stated
  release, or fails with a message saying to read the record again.
- The public README describes etags as per record and opaque.

## Open questions (carry into spec)

- **Public ID or digest?** The full UUID makes tokens about 21 characters
  longer. A truncated hash is shorter, but can collide, which brings back a
  rarer version of the same problem.
- **Transition.** Accept `v1.` tokens for one release, or refuse them at
  once with a clear `ABORTED` or `INVALID_ARGUMENT`? Etags live only between
  a read and a write, so a short window may be enough.
- **Which ID for child rows.** A parcel's geometry row belongs to a parcel.
  Is its identity the parcel's public ID, or the row's own?
- **Whether it's worth it.** The current behaviour causes no lost updates.
  This intent records the trade-off so a decision can be made when a client
  or test needs unique etags.

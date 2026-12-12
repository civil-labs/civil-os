# Intent: write APIs for parties

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md), the write pattern for records with legal time |
| **Siblings** | [`../real-property-transfer-writes/intent.md`](../real-property-transfer-writes/intent.md), which writes ownership |

## Problem

Owners and other parties can only be changed by SQL. A clerk who records a
change of mailing address, fixes a misspelt owner name or adds a new owner
before recording a sale has no API to call.

The tables today:

- `core.parties` is the record: an identity ID, a `public_id`, a unique
  optional `legacy_id`, and `is_voided` with `voided_at`.
- `core.party_attributes` holds a required `name` and a required mailing
  `address_id` over legal time, with no overlap.
- Both have history twins and triggers.
- `parcel_parties`, `improvement_parties` and both transfer party tables
  refer to the record with `ON DELETE RESTRICT`.
- `PartiesService` reads parties by ID and by mailing address, at a legal
  time, with no legal bounds or etag.

## Proposed outcome

1. **The legal-time verb set** on `PartiesService`, served by the writer
   through a new mesh `PartiesWriteService`: `CreateParty`, `CorrectParty`,
   `ChangeParty`, `RetireParty`, `VoidParty`, `MovePartyBoundary` and
   `RemovePartyBoundary`. A new mailing address is a `Change`; a misspelt
   name is a `Correct`.
2. **Reads gain legal bounds and an `etag`** on `Party`.
3. **The mailing address must exist and be live** over the attribute row's
   whole legal range, as for parcels.
4. **Ownership isn't written here.** Who owns what changes through
   transfers ([`../real-property-transfer-writes/intent.md`](../real-property-transfer-writes/intent.md)).
   These writes change only who a party is and where they're reached.
5. **Void respects references.** Voiding a party that any ownership or
   transfer row names is `FAILED_PRECONDITION`, naming up to 10 records.
   Retiring one that still owns something after the retire time is refused
   the same way.
6. **`legacy_id` is set on create only.**
7. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **The write pattern** of the template.
- **Party data is personal data.** Names and mailing addresses identify
  people. Logs and error messages name parties by ID, never by name or
  address, and tests use synthetic names only.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- An admin can create, correct, change, retire, void and move the
  boundaries of a party through the gateway, and a read shows the result
  with its bounds and a fresh etag.
- A stale etag is `ABORTED`, and the write changes nothing.
- A mailing address that isn't live over the row's range is refused.
- Voiding a party that owns or transferred anything is refused and names
  the records.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test creates a party and changes its mailing address.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Is the mailing address required?** `party_attributes.address_id` is
  `NOT NULL`, but an owner with an unknown or foreign address is common.
- **Merging duplicate parties.** Two records for one owner is a common
  data problem. A merge repoints ownership and transfer rows, which
  crosses into the transfer writes; is it in scope here, there, or its own
  intent?
- **Party kind.** Person, organization, trust or government: nothing
  records it today. Does a write API need it?
- **Retiring a party** has no obvious real-world meaning (a dissolved
  company, a deceased person). Keep the verb for symmetry, or leave it out?

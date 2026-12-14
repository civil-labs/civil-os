# Intent: merging duplicate parties

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Siblings** | [`../archive/party-writes/intent.md`](../archive/party-writes/intent.md), which left merging out; [`../real-property-transfer-writes/intent.md`](../real-property-transfer-writes/intent.md), which writes ownership; [`../parcel-lineage/intent.md`](../parcel-lineage/intent.md), a similar record of one thing becoming another |

## Problem

One owner often has two or more party records. Loads from different
sources, spelling variants and changes of mailing address each create a
new record. Ownership, transfers and owner reads then split across the
duplicates, so an owner's holdings can't be listed in one read.

The party writes can't fix this. A duplicate can be corrected but not
voided while any ownership or transfer row names it, and nothing repoints
those rows to the surviving record. Today the only fix is SQL across four
referrer tables (`parcel_parties`, `improvement_parties` and both
transfer party tables), with no record that a merge happened.

## Proposed outcome

1. **`MergeParties`** on `PartiesService` names one surviving party and one
   or more duplicates. In one transaction it repoints every ownership and
   transfer row from the duplicates to the survivor, and retires each
   duplicate from the record.
2. **The merge is recorded.** Each duplicate keeps its row and history and
   records the party it merged into, so an old ID can still be resolved and
   the merge can be audited.
3. **Reads by a merged party's ID** say which party it merged into, rather
   than returning nothing.
4. **History stays exact.** Repointed rows keep their legal ranges and
   shares, and history triggers keep the rows as they were before.

## Constraints

- **Ownership must stay valid.** If a survivor and a duplicate both own the
  same parcel or improvement over overlapping legal time, the exclusion
  constraint on ownership forbids two rows. The merge has to combine their
  shares or refuse.
- **A transfer can't name one party on both sides**, and can't name it
  twice on one side for one record. Repointing must not create either.
- **It depends on the transfer writes** for the rules about ownership rows
  and shares, so its spec follows that spec.
- **Party data is personal data**, as in the party writes: messages and
  logs name parties by ID only. Tests use synthetic names only.
- **Loaders keep writing by SQL.** No batch writes. Every commit builds, and
  data is synthetic only.

## Success criteria

- An admin merges two parties through the gateway. Owner reads of the
  survivor then list every parcel and improvement both owned, and a read by
  the duplicate's ID says it merged into the survivor.
- A merge that would create overlapping ownership or an invalid transfer is
  refused, names the records, and changes nothing.
- Writer integration tests cover each rule and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer.

## Open questions (carry into spec)

- **Overlapping ownership.** When both parties own the same record at the
  same time, should the merge add their shares into one row, or refuse and
  make the caller fix ownership first?
- **What a duplicate becomes.** Voided, which hides it as if it never
  existed? Retired? Or a new merged state, which every read then has to
  filter?
- **Attribute timelines.** Should the survivor's name and mailing-address
  history stay as it is, or take rows from the duplicates?
- **Undoing a merge.** Is an unmerge needed, or is a merge final, like a
  void?
- **Finding duplicates.** Is suggesting likely duplicates (same name and
  address) in scope, or left to clients?

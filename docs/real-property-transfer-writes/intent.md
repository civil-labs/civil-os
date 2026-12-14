# Intent: write APIs for real property transfers and ownership

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md) for ownership rows; [`../archive/country-writes/spec.md`](../archive/country-writes/spec.md) for transfers and codes, which have no legal time |
| **Siblings** | [`../archive/party-writes/intent.md`](../archive/party-writes/intent.md); [`../transfer-amount-check/intent.md`](../transfer-amount-check/intent.md); [`../archive/parcel-writes/spec.md`](../archive/parcel-writes/spec.md), which left ownership "through transfers" out of scope |

## Problem

Sales and other conveyances can only be recorded by SQL, and so can who
owns a parcel or improvement. A clerk recording a deed has to insert a
transfer, its grantors and grantees, its codes, and then end the old
owners' rows and start the new ones', by hand and with nothing keeping
them consistent.

The tables today:

- `core.real_property_transfers`: a `transfer_timestamp`, an optional
  `transfer_amount` (`numeric(19,4)`, not yet checked for sign), and an
  optional deed book, page and URI. No legal range and no voiding.
- `real_property_transfer_party_parcels` and
  `real_property_transfer_party_improvements` say which parties gave
  (`is_grantor`) or received which share (`(0, 1]`) of which parcel or
  improvement in a transfer, one row per party, record and transfer.
- `real_property_transfer_code_assignments` tag a transfer with codes
  (such as "arm's length" or "foreclosure"); codes belong to optional code
  types. Code names are unique within a type, and type names are unique.
- **Ownership** is separate: `parcel_parties` and `improvement_parties`
  give each owner's `ownership_share` over legal time, with no overlap per
  owner and record. Nothing ties an ownership row to the transfer that
  caused it, and nothing checks that shares sum to 1.
- Every table has a history twin and trigger.
- `RealPropertyTransfersService` reads transfers by ID, parcel, feature
  and party. Parcel and improvement reads return owners at a legal time.

## Proposed outcome

1. **Recording a transfer is one call.** `CreateRealPropertyTransfer`
   writes the transfer, its party rows for parcels and improvements, and
   its codes in one transaction, and by default updates ownership: the
   grantors' ownership rows end at `transfer_timestamp` and the grantees'
   start there, with the shares transferred. A caller can record a
   transfer without touching ownership (a historical deed, or one whose
   ownership is already loaded).
2. **Transfers are corrected and voided in system time.**
   `CorrectRealPropertyTransfer` (with a field mask over its fields, party
   rows and codes) and `VoidRealPropertyTransfer`. A void is permanent and
   hides the transfer from reads. Neither rewrites ownership silently; the
   spec says what a correction to parties or shares does to it.
3. **Ownership has its own legal-time writes** for corrections that no
   transfer explains (a data-entry error, an inheritance loaded late):
   `Correct`, `Change`, `Retire`, `Move…Boundary` and `Remove…Boundary` on
   parcel and improvement ownership rows. Under the RPC placement rule they
   live on the service of the records they return.
4. **Codes and code types get create, correct and delete**, as lookup
   tables without legal time, with names unique by `core.normalize_name`
   within their scope. Deletes refuse while a transfer uses the code or a
   code uses the type.
5. **References must exist and be live.** Parcels, improvements and
   parties must be non-voided; parcels and improvements must be live at
   `transfer_timestamp`, as the parcel writes already require.
6. **Etags** on transfers, ownership rows, codes and code types, each a
   kind of its own.
7. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **The write pattern** of the templates.
- **The negative-amount check** belongs to
  [`../transfer-amount-check/intent.md`](../transfer-amount-check/intent.md).
  The writer refuses negative amounts whether or not that constraint has
  shipped.
- **Parcel and improvement writes keep their transfer rules:** a parcel
  can't be retired past, or voided under, a transfer that names it.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds**, and **synthetic data only**: no real deed
  references, amounts or owner names.

## Success criteria

- A clerk records a sale of a parcel from one party to two through the
  gateway in one call, and reads before and after `transfer_timestamp`
  show the old and new owners.
- A transfer recorded without the ownership update leaves ownership as it
  was.
- Correcting and voiding a transfer work, and a voided one disappears from
  transfer reads.
- An admin can correct an ownership row and manage codes and code types.
- A stale etag is `ABORTED`, and the write changes nothing. A transfer that
  names a voided party or a parcel not live at its timestamp is refused.
- Writer integration tests cover each RPC and error, including a transfer
  that half-applies being rolled back. Gateway tests map, forward
  `traceparent`, and return `UNAVAILABLE` without a writer. An e2e smoke
  test records a sale.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Voiding transfers needs a migration** (`is_voided`, `voided_at`), and
  every transfer read needs the filter.
- **Shares that don't sum.** Should ownership writes, or the transfer's
  ownership update, require each record's shares to sum to 1 at every
  legal time? Deferred constraint, writer check, or neither?
- **A grantor with a partial interest.** If a grantor transfers less than
  they own, their row is changed, not ended. The spec spells out the share
  arithmetic.
- **Linking ownership to its transfer.** A nullable
  `real_property_transfer_id` on ownership rows would make "why does this
  person own this" answerable. Worth the migration?
- **Recordings.** Deed book, page and URI are columns today; the public
  `Recording` message groups them. Is a recordings table coming first?
- **Correcting a recorded transfer's parties.** Re-derive ownership,
  refuse once later transfers depend on it, or leave ownership alone?
- **Splitting the work.** Codes and code types are small and independent;
  they could be their own spec and land first.

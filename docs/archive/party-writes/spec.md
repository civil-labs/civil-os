# Spec: party write APIs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Decisions were made by the owner in the brainstorm of 2026-12-14, except those marked *proposed*, which the owner reviews in this PR. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) |

This spec adds write APIs for parties: create, correct, change, retire and
void a party, and correct its legal boundaries. It applies the write
pattern in [`../archive/address-writes/spec.md`](../address-writes/spec.md#the-write-pattern).
Rules that the pattern already states aren't repeated here. This spec
covers what is different about parties. The order of the work goes in
`plan.md`.

## Background

- `core.parties` holds a party's identity: `public_id`, `legacy_id`
  (unique), `is_voided` and `voided_at`. It has no legal time.
- `core.party_attributes` is the party's one legal timeline, with an
  exclusion constraint against overlap per party. It holds `name` and the
  mailing `address_id`, both `NOT NULL`.
- **Referrers** name a party with `ON DELETE RESTRICT`:
  - ownership: `parcel_parties` and `improvement_parties`, each with an
    `ownership_share` over a `legal_valid_range`;
  - transfers: `real_property_transfer_party_parcels` and
    `real_property_transfer_party_improvements`, which belong to a transfer
    with a `transfer_timestamp` and no legal range.
- History triggers copy every updated or deleted row of `parties` and
  `party_attributes` into its `*_history` twin.
- `PartiesService` has `GetPartiesById` and `GetPartiesByAddressId`. `Party`
  has `party_id`, `name`, and an `optional` `mailing_address_id` and
  `mailing_address`. The reader already left-joins the address, so a party
  whose address is voided or not live is returned without one. `Party` has
  no legal bounds or etag.
- Parcel, improvement and transfer reads join `party_attributes` for the
  owner's name. Nearly all of them left-join the mailing address already.
- Every fixture party except voided party 11 owns at least one parcel.

## Decisions

| Question | Decision |
|---|---|
| Mailing address | **Optional.** `party_attributes.address_id` and its history twin become nullable. A null address means "unknown". The liveness check runs only on rows that have one ([References](#references)). |
| Merging duplicate parties | **Out of scope**, in its own intent, [`../party-merge/intent.md`](../../party-merge/intent.md). It repoints ownership and transfer rows, so it depends on the transfer writes. Until then, a duplicate party that owns anything can't be voided. |
| Party kind | **Not added.** A kind (person, organization, trust, government) can be added later as a new optional field without breaking anything. Loaders have no source for it yet. |
| Retiring a party | **`RetireParty` stays**, for the template's uniform verb set. It ends the attribute timeline and is refused while the party owns something or is named in a transfer at or after T ([Ownership in uncovered time](#ownership-in-uncovered-time)). A later `ChangeParty` reopens the party. |
| Ownership | **Not written here.** Ownership rows change through the transfer writes ([`../real-property-transfer-writes/intent.md`](../../real-property-transfer-writes/intent.md)). Party writes never touch them. |
| Shortening a party's life | **Refused, not cascaded.** Unlike parcels, a retire or boundary move that uncovers time in which the party owns something is `FailedPrecondition`. Ownership has its own writes, and silently ending an owner's share would leave a record's shares short. |
| Void | **Refused while anything names the party.** `FailedPrecondition` if any ownership row on a non-voided parcel or improvement, or any transfer row, names it ([Retire and void](#retire-and-void)). |
| Ownership on voided records | *Proposed:* **ignored.** An ownership row on a voided parcel or improvement records something that never existed, and reads hide it. Transfer rows count whatever they name, as for `VoidParcel`. |
| Names | *Proposed:* **trimmed, 1 to 500 characters, not unique.** Leading and trailing whitespace is removed before storage. Two parties can share a name. No normalized key, unlike lookup tables. 500 characters fits long trust and estate names. |
| `legacy_id` | **Set on create only.** It isn't in `PartyFields`. A `legacy_id` already in use, voided or not, is `AlreadyExists`. |
| Personal data | **Messages and logs name parties by `public_id` only.** No error message or log line contains a name or an address. Tests use the synthetic fixture names. |
| Etag kind | **`party_attributes`**, a new kind in `internal/etag`. |
| Authorization | **No change.** The default policy allows any authenticated caller to write. |

## RPCs

Added to `civil.public.parties.v1.PartiesService`:

```proto
rpc CreateParty(CreatePartyRequest) returns (CreatePartyResponse) {}
rpc CorrectParty(CorrectPartyRequest) returns (CorrectPartyResponse) {}
rpc ChangeParty(ChangePartyRequest) returns (ChangePartyResponse) {}
rpc RetireParty(RetirePartyRequest) returns (RetirePartyResponse) {}
rpc VoidParty(VoidPartyRequest) returns (VoidPartyResponse) {}
rpc MovePartyBoundary(MovePartyBoundaryRequest) returns (MovePartyBoundaryResponse) {}
rpc RemovePartyBoundary(RemovePartyBoundaryRequest) returns (RemovePartyBoundaryResponse) {}
```

### Messages

```proto
// The writable attributes of a party.
message PartyFields {
  optional string name = 1;               // required on create; can't be cleared
  optional string mailing_address_id = 2; // UUID; unset means unknown
}

message CreatePartyRequest {
  PartyFields fields = 1;
  google.protobuf.Timestamp effective_from = 2;  // required
  optional string legacy_id = 3;
}

message CorrectPartyRequest {
  string party_id = 1;
  PartyFields fields = 2;
  google.protobuf.FieldMask update_mask = 3;     // required, non-empty
  optional google.protobuf.Timestamp legal_as_of = 4; // defaults to now
  optional string etag = 5;                      // party_attributes
}

message ChangePartyRequest {
  string party_id = 1;
  PartyFields fields = 2;
  google.protobuf.FieldMask update_mask = 3;     // required, non-empty
  google.protobuf.Timestamp effective_from = 4;  // required
  optional string etag = 5;                      // party_attributes
}

message RetirePartyRequest {
  string party_id = 1;
  google.protobuf.Timestamp effective_to = 2;    // required
  optional string etag = 3;                      // party_attributes
}

message VoidPartyRequest {
  string party_id = 1;
  optional string etag = 2;                      // party_attributes
}

message MovePartyBoundaryRequest {
  string party_id = 1;
  google.protobuf.Timestamp boundary = 2;        // required
  google.protobuf.Timestamp move_to = 3;         // required
  optional string etag = 4;                      // party_attributes
}

message RemovePartyBoundaryRequest {
  string party_id = 1;
  google.protobuf.Timestamp boundary = 2;        // required
  Keep keep = 3;
  optional string etag = 4;                      // party_attributes
}

// Whose values span the range when two adjacent rows merge.
enum Keep {
  KEEP_UNSPECIFIED = 0;
  KEEP_EARLIER = 1;
  KEEP_LATER = 2;
}

message CreatePartyResponse  { Party party = 1; }
message CorrectPartyResponse { Party party = 1; }   // the corrected row
message ChangePartyResponse  { Party party = 1; }   // the new row from T
message RetirePartyResponse  { Party party = 1; }   // the row that now ends at T
message VoidPartyResponse {}
message MovePartyBoundaryResponse   { repeated Party parties = 1; } // ordered by legal_valid_from
message RemovePartyBoundaryResponse { Party party = 1; }
```

`Keep` is declared in the parties package, as each write package declares
its own.

Read-side additions to `Party`, all additive:

- `etag = 5`, the etag of the attribute row read, of kind
  `party_attributes`.
- `optional legal_valid_from = 6` and `optional legal_valid_to = 7`, that
  row's bounds.

A write's `Party` is read at a time inside the written row: its
`legal_valid_from`, or for a row unbounded below, the request's legal time.
`mailing_address` is the formatted address at that time. A shared
`internal/partyrow` package builds it for both the reader and the writer,
as `internal/addressrow` does for addresses.

### Validation

protovalidate: UUIDs on every ID; legal times bounded as in the reads;
`name` 1 to 500 characters; `legacy_id` at most 1,000 characters, as on
parcels and addresses.

In the writer:

- `name` is trimmed. A name that is empty after trimming is
  `InvalidArgument`.
- A mask that names `name` without a value is `InvalidArgument`: `name`
  can't be null.
- A mask that names `mailing_address_id` without a value clears it.

## Party rules

### Attribute writes

`CorrectParty`, `ChangeParty`, `MovePartyBoundary` and
`RemovePartyBoundary` work on `party_attributes` exactly as their address
counterparts do on `address_attributes`, with these differences:

- **A reopening `ChangeParty`** (T in a gap, after retirement or before the
  first row) must name `name` in its mask, because no row is copied and
  `name` is `NOT NULL`. Otherwise `InvalidArgument`. An unmasked
  `mailing_address_id` is null.
- **A boundary move that uncovers legal time** (the first start moves
  later, an end moves earlier, or a gap widens) runs the
  [ownership check](#ownership-in-uncovered-time) over the uncovered
  interval.
- **The reference check** ([References](#references)) runs where a write
  could break it, as for parcels: on a row whose `mailing_address_id` the
  write sets, over the row's whole range, and on a row with an address that
  gains legal time, over the time it gains.

### References

`mailing_address_id` is sent as the address's `public_id`.

- An address that doesn't exist or is voided is `InvalidArgument`.
- The address's attribute rows must cover the party row's legal range with
  no gap, checked where [Attribute writes](#attribute-writes) says.
  Otherwise `FailedPrecondition`, naming the first uncovered interval.
- A row with no address isn't checked.

The address writes already refuse to retire or void an address that a
non-voided party's row refers to, so the check holds from both sides.

### Ownership in uncovered time

When a write uncovers legal time U from a party (`RetireParty` at T, where U
is `[T, ∞)`, or a `MovePartyBoundary` that uncovers time), it is
`FailedPrecondition`, and nothing changes, if any of these exist:

- a `parcel_parties` row naming the party, on a non-voided parcel, whose
  range overlaps U;
- an `improvement_parties` row naming the party, on a non-voided
  improvement, whose range overlaps U;
- a transfer row naming the party, with a `transfer_timestamp` in U.

The message names up to 10 of them across all three kinds, by the
`public_id` of the parcel, improvement or transfer, never by the party's
name. The caller ends the ownership first, through a transfer or the
ownership writes when they exist, or by SQL until then.

`CreateParty` and a reopening `ChangeParty` add legal time and never
uncover any. `RemovePartyBoundary` never uncovers time.

*Proposed:* existing ownership rows that already lie outside a party's life
aren't checked until a write uncovers time around them. The check doesn't
require ownership to lie inside the party's life. It only stops a write
from shrinking a life that ownership depends on.

### Retire and void

**`RetireParty`** follows `RetireAddress`'s steps 1 to 3 and 5, replacing
step 4 (referrers) with the [ownership check](#ownership-in-uncovered-time)
over `[T, ∞)`. Reads at or after T leave the party out. A later
`ChangeParty` reopens it.

**`VoidParty`** sets `is_voided` and `voided_at`, and touches no other row.

- An unknown or already voided party: `NotFound`.
- Any ownership row on a non-voided parcel or improvement, at any legal
  time, or any transfer row that names the party: `FailedPrecondition`,
  naming up to 10 records. A voided party never existed, so it can't have
  owned or transferred anything.

### Etags

The template's rules apply, with a new kind in `internal/etag`:
`KindPartyAttributes`. `RetireParty` and `MovePartyBoundary` check the
attribute row they act on. `VoidParty` takes an attribute etag and ignores
its row, as `VoidAddress` does.

### Concurrency

Every party write locks the party's identity row (`SELECT … FOR UPDATE`),
as the template requires. The ownership check reads ownership and transfer
rows that party writes don't lock. No API can add those rows today, so
nothing races with the check. When the transfer writes add them, that spec
must lock each party row a write names, so that a transfer and a retire or
void of the same party serialize.

### Retries

As in the template. `CreateParty` isn't safe to retry. `legacy_id` (unique,
voided or not) guards imports with `AlreadyExists`.

## Reads

- **`Party`** gains `etag`, `legal_valid_from` and `legal_valid_to` from
  the attribute row read, in `GetPartiesById` and `GetPartiesByAddressId`.
- **A party with no mailing address** is returned with
  `mailing_address_id` and `mailing_address` unset, as one with a voided
  address is today. `GetPartiesByAddressId` never returns it.
- **Every query that joins `party_attributes.address_id`** must keep a party
  with a null address. The plan lists each one (parties, parcels, parcel
  search, improvements, transfers, `internal/parcelrow`) and confirms it
  uses a left join or doesn't join the address.
- **Voided parties** stay hidden, as today.

## Schema

`party_attributes.address_id` and `party_attributes_history.address_id`
become nullable in `database/schema/schema.pg.hcl`. The foreign key and
index stay. The owner generates the migration. Agents don't run Atlas. No
other schema change: the ownership check uses the existing `party_id`
indexes on all four referrer tables.

## Errors

| Code | When |
|---|---|
| `InvalidArgument` | Validation fails; a bad mask; an etag of the wrong kind; an unknown or voided address; an empty name; `name` masked without a value; a reopening change without `name` in its mask; `move_to` equals `boundary`; `keep` missing where required or given where not allowed. |
| `NotFound` | The party is unknown or voided (every RPC but `Create`). |
| `AlreadyExists` | `Create` with a `legacy_id` in use. |
| `Aborted` | The row the `etag` names is gone or has changed. |
| `FailedPrecondition` | As for addresses, plus: the address doesn't cover the row's legal range; ownership or a transfer falls in uncovered time; voiding a party that ownership or a transfer names. The message says which, naming records by `public_id`. |
| `Unavailable` | The gateway has no writer configured. |
| `Internal` | Anything else, logged without names or addresses, and not returned. |

## Mesh, writer and gateway

- **Mesh:** a new `PartiesWriteService` with the seven write RPCs, served by
  the writer. `TestMeshServiceNames` already expects the name.
- **Writer:** a new `parties.go`, using the timeline logic that the parcel
  writes share with addresses.
- **Gateway:** the seven handlers, routed to the writer.

## Documentation

- `api/proto/public/README.md`: the new RPCs in the services table, and a
  note in the "Writes" section that party writes don't change ownership
  and are refused while ownership depends on the time they remove.
- `docs/architecture.md`: the writer's party writes.
- `CLAUDE.md`: a known mistake: "Assuming a party has a mailing address. It
  may not, and reads return it with none."

## Release

`feat: add party write APIs`. Every proto change is additive, and `buf
breaking` passes. A party with no mailing address is new, but
`mailing_address_id` was already `optional` and unset for voided
addresses, so clients already handle it.

## Acceptance criteria

Writer integration tests (testcontainers PostGIS), each checking the
history rows written:

1. `CreateParty` with a name and address 21 writes an identity row and one
   open attribute row, and returns it with bounds and an etag. Without an
   address the row's `address_id` is null. A name of spaces is
   `InvalidArgument`. A repeated `legacy_id` is `AlreadyExists`. Address 5
   with `effective_from` before 2020 is `FailedPrecondition` (its rows
   start 2020-01-01).
2. `CorrectParty` on party 8 at 2021 rewrites only the masked fields of
   `[2020, 2023)`. A trimmed name is stored trimmed. Masking
   `mailing_address_id` without a value clears it. Masking `name` without a
   value is `InvalidArgument`.
3. `ChangeParty` on party 8 at 2024 gives `[2023, 2024)` and `[2024, ∞)`,
   copying unmasked fields. After a test party retires, a reopening change
   without `name` in the mask is `InvalidArgument`.
4. `RetireParty` on party 1 at 2026 is `FailedPrecondition`, naming parcels
   1 and 11, and nothing changes. A test party with no ownership retires
   at 2026, and a read at 2026 leaves it out. A test party named only in a
   transfer at 2025 can't retire at 2024, and the message names the
   transfer. A test party owning only a voided parcel retires.
5. `MovePartyBoundary` on party 8 moving 2023 to 2022 moves both rows.
   Moving its first start from 2020 to 2021 is `FailedPrecondition`, naming
   parcels 8 and 18. `RemovePartyBoundary` at 2023 with `KEEP_LATER` merges
   party 8 into one row named 'Fixture Owner 8'.
6. `VoidParty` on a new test party hides it. Voiding party 1 is
   `FailedPrecondition`. Voiding party 11 is `NotFound`.
7. Etags: a parcel etag sent to a party RPC is `InvalidArgument`. The
   template's stale-token and wrong-row cases hold.
8. No error message produced by these tests contains a fixture name or
   address. One test asserts this over every refused write above.
9. Reader integration tests: `Party` for party 8 now has `legal_valid_from`
   2023 and the row's etag, and `[2020, 2023)` at 2021. A party with a
   null address is returned by `GetPartiesById` without one, still appears
   as an owner in parcel, improvement and transfer reads, and is never
   returned by `GetPartiesByAddressId`.
10. Gateway handler tests map each RPC, return `Unavailable` without a
    writer and forward `traceparent`.
11. An e2e smoke test creates a party, changes its mailing address, and
    reads both versions back.

## Out of scope

- Merging duplicate parties ([`../party-merge/intent.md`](../../party-merge/intent.md)).
- Ownership writes and transfers
  ([`../real-property-transfer-writes/intent.md`](../../real-property-transfer-writes/intent.md)).
- A party kind.
- Searching parties by name.
- `UnvoidParty`.
- Reading every legal version of a party.
- Batch writes and bulk imports, which stay in SQL.
- Authorization policy changes.

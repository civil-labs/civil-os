# Intent: write APIs for valuations

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Depends on [`../valuation-certification/intent.md`](../valuation-certification/intent.md), whose schema change it builds on. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md), the write pattern |
| **Siblings** | [`../valuation-certification/intent.md`](../valuation-certification/intent.md) and [`../roll-certification/intent.md`](../roll-certification/intent.md), which certify whole rolls; [`../roll-exports/intent.md`](../roll-exports/intent.md) |

## Problem

The valuation certification intent loads a certified roll in one push and
says that later changes are corrections in system time, but leaves the
correction verbs as a question. Without them, an appeal decision that
lowers one parcel's value, or a clerical fix to one improvement's value,
means re-pushing the whole roll or editing by SQL.

The tables today:

- `core.valuations` is a roll: a `valuation_date` and a unique optional
  `legacy_id`. The certification intent gives it a legal range.
- `parcel_valuations` and `improvement_valuations` hold each record's
  market and assessed values (`numeric(19,4)`) in a roll, one row per
  record and roll. The certification intent drops their legal ranges.
- All three have history twins and triggers.
- `ValuationsService.GetValuations` lists rolls with no etag. Parcel and
  improvement reads return values for a roll.

## Proposed outcome

1. **Single-value corrections:** `CorrectParcelValuation` and
   `CorrectImprovementValuation` change one record's market or assessed
   value in one roll, in system time, with a field mask and an etag. A
   correction carries a reason (see open questions).
2. **Adding and removing a value.** `CreateParcelValuation` and
   `DeleteParcelValuation`, and the same for improvements, for a record
   missed from a roll or included by mistake.
3. **Roll metadata corrections.** `CorrectValuation` for the roll's
   descriptive fields; whether its range can be corrected is the
   certification intent's question.
4. **A read with etags** for one record's values in a roll, so a client
   can send the etag back.
5. **References must be live.** The parcel or improvement must be
   non-voided and live within the roll's range.
6. **No authorization change** by default. A deployment that restricts
   who may change certified values does so in its own policy.

## Constraints

- **Certification comes first.** These writes act on the schema that
  [`../valuation-certification/intent.md`](../valuation-certification/intent.md)
  proposes. If it doesn't merge as written, this intent is revised.
- **The certified roll stays reproducible.** A correction never rewrites
  history: the roll as first certified is readable at its certification
  time, as both certification intents require.
- **[`../roll-certification/intent.md`](../roll-certification/intent.md)
  freezes certified values.** The two certification intents disagree on
  whether a certified value can change. This intent assumes corrections
  are allowed (the later intent's position) and is blocked if the owner
  picks freezing.
- **No bulk writes here.** Bulk corrections are a file and a job, in the
  certification intent's scope.
- **Every commit builds**, and **synthetic data only**: no real values.

## Success criteria

- An admin can correct one parcel's and one improvement's value in a roll
  through the gateway, and a read shows the new value with a fresh etag
  while a read at the certification time shows the old one.
- A stale etag is `ABORTED`, and the write changes nothing.
- Adding a value for a voided parcel, or for one not live in the roll's
  range, is refused.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test corrects a value.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Reasons.** Does a correction record why (appeal, clerical error,
  omitted property), and where: a column, or the trace only?
- **Improvement totals.** Must a parcel's improvement values sum to
  anything? With improvements that may span parcels in future, a sum per
  parcel can double count.
- **Who may correct.** Is changing a certified value an ordinary write, or
  a privileged one that the default policy should restrict?
- **Draft rolls.** The certification intent keeps drafts out of civil-os.
  If that changes, these writes may also edit drafts, with no reason
  required.

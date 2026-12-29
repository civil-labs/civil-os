# Spec: a named valuation picks its own values

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-29 |
| **Status** | Draft. Written from a spec brainstorm on 2026-12-29. Accepted when merged. |
| **Intent** | None. Written straight from the brainstorm. It fixes the problem described in [`../valuation-legal-time/intent.md`](../valuation-legal-time/intent.md), and follows the read rule proposed in [`../valuation-certification/intent.md`](../valuation-certification/intent.md), item 3, without its schema change. |
| **Needed by** | Record Keeper's valuation selector, [opencama-record-keeper `docs/valuation-selector/spec.md`](https://github.com/civil-labs/opencama-record-keeper/blob/main/docs/valuation-selector/spec.md) |

A client that names a valuation should get that valuation's values. Today it
may get none, or a total that leaves buildings out. This spec changes how
three reads choose value rows. No field, message or table changes.

## Problem

### Land values disappear for older valuations

Each row of `parcel_valuations` and `improvement_valuations` belongs to one
valuation and also has a `legal_valid_range`. Reads treat the range
differently:

| Value | Read by | Must the range contain `legal_as_of`? |
|---|---|---|
| Parcel land values | `internal/parcelrow` | Yes |
| Improvement values | `GetImprovementsById` | Yes |
| Parcel improvement totals | the parcel summary | No |

One parcel's rows can't overlap, even in different valuations. Take a parcel
with these rows:

| Valuation | Land value | Row's range |
|---|---|---|
| 2025 | $100,000 | 2025-01-01 to 2026-01-01 |
| 2026 | $110,000 | 2026-01-01 onwards |

A read of the 2025 valuation that leaves `legal_as_of` unset, in 2026, returns
no land value, but does return the improvement totals. Nothing says why.

### Historical totals use today's buildings

The summary's `total_market_improvement_value` and
`total_assessed_improvement_value` add up the improvements on the parcel at
`legal_as_of`, whatever the valuation:

- a building demolished since the valuation is left out, so the total is too
  low;
- a parcel that was vacant then and has a building now returns no total,
  which looks the same as a building whose value is missing.

## Decisions

| Question | Decision |
|---|---|
| Which value row a read returns | **The named valuation's row, whatever its `legal_valid_range`.** A unique index already allows only one row per record and valuation. |
| What `legal_as_of` controls | **Everything else:** whether the record is visible, its owner, address, land use, characteristics and list of improvements. |
| Which improvements a parcel's value totals cover | **The ones the valuation has values for that were on the parcel at the valuation's date** ([The totals](#the-totals)), not the ones there at `legal_as_of`. |
| A parcel with no improvements then | **`0.0000`**, so a client can tell "nothing there" from "value missing". |
| Schema | **Unchanged.** Dropping the ranges is left to valuation certification. |
| API | **No field changes.** Values appear where there were none, and some totals change, so the descriptions change too. |

## The read rule

> When a request names a `valuation_id`, that valuation alone picks the value
> rows. `legal_as_of` doesn't affect them.

It applies to:

- `GetParcelsWithImprovementSummaryByParcelId` and
  `GetParcelsWithImprovementSummaryByFeatureId`: `market_land_value`,
  `assessed_land_value` and the two improvement value totals;
- `GetImprovementsById`: `market_value` and `assessed_value`.

What stays the same:

- **Without a `valuation_id`,** no values or value totals are returned.
- **An unknown `valuation_id`** isn't an error. It returns the records with no
  values and no value totals, not even `0.0000`.
- **Visibility.** A voided record, or one with no record at `legal_as_of`, is
  still left out, even if the valuation has a value for it.

## The totals

### Which parcel a value belongs to

For each improvement the valuation has a value for, leaving out voided ones,
use its links to parcels (`parcel_improvements`):

1. the link in effect at the valuation's `valuation_date`;
2. if there's none, the earliest link that starts after that date;
3. if there's none of those either, the latest link that ended by that date.

The value counts towards that link's parcel. The totals are the sums of the
market and assessed values that count towards the parcel.

**Why steps 2 and 3.** Link dates aren't always complete. A loader that doesn't
know when a building was linked may date the link from the day it ran, which
can be long after the valuation's date. With step 1 alone, every parcel loaded
that way would lose a total that is correct today.

An improvement is on one parcel at a time today. If that is relaxed, step 1
can find several links, and the rule must then say how a value is shared.

### When no value belongs to the parcel

| At the valuation's date | Totals |
|---|---|
| The parcel has a record, and no non-voided improvement was linked to it | `0.0000` |
| An improvement was linked to it | Unset: its value is missing |
| The parcel has no record | Unset: civil-os doesn't know what was there |

The last row covers parcels created later and parcels whose dates start at a
data load. A total of zero is only given when the data supports it.

### Examples

For a valuation dated 2022-01-01, read today:

| Parcel | Today | Totals now | Totals after |
|---|---|---|---|
| House demolished in 2024 | Omits the house | Unset | The house's 2022 value |
| Vacant until a house was built in 2024 | Lists the house | Unset | `0.0000` |
| House there throughout | Lists the house | Its 2022 value | The same |
| House there throughout, not valued | Lists the house | Unset | The same |
| House there throughout, its link dated from a 2025 load | Lists the house | Its 2022 value | The same |

### What clients can no longer assume

`improvement_ids` and the characteristics in the summary (area, bathrooms,
bedrooms, units) still describe `legal_as_of`. So adding up
`GetImprovementsById` values over `improvement_ids` **no longer always gives
the value totals.** They agree when the parcel's improvements are the same at
both dates.

## API descriptions

In the public protos and their mesh equivalents:

- `valuation_id`, on all three requests: it alone picks the values, and
  `legal_as_of` doesn't affect them.
- `market_land_value`, `assessed_land_value`, `market_value` and
  `assessed_value`: set when the named valuation has a value for the record.
  `Improvement.market_value` no longer says "at `legal_as_of`".
- The two totals: which improvements they cover, and what `0.0000` and unset
  each mean.

The public README gains a short "Values" section with the read rule, the
totals and the warning above.

## Areas of concern

1. **Modeling datasets have the same problem, and this spec doesn't fix it.**
   `parcel_values` and `improvement_values` hold a named valuation's values
   "in effect at `legal_as_of`"
   ([`../modeling-datasets/spec.md`](../modeling-datasets/spec.md)). A dataset
   for a new assessment date that names the prior valuation can get empty
   files. The same rule would fix it, but it changes a merged spec and what a
   dataset file means. **Recommended:** decide it separately, soon.
2. **Displayed totals can change on upgrade** for parcels whose improvements
   changed after the valuation's date. That's the fix, but the release notes
   must say so.
3. **Link dates limit accuracy.** If a building's link starts at a data load
   but the parcel's own record goes back further, step 2 still counts the
   building's value. If the building has no value, though, the parcel reads as
   vacant then, and the total is `0.0000` rather than unset. Before upgrading,
   a deployment can count the parcels this affects with a read-only query,
   which `plan.md` provides.
4. **Performance.** The totals now look at every improvement ever linked to
   the requested parcels. `parcel_improvements` is indexed by parcel and by
   improvement, so this should be small. `plan.md` measures the summary read
   before and after on the county-sized data in `dev/perf`.

## Testing

**Fixtures.** The synthetic data has one valuation with open-ended rows, so it
can't show any of this. It gains:

- a second, earlier valuation whose rows end before today;
- a parcel whose valued improvement was demolished after that valuation;
- a parcel that was vacant at that valuation's date and has an improvement now;
- a valued improvement whose only link starts after the valuation's date.

**Reader integration tests:**

- Both valuations return their own land and improvement values, with
  `legal_as_of` unset, before the rows' ranges, and inside them.
- Each row of [Examples](#examples), and each row of
  [When no value belongs to the parcel](#when-no-value-belongs-to-the-parcel).
- An improvement that moved between parcels counts once, towards the parcel it
  was on at the valuation's date.
- A voided improvement counts nowhere.
- No `valuation_id`, and an unknown one, return no values or value totals.
- By parcel ID and by feature ID agree.
- `TestImprovementsAgreeWithSummary` still checks the characteristics at every
  date, and checks values only where the improvements are the same at both.

**E2e:** the gateway returns the earlier valuation's land value and totals for
one parcel.

## Release

One `fix:` PR for the reads, descriptions, fixtures and tests. It needs no
migration. `buf breaking` passes. Record Keeper's selector requires the first
civil-os release that contains it.

## Success criteria

- For any valuation, a parcel's land values and an improvement's values are
  the same whatever `legal_as_of` is, as long as the record is visible.
- A parcel's improvement totals don't change when a building is demolished or
  built after the valuation's date.
- No parcel whose total is correct today loses it because its links are dated
  from a load.

## Out of scope

- Dropping `legal_valid_range` from the value tables, giving valuations a
  period or status, and choosing a valuation by date
  ([`../valuation-certification/intent.md`](../valuation-certification/intent.md)).
- Reading retired parcels or demolished improvements as of today.
- Changing what `GetValuations` returns.
- Modeling datasets (see [Areas of concern](#areas-of-concern)).

# Intent: where each certified value came from

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-16 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../valuation-certification/intent.md`](../valuation-certification/intent.md), [`../archive/modeling-runs/intent.md`](../archive/modeling-runs/intent.md), [`../cost-estimates/intent.md`](../cost-estimates/intent.md) |
| **Used by** | [`../roll-exports/intent.md`](../roll-exports/intent.md), [`../valuation-writes/intent.md`](../valuation-writes/intent.md) |

## Problem

[Roll Reviewer](https://github.com/civil-labs/opencama-roll-reviewer) builds
a roll from several modeling runs and cost estimate sets. Its user picks,
parcel by parcel and
improvement by improvement, which run's value applies, and may set a value
by hand. Then it pushes the certified roll to civil-os
([`../valuation-certification/intent.md`](../valuation-certification/intent.md)).

That choice is lost on the way in:

- **Valuation certification records sources once, for the whole roll, and
  only optionally.** Its metadata question lists "optionally the modeling
  runs it came from (a nullable link)". A roll built from several runs
  can't say which run valued which parcel.
- **[opengrids](https://github.com/JohnKossa/opengrids_engine) needs it per
  parcel.** A grid's adjustments must agree with the model that produced
  the subject's value: its comparables come from that run's sales, with
  that run's SHAP contributions. Without the source, a grid uses the wrong
  model.
- **Appeals need it.** Defending a value means showing the model, the
  neighborhoods and the land table behind it.
- **A value has parts, from different tools.** openavmkit values a parcel
  as a whole, and its land through its vacant-land model.
  [Land Painter](https://github.com/JohnKossa/land_painter) values land
  through land tables. Cost tools value improvements one at a time, from a
  cost book ([`../cost-estimates/intent.md`](../cost-estimates/intent.md)).
  The roll holds land, market and assessed values per parcel, and a value
  per improvement. An office may take the market value from a run, the
  land value from a land table, and an outbuilding's value from a cost
  estimate, and split the rest between a parcel's improvements. Nothing
  records which part came from where, or how it was split.

## Proposed outcome

All in the real property assessment module, built in `core` first for a
demo and moved into the module later
([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
outcome 1).

1. **Every value in a certified roll names its source**, per component.
   For each parcel's market value and land value, and each improvement's
   value, the source is one of:
   - **a run**: the run; the model group that valued the parcel is in the
     run's predictions, so it isn't repeated;
   - **a land table set**: for land values;
   - **a cost estimate set**: for improvement values;
   - **derived**: computed from the parcel's other values, such as market
     value less land value, or an improvement's share of that, with the
     rule named;
   - **manual**: entered by hand, with a reason.
2. **The roll upload carries the sources.** Roll Reviewer sends them in the
   same file as the values. Certification checks them in the same job:
   - every run or set named is registered;
   - every parcel it is cited for is in it;
   - the value matches the source's, within a tolerance, unless it's
     marked as adjusted, with a reason and the difference recorded.
   An unknown source or a parcel missing from it rejects the roll, with
   the reasons.
3. **Sources are foreign keys.** Rolls, runs and the sets sit together,
   in `core` for the demo and in the module after, so sources are foreign
   keys. A run, set or
   dataset that a certified roll cites can't be deleted.
4. **From a roll to its evidence.** One read takes a certified roll and
   returns every run, input set, parcel enrichment set (with the enrichment
   set behind it), cost estimate set and dataset its values cite, directly
   or through the runs, with the parcels each covers. Each one's files can then be downloaded with signed URLs.
   This is what opengrids pulls to build an assessment period's grids.
5. **Corrections keep sources.** A value corrected after certification,
   for instance by an appeal decision
   ([`../valuation-writes/intent.md`](../valuation-writes/intent.md)),
   names its new source, usually manual with the decision as its reason.
   History keeps the source as certified.
6. **Reads show the source.** A parcel's or improvement's value read
   returns its source with it. A roll export
   ([`../roll-exports/intent.md`](../roll-exports/intent.md)) carries each
   value's source as columns.

## Constraints

- **The format is tool-neutral.** Roll Reviewer is the first client, but
  any tool may push a roll with sources.
- **Sources are evidence, not live links.** A cited run or set never
  changes ([`../archive/modeling-runs/intent.md`](../archive/modeling-runs/intent.md),
  item 7), so a source means the same thing years later.
- **The values are still the record.** A source explains a value and never
  replaces it. Reads and tax figures use the stored values.
- **Sources are references.** A source is the cited object, the
  derivation rule's name, or a manual value's reason. What the cited
  object already holds, such as a parcel's model group, isn't copied
  into it ([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
  Constraints).
- **Synthetic data only.**
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Success criteria

- A synthetic roll whose parcels cite two runs, a land table set, derived
  improvement values and one manual value is certified, and reads return
  each value's source.
- A roll citing an unregistered run, or a run for a parcel the run didn't
  value, is rejected with those reasons.
- Deleting a run that a certified roll cites is refused.
- From the roll's ID alone, a client lists every run, set and dataset
  behind it, and builds an opengrids grid for one parcel from each run.
- An appeal correction records a manual source, and history still shows
  the certified source.

## Open questions (carry into spec)

- **Granularity.** Are sources per value component, as above, or one per
  parcel with improvements inheriting it?
- **Improvement splits.** openavmkit values parcels. Who splits a parcel's
  improvement value between its improvements, Roll Reviewer or a rule in
  civil-os, and which rules (by area, by cost) are named?
- **Model or ensemble.** Does a run source name only the model group, or
  also the model or ensemble whose prediction was used?
- **Tolerance.** How close must a value be to its source's prediction:
  rounding only, or a stated percentage? Is an adjusted value a kind of
  manual value, or a source with an adjustment?
- **Assessed values.** Assessed values follow from market values by rules
  such as caps and exemptions. Do they need a source, or a reference to the
  rule?
- **Rolls without models.** A roll loaded from another system may have no
  sources. Are sources required for every certified roll, or only for rolls
  that cite runs?

## Out of scope

- How Roll Reviewer chooses between runs, and its draft rolls.
- Building grids.
- Personal property.

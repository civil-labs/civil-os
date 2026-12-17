# Intent: improvement cost estimates

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-17 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../modeling-datasets/intent.md`](../modeling-datasets/intent.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Used by** | [`../valuation-provenance/intent.md`](../valuation-provenance/intent.md) (a cost estimate set is a source for improvement values) |

## Problem

Besides modeling runs, an office values improvements with the cost
approach. A cost tool reads each improvement's characteristics (type,
area, quality, condition, age) and looks them up in a cost book, a
published or locally built schedule of construction costs, to estimate:

- what the improvement would cost to build new (replacement cost new);
- how much of that it has lost to age, condition and obsolescence
  (depreciation);
- what remains, the improvement's cost value.

[Roll Reviewer](https://github.com/civil-labs/opencama-roll-reviewer)
imports these estimates beside modeling runs, and may take an
improvement's value from them. That's common for improvements the market
models value poorly, such as new construction, special-purpose buildings
and outbuildings.

civil-os has no place for them:

- **The modeling runs intent stores runs, not estimates.** A run values
  parcels per model group, with predictions and SHAP contributions. A cost
  estimate values improvements, one at a time, from a schedule, with no
  model and no sales.
- **An estimate is only evidence if its cost book is known.** Defending a
  cost value in an appeal means showing the book, its edition and the
  multipliers used. A file on someone's disk doesn't keep that.
- **Other tools want them too.** Land Painter uses cost values to find
  land's share of improved sales (sale price less the improvements' cost
  value), and the modeling datasets intent asks where cost values come
  from, since civil-os holds none.

## Proposed outcome

All in the real property assessment module
([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md)).

1. **A cost estimate set** is registered like an input set or run
   ([`../modeling-runs/intent.md`](../modeling-runs/intent.md)): signed
   uploads, then a batch job that checks the files and records the
   catalog. Once registered, it never changes. A revised estimate is a
   new set naming the old one as its source, holding only the estimates
   that changed. The rest is read from its source.
2. **A catalog row per set**, with:
   - a public_id;
   - who made it, and when;
   - the tool and its version;
   - the cost book: its name, edition and effective date;
   - the valuation date the costs are meant for;
   - the dataset it was built from
     ([`../modeling-datasets/intent.md`](../modeling-datasets/intent.md));
   - multipliers that apply to the whole set, such as a local or time
     multiplier, once;
   - free-text notes;
   - each file's checksum and row count.
3. **A civil-os format, not a tool's.** An estimates file has one row per
   improvement, keyed by the improvement's public_id, with:
   - replacement cost new;
   - depreciation: its parts when the tool gives them, or its total;
   - the cost book entry each was looked up from, and the multipliers
     that vary by improvement, such as quality.
   Nothing computable or held elsewhere is stored: the cost value is
   replacement cost new less depreciation, a total follows from its
   parts, and the characteristics the tool looked up (area, quality,
   age) come from the set's dataset. civil-os computes the cost value
   when the set is downloaded or a roll that cites it is checked.
   Converting a tool's export happens outside the registration job.
4. **Keys are checked, not tied.** Improvement public_ids are checked
   against the set's dataset at registration, and stored without foreign
   keys, so a set stays as evidence after an improvement is changed or
   removed.
5. **Listed and downloaded like other objects.** Any caller the policy
   allows can list sets, filter them (by cost book, valuation date, maker)
   and download their files. Roll Reviewer, Land Painter and openavmkit
   can each use them.
6. **A source for certified values.** A certified roll may take an
   improvement's value from a cost estimate set
   ([`../valuation-provenance/intent.md`](../valuation-provenance/intent.md)),
   which then can't be deleted.

## Constraints

- **civil-os doesn't hold cost books.** Many are licensed. A set records
  which book and entry an estimate came from, not the book's tables.
- **Only new data is stored**
  ([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
  Constraints).
- **The format is tool-neutral and versioned.**
- **Synthetic data only**, including any example cost book entries.
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Success criteria

- A synthetic cost estimate set registers, is listed with its cost book
  and dataset, and downloads with the checksums its catalog states.
- A set naming an improvement that isn't in its dataset is rejected with
  the reason.
- A roll whose improvement values cite the set is certified, and reads
  return the set as their source.
- Deleting a set that a certified roll cites is refused.

## Open questions (carry into spec)

- **Licensing.** Can a set hold values derived from a licensed cost book,
  and the book's entry codes, for every caller allowed to read sets? Does
  a deployment need to restrict cost sets in its policy?
- **Depreciation.** Which parts are named columns (physical, functional,
  external), and which are left to a tool's own file?
- **Parcels or improvements.** Do some estimates apply to a parcel as a
  whole, such as site improvements, and need a parcel key instead?
- **Land.** Does a set ever carry land values, or is land always from a
  land table set or a run?
- **openavmkit.** Should a run that uses cost values as a feature name the
  cost estimate set they came from, as it names input sets?
- **Characteristics a tool changed.** A cost tool may correct an
  improvement's area or quality before looking it up. Is the corrected
  value stored in the set, as new data, or must the correction go into
  civil-os first?
- **Retention** for sets nothing cites.

## Out of scope

- Cost books themselves, and looking costs up in civil-os.
- The cost tools, and converters from their exports.
- Personal property.

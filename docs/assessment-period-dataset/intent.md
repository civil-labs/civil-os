# Intent: one dataset for an assessment period

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-22 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md) |
| **Enables** | [`../valuation-certification/intent.md`](../valuation-certification/intent.md), amended with this intent |
| **Related** | [`../modeling-dataset-retention/intent.md`](../modeling-dataset-retention/intent.md), [`../archive/modeling-runs/intent.md`](../archive/modeling-runs/intent.md), [`../valuation-provenance/intent.md`](../valuation-provenance/intent.md), [`../valuation-writes/intent.md`](../valuation-writes/intent.md), [`../roll-exports/intent.md`](../roll-exports/intent.md) |

## Problem

Every value in a roll should rest on the same frozen characteristics: the
jurisdiction's data as of the assessment date. A modeling dataset holds
exactly that, but nothing says **which** dataset an assessment period uses:

- **Datasets multiply.** Every request writes a new one, even for the same
  arguments. Two datasets with the same legal date can differ, because a
  record may have been corrected between them. Two modelers can each make
  one and believe they agree.
- **There's nowhere to look it up.** Modelers start work long before a roll
  exists, and civil-os has no record of an assessment period until its
  certified roll is pushed.
- **Nothing checks it at the end.** A roll could cite runs built on
  different datasets, and so value two parcels on characteristics frozen at
  different moments, without anyone being told.
- **Retention can't tell which dataset matters.** Before anything cites
  the period's dataset, only a pin that someone remembers to make keeps it.

## Proposed outcome

### 1. A valuation exists before its values

An assessment officer **initializes** a valuation at the start of an
assessment period's work. It is a `core.valuations` row with no parcel or
improvement values yet, holding:

- the assessment period it covers (its legal range);
- the assessment date (`valuation_date`);
- the **dataset** the period uses;
- its status, `INITIALIZED`.

The dataset is made first, then named when the valuation is initialized. It
must exist, not be deleted, and have the assessment date as its legal date.

### 2. One valuation, and so one dataset, per period

Legal ranges can't overlap, whatever the valuation's status, so an
initialized valuation reserves its period. Given a date or a valuation's
ID, a client gets the period's one dataset.

### 3. The valuation is where every tool looks

- **Modelers** find the period's valuation, download its dataset, and build
  input sets, cost estimate sets and runs from it. Those objects go on
  naming their dataset, not the valuation, so the link isn't stored twice.
- **Roll Reviewer** starts a draft roll from the valuation, and offers only
  the runs and sets built from its dataset.
- Runs built from other datasets can still be registered, for experiments
  and comparisons. They can't be used in this period's roll.

### 4. Naming a dataset keeps it

A dataset that a valuation names can't be removed, by retention or by hand,
for as long as the valuation names it. No separate pin is needed, and
removing someone's pin doesn't release it.

### 5. A valuation moves through three statuses

```
 INITIALIZED ───────────────▶ PRELIMINARY ───────────────▶ FINAL
 dataset named, no values     values loaded,               values settled
                              appeals under way
              roll certified                  finalized
```

The names are working names (see open questions).

| Status | Values | Dataset | What moves it on |
|---|---|---|---|
| `INITIALIZED` | None | Can be changed | **Certifying the roll**: civil-os checks the uploaded roll against the dataset and loads its values, in one transaction ([`../valuation-certification/intent.md`](../valuation-certification/intent.md)) |
| `PRELIMINARY` | Loaded. Changed only by corrections with a reason, such as appeal decisions | Fixed | **Finalizing**: an officer says appeals are done |
| `FINAL` | Frozen | Fixed | Nothing |

- A failed certification leaves the valuation `INITIALIZED`, with no values.
- civil-os doesn't track appeals, so finalizing is the officer's decision.
  civil-os doesn't check that none are open.
- Each move records when it happened, and who made it once callers are
  known ([`../users/intent.md`](../users/intent.md)). The history twin keeps
  every earlier state, so the roll as first certified stays readable.

### 6. The dataset can be replaced until the roll is certified

If modeling or review finds widespread errors in the frozen data, the
records are corrected, a new dataset is made for the same assessment date,
and the officer names it on the valuation instead. This is a deliberate
act, recorded in history, and never happens by itself. Runs and sets built
from the old dataset stay registered but no longer qualify for the period's
roll. A draft roll built on the old dataset fails certification.

### 7. Reads show the status

Reads that return a valuation return its status and dataset. An
`INITIALIZED` valuation has no values to serve, so a read that picks a roll
by date treats its period as having no roll yet.

## Affected users and systems

- **Assessment officers** gain three acts: initializing a valuation,
  changing its dataset, and finalizing it.
- **Modelers** get one place to find the period's dataset.
- **Roll Reviewer** names a valuation instead of choosing a dataset itself.
- **Loaders** that write valuations by SQL must allow for the status.

## Changes to other intents

[`../valuation-certification/intent.md`](../valuation-certification/intent.md)
is amended with this one. The others change when their work starts:

- **[`assessment-workflow`](../assessment-workflow/intent.md):** the chain of
  objects starts with an initialized valuation naming the dataset, and "a
  certified roll" becomes a valuation with a status. Drafts still stay in
  the tools: an initialized valuation holds no values.
- **[`modeling-dataset-retention`](../modeling-dataset-retention/intent.md):**
  a valuation naming a dataset keeps it. This answers its question on
  whether a pin should name an assessment period: the valuation does.
- **[`valuation-provenance`](../valuation-provenance/intent.md):** the checks
  on sources gain the one-dataset rule.
- **[`valuation-writes`](../valuation-writes/intent.md):** corrections act on
  `PRELIMINARY` valuations. Its conflict with
  [`roll-certification`](../roll-certification/intent.md), which freezes
  values at certification, is settled: they freeze when finalized.
- **[`roll-exports`](../roll-exports/intent.md):** says whether a roll is
  exported when certified, when finalized, or both. Appeals need the first.

## Constraints

- **No foreign key from the valuation to the dataset for now.** Valuations
  are in `core` and datasets in `real_property_assessment`, so the
  valuation holds the dataset's public_id, checked when written
  ([`../cross-module-references/intent.md`](../cross-module-references/intent.md)).
  Outcome 4 must hold without one, including when a dataset is deleted at
  the same moment a valuation names it.
- **Each act is its own RPC**, so a deployment's policy can limit it to
  assessment officers. The default policy treats them as it does other
  writes.
- **Rolls from other systems have no dataset.** Existing valuations, and
  past rolls loaded by SQL, stay valid without one. Only a valuation with a
  dataset can be certified through the API.
- **An assessment period isn't assumed to be a year.**
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)),
  from the HCL alone, with no hand-added backfill.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- An officer initializes a valuation through the gateway, and a client
  finds the period's dataset from the valuation's ID or from a date in the
  period.
- Initializing one that overlaps another valuation's period, names an
  unknown or deleted dataset, or names one with a different legal date is
  refused with the reason.
- A dataset that a valuation names survives retention, and deleting it by
  hand is refused, naming the valuation.
- The dataset can be replaced while the valuation is `INITIALIZED`, and not
  after. History shows both datasets.
- Two callers changing the same valuation: the second, with a stale etag, is
  refused.
- Finalizing works only from `PRELIMINARY`. Afterwards, changing a value
  fails, by API and by SQL.
- Existing valuations read as before after the migration, with a status and
  no dataset.

## Open questions (carry into spec)

- **Status names.** `PRELIMINARY` is used rather than `DRAFT` because draft
  rolls are what Roll Reviewer holds, and these values have been certified.
  Is it the right word for a roll under appeal? Some offices "certify" only
  after appeals, so should the first step be called something else?
- **Changes after `FINAL`.** Court decisions and clerical errors can change
  a value later. Is a final valuation reopened, corrected by a restricted
  RPC, or left alone with the change recorded elsewhere?
- **Going back.** If the wrong roll is certified, can a `PRELIMINARY`
  valuation return to `INITIALIZED`, removing its values, or is it only
  corrected?
- **Abandoned valuations.** Can an `INITIALIZED` valuation be deleted, and
  its period or assessment date corrected? It has no values, so both seem
  safe.
- **Existing valuations' status.** A column default is the only way to set
  it without a backfill. Which status should they, and later rolls loaded
  by SQL, get?
- **Matching dates.** Must the dataset's `legal_as_of` equal the
  valuation's `valuation_date` exactly, or fall on the same local day?
- **Names.** Does a valuation also need a name, so people can
  find it without its ID or range?
- **One roll per period.** Supplemental or personal property rolls would
  cover the same period. The certification intent leaves roll types out of
  scope; adding them later means one dataset per period and type.

## Out of scope

- Making datasets, and retention's own rules for those no valuation names.
- Tracking appeals.
- Roll Reviewer's draft rolls.
- Moving valuations out of `core`.

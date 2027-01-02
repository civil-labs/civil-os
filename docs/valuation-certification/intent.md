# Intent: certified valuation rolls

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft. Supersedes [`../valuation-legal-time/intent.md`](../valuation-legal-time/intent.md). Depends on [`../archive/object-storage/intent.md`](../archive/object-storage/intent.md) and [`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md). Accepted when merged. **Amended 2026-12-22:** a roll is certified into a valuation initialized beforehand, and must be built on that valuation's dataset ([`../assessment-period-dataset/intent.md`](../assessment-period-dataset/intent.md)). |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

civil-os has no way to write valuations, and the tables it reads from mix up two
questions: which roll applies, and when.

- `valuations` has a `valuation_date` but no timeframe. Nothing stops two rolls
  from covering the same period.
- `parcel_valuations` and `improvement_valuations` each carry a
  `legal_valid_range`, plus an exclusion constraint on the parcel or improvement
  that ignores `valuation_id`. A read has to give both `valuation_id` and
  `legal_as_of`, and the two say the same thing twice. The parcel summary
  filters one table by legal time and not the other
  ([`../valuation-legal-time/intent.md`](../valuation-legal-time/intent.md)).
- A certified roll is a legal record, but nothing marks a roll as certified,
  records who certified it, or keeps it apart from the work that produced it.

Roll Reviewer (OpenCAMA) compiles a draft roll. Once the roll is certified, it
needs to push the roll into civil-os for the roll's timeframe, and the roll
must still be correctable afterwards, while appeals are decided.

*(Added 2026-12-22.)* Nor would anything check what a pushed roll was built
on. Its values may come from several modeling runs, and if those used
different datasets, parcels in one roll would be valued on characteristics
frozen at different moments.

## Proposed outcome

Certified rolls only. Modeling runs have their own tables
([`../archive/modeling-runs/intent.md`](../archive/modeling-runs/intent.md)).

1. **The roll owns the timeframe.** `valuations` gains `legal_valid_range`,
   bounded at both ends (not empty and no infinite bounds), with
   `EXCLUDE USING gist (legal_valid_range WITH &&)`: one roll per
   timeframe for the jurisdiction. Every valuation read starts here. The row,
   with its range, exists before the roll is certified
   ([`../assessment-period-dataset/intent.md`](../assessment-period-dataset/intent.md)).
2. **Values have no legal range of their own.** `parcel_valuations` and
   `improvement_valuations` drop `legal_valid_range` and their `no_overlapping_*`
   exclusions. A value never changes partway through a roll, so
   `UNIQUE (parcel_id, valuation_id)` and `UNIQUE (improvement_id, valuation_id)`
   allow one row per record per roll.
3. **One read rule.** `legal_as_of` picks the roll whose range contains it, and
   the roll picks the rows. A read can name a roll (`valuation_id`) or take
   the certified roll at `legal_as_of`. A valuation that is still
   `INITIALIZED` has no values, and counts as no roll. The parcel summary, the
   improvement read and the summed totals agree by construction.
4. **Certification is a push into an initialized valuation.** Roll Reviewer
   gets a signed URL, uploads the certified roll as one file, and calls
   `CertifyRoll` with the **valuation's ID** and a reference to the upload. The
   valuation already holds the timeframe and the dataset. A batch job checks
   the file (item 5), then, in one transaction, loads the values and moves the
   valuation from `INITIALIZED` to `PRELIMINARY`. Any failure rejects the whole
   roll, with the reasons, and leaves the valuation `INITIALIZED` with no
   values, so a corrected roll can be pushed again.
5. **The roll must match the valuation's dataset.** The job rejects a roll
   when:
   - the valuation isn't `INITIALIZED`, or names no dataset;
   - a source it cites (a run, land table set or cost estimate set,
     [`../valuation-provenance/intent.md`](../valuation-provenance/intent.md))
     was built from another dataset, even one with the same legal date. The
     reason names the source and both datasets;
   - a parcel or improvement isn't in the dataset as of its legal date,
     whatever the value's source, manual and derived ones included;
   - a parcel or improvement appears twice.

   Parcels are checked against the dataset, not today's records: one split or
   retired since the dataset was made is still on the roll. The dataset checked
   is the one the valuation names when the values are loaded, so replacing it
   while the job runs can't let a mismatched roll in.
6. **Changes after certification are Corrects, until the valuation is
   final.** While it is `PRELIMINARY`, appeal decisions and other changes
   correct the same roll in system time, following
   [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md). The
   history tables keep the roll as first certified: read it at the
   certification's system time. An officer then finalizes the valuation, and
   its values are frozen
   ([`../assessment-period-dataset/intent.md`](../assessment-period-dataset/intent.md)).

## Questions for the spec

- **Roll metadata:** who certified it and when, and the uploaded file's
  reference and checksum. The runs it came from are recorded per value
  ([`../valuation-provenance/intent.md`](../valuation-provenance/intent.md)).
- **`valuation_date`:** *answered 2026-12-22.* Kept, as the assessment date,
  which can fall outside the roll's range. The dataset's legal date must match
  it.
- **Inputs to a cited run.** Item 5 checks the sources a roll cites directly.
  Must the neighborhood, land table and parcel enrichment sets behind a cited run
  also come from the valuation's dataset?
- **Records voided since the dataset was made.** A voided parcel was never
  real, unlike one that was split. Is a value for it loaded, left out and
  reported, or a reason to reject the roll?
- **Correct verbs.** One Correct per row (`CorrectParcelValuation`), a bulk
  correction uploaded as a file and run as a job, or both? Does each correction
  carry a reason (appeal decision, error correction)?
- **Correcting a roll's range.** Is it allowed? It must still satisfy the
  exclusion constraint.
- **Void.** Can a roll pushed by mistake be voided, or its valuation returned to
  `INITIALIZED`? The assessment period dataset intent asks this too.
- **Completeness.** Must a roll have a value for every parcel in its dataset as
  of the legal date, or may some be missing?
- **The upload format:** parquet columns (parcel and improvement public_ids,
  market and assessed values), and whether improvement values must sum to
  anything.
- **Reads that break.** `valuation_id` and `legal_as_of` on the parcel and
  improvement reads change meaning. Is that a `!` change to the public API, or
  can the old fields stay with new descriptions? Does `GetValuations` gain the
  range?
- **Etags:** rolls and their rows each need an etag kind of their own.
- **Fixtures:** at least two rolls with adjacent ranges, a read between them, a
  read outside every roll, and a correction in history.
- **Schema change:** the owner generates the migration
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Out of scope

- Roll types (real or personal property, supplemental rolls). There's one roll
  per timeframe for now.
- Draft rolls in civil-os. Drafts live in Roll Reviewer until they're certified.
  An `INITIALIZED` valuation isn't a draft roll: it holds no values.
- Initializing and finalizing a valuation, and changing its dataset
  ([`../assessment-period-dataset/intent.md`](../assessment-period-dataset/intent.md)).

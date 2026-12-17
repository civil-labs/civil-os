# Intent: certified valuation rolls

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft. Supersedes [`../valuation-legal-time/intent.md`](../valuation-legal-time/intent.md). Depends on [`../archive/object-storage/intent.md`](../archive/object-storage/intent.md) and [`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md). Accepted when merged. |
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
must still be correctable afterwards.

## Proposed outcome

Certified rolls only. Modeling runs have their own tables
([`../modeling-runs/intent.md`](../modeling-runs/intent.md)).

1. **The roll owns the timeframe.** `valuations` gains `legal_valid_range`,
   bounded at both ends (not empty and no infinite bounds), with
   `EXCLUDE USING gist (legal_valid_range WITH &&)`: one certified roll per
   timeframe for the jurisdiction. Every valuation read starts here.
2. **Values have no legal range of their own.** `parcel_valuations` and
   `improvement_valuations` drop `legal_valid_range` and their `no_overlapping_*`
   exclusions. A value never changes partway through a roll, so
   `UNIQUE (parcel_id, valuation_id)` and `UNIQUE (improvement_id, valuation_id)`
   allow one row per record per roll.
3. **One read rule.** `legal_as_of` picks the roll whose range contains it, and
   the roll picks the rows. A read can name a roll (`valuation_id`) or take
   the certified roll at `legal_as_of`. The parcel summary, the improvement read
   and the summed totals agree by construction.
4. **Certification is a push.** Roll Reviewer gets a signed URL, uploads the
   certified roll as one file, and calls `CertifyRoll` with the timeframe and a
   reference to the upload. A batch job checks the file and loads the roll in one
   transaction. Overlapping timeframes, unknown or voided parcels and
   improvements, and duplicate rows reject the whole roll, with the reasons.
5. **Changes after certification are Corrects.** Recertification and every later
   change correct the same roll in system time, following
   [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md). The
   history tables keep the roll as first certified: read it at the
   certification's system time.

## Questions for the spec

- **Roll metadata:** name or assessment period, who certified it and when, the
  uploaded file's reference and checksum, and optionally the modeling runs it
  came from (a nullable link, never a foreign key into run tables).
- **`valuation_date`:** drop it, or keep it as the assessment date, which can
  fall outside the roll's range?
- **Correct verbs.** One Correct per row (`CorrectParcelValuation`), a bulk
  correction uploaded as a file and run as a job, or both? Does each correction
  carry a reason (appeal decision, error correction)?
- **Correcting a roll's range.** Is it allowed? It must still satisfy the
  exclusion constraint.
- **Void.** Can a roll pushed by mistake be voided? It's permanent, and with no
  other records referring to rolls, nothing would block it.
- **Completeness.** Must a roll have a value for every parcel valid in its range,
  or may some be missing?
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

# Intent: write APIs for improvement conditions

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md), the write pattern for records with legal time |
| **Siblings** | [`../improvement-quality-writes/intent.md`](../improvement-quality-writes/intent.md), the same shape; [`../archive/improvement-type-writes/`](../archive/improvement-type-writes/), a lookup without legal time |

## Problem

Improvement conditions (such as "Good" or "Poor", each with the
depreciation it applies) can only be changed by SQL. An appraiser who
recalibrates a condition's depreciation for next year's roll, or adds a
condition, has no API to do it.

Unlike land uses and improvement types, conditions have legal time,
because their modifier feeds valuation and changes from year to year:

- `core.improvement_conditions` is the record: an identity ID, a
  `public_id`, a unique optional `legacy_id`, and `is_voided` with
  `voided_at`.
- `core.improvement_condition_attributes` holds a required `name` and
  `depreciation_modifier` (`numeric(5,4)`) over legal time, with no overlap.
  Names aren't unique.
- Both have history twins and triggers.
- `improvement_attributes.improvement_condition_id` refers to the record
  with `ON DELETE RESTRICT`.
- `GetImprovementConditions` returns every non-voided condition with its
  row valid now, with no `legal_as_of`, bounds or etag. The improvement
  reads join a condition's attributes at the current time too, whatever
  `legal_as_of` asks for.

## Proposed outcome

1. **The legal-time verb set** on `ImprovementsService`, served by the
   writer: `CreateImprovementCondition`, `CorrectImprovementCondition`,
   `ChangeImprovementCondition`, `RetireImprovementCondition`,
   `VoidImprovementCondition`, `MoveImprovementConditionBoundary` and
   `RemoveImprovementConditionBoundary`. A new year's modifier is a
   `Change`; a typo is a `Correct`.
2. **A read with bounds and etags**, taking `legal_as_of`: either
   `GetImprovementConditions` gains them, or a new read does.
3. **Names are unique by `core.normalize_name`** among conditions live at
   the same legal time, if the spec finds that enforceable (see open
   questions).
4. **Retire and void respect references.** Retiring a condition that an
   improvement attribute row uses after the retire time, or voiding one
   any row uses at any time, is `FAILED_PRECONDITION`, naming up to 10
   improvements.
5. **`legacy_id` is set on create only.**
6. **No authorization change.** The default policy lets any authenticated
   caller write.

## Constraints

- **The write pattern** of the template.
- **The sibling is built the same way.** Qualities have the same shape;
  the spec may cover both, and the writer should share code between them.
- **Loaders keep writing by SQL.** No batch writes.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- An admin can create, correct, change, retire, void and move the
  boundaries of a condition through the gateway, and a read at a legal
  time shows the row valid then, with its bounds and a fresh etag.
- A stale etag is `ABORTED`, and the write changes nothing.
- Retiring or voiding a condition still in use is refused and names the
  improvements.
- Writer integration tests cover each RPC and error. Gateway tests map,
  forward `traceparent`, and return `UNAVAILABLE` without a writer. An e2e
  smoke test changes a condition's modifier for a future date.
- `buf breaking` passes, and the public README documents the writes.

## Open questions (carry into spec)

- **Unique names over legal time.** A unique index can't see legal time;
  an exclusion constraint on the normalized name and the range can. Is it
  worth the migration, or are names left non-unique as today?
- **The improvement reads' current-time join.** Should a condition's name
  and modifier on an improvement follow `legal_as_of` once conditions
  change over time? That's a behaviour change to existing reads, and
  probably its own `fix:`.
- **Modifier range.** Should the database bound `depreciation_modifier`
  (for example to `[0, 1]`)?
- **One spec or two.** Covering conditions and qualities in one spec
  saves a round of review; keeping them apart keeps each PR small.

# Intent: write APIs for improvement qualities

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Template** | [`../archive/address-writes/spec.md`](../archive/address-writes/spec.md), the write pattern for records with legal time |
| **Siblings** | [`../improvement-condition-writes/intent.md`](../improvement-condition-writes/intent.md), the same shape |

## Problem

Improvement qualities (construction grades, each with the adjustment it
applies to value) can only be changed by SQL. Recalibrating a grade's
adjustment for a new roll, or adding a grade, has no API.

The tables mirror conditions:

- `core.improvement_qualities` is the record: an identity ID, a
  `public_id`, a unique optional `legacy_id`, and `is_voided` with
  `voided_at`.
- `core.improvement_quality_attributes` holds a required `name` and
  `quality_adjustment_modifier` (`double precision`) over legal time, with
  no overlap. Names aren't unique.
- Both have history twins and triggers.
- `improvement_attributes.improvement_quality_id` refers to the record
  with `ON DELETE RESTRICT`.
- `GetImprovementQualities` returns every non-voided quality with its row
  valid now, with no `legal_as_of`, bounds or etag.

## Proposed outcome

1. **The legal-time verb set** on `ImprovementsService`, served by the
   writer: `CreateImprovementQuality`, `CorrectImprovementQuality`,
   `ChangeImprovementQuality`, `RetireImprovementQuality`,
   `VoidImprovementQuality`, `MoveImprovementQualityBoundary` and
   `RemoveImprovementQualityBoundary`.
2. **A read with bounds and etags**, taking `legal_as_of`.
3. **Names, retire, void and `legacy_id`** follow the condition intent's
   outcomes 3 to 5, with qualities in place of conditions.
4. **No authorization change.**

## Constraints

- **The same as the condition intent's.** The two should be specced
  together or one straight after the other, sharing writer code.

## Success criteria

- As for conditions, with qualities and `quality_adjustment_modifier` in
  their place.

## Open questions (carry into spec)

- **The condition intent's open questions** apply here too.
- **The modifier's type.** It's `double precision` (as is its override on
  improvement attributes), where the depreciation modifier is
  `numeric(5,4)`. Should both become `numeric`, so values written through
  the API round-trip exactly? That's a migration of its own.

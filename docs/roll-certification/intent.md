# Intent: certifying a valuation roll

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Enables** | [`../roll-exports/intent.md`](../roll-exports/intent.md) |

## Problem

An assessment roll is certified once per assessment period: from then on, its
values are the official ones, used for tax bills and defended in appeals. Work
downstream of the roll needs to know which values those are and that they
won't change underneath it. One example is the comparable-sales grids that
defend an assessment period's values in appeals. Another is studies of what
changes to land or improvements do to values at different tax rates.

civil-os has no notion of certification:

- `core.valuations` is a valuation run: `public_id`, `legacy_id`,
  `valuation_date`, `system_updated_at` and `trace_id`. It has no name or
  assessment period, no status, and nothing that says whether it's final.
- `parcel_valuations` and `improvement_valuations` hold each run's market
  and assessed values, with a `legal_valid_range`. Loaders write them by
  SQL, and nothing stops a row of a finished run from being changed.
- All four tables have history twins, so system time can show what a row
  said at any moment. Nothing records the moment that matters.
- `ValuationsService.GetValuations` returns each run's ID and
  `valuation_timestamp` only.

A roll's values also depend on the parcels and improvements they're for:
their attributes, geometry and neighborhoods on the roll's date. Those rows
keep being corrected after certification, so the certified view of them is
the one the database held at the moment of certification.

## Proposed outcome

1. **A valuation has a status**, `DRAFT` or `CERTIFIED`, and a
   certification time. Reads return both.
2. **An RPC certifies a valuation.** It records the time and the caller's
   trace, in one transaction, and runs only on a draft.
3. **A certified valuation's values are frozen.** The database refuses
   inserts, updates and deletes of its `parcel_valuations` and
   `improvement_valuations` rows, whoever writes, loaders included.
4. **The certified view is reproducible.** Anything that reads "the roll as
   certified", starting with the roll exports, reads the parcel,
   improvement and neighborhood rows as they were at the certification
   time, from the history tables. Later corrections to those rows don't
   change it.
5. **Valuations are easier to tell apart:** a name or assessment period,
   so a client can find "the 2027 roll" without knowing its UUID. An
   assessment period need not be a year.

## Constraints

- **The freeze lives in the database.** Loaders write by SQL, so a check in
  the writer alone wouldn't hold. A trigger or constraint on the valuation
  value tables is the likely form; the owner generates the migration
  ([`../../.claude/skills/atlas-migrations/SKILL.md`](../../.claude/skills/atlas-migrations/SKILL.md)).
- **Existing data.** Deployments already hold valuations. Every existing
  one starts as `DRAFT`, so nothing is frozen until someone certifies it.
- **Authorization.** Certifying is a consequential act. The default policy
  allows any authenticated caller; a deployment restricts it in its own
  policy, as for other writes, unless the spec finds a reason to do
  otherwise.
- **Every commit builds:** a proto change lands with its handlers and
  tests.
- **Synthetic data only.**

## Success criteria

- A draft valuation can be certified once, through the gateway, and reads
  show its status and certification time.
- After certification, inserting, updating or deleting one of its value
  rows fails, by API and by SQL, and nothing changes.
- A test corrects a parcel's attributes after certification, and a read of
  the certified view still returns the attributes as they were.
- Existing valuations read as drafts after the migration.

## Open questions (carry into spec)

- **Undoing a certification.** Is it ever allowed, for instance for an
  error found the same day? If so, by which RPC, with what record, and does
  it invalidate exports made from it?
- **Corrections after certification.** Appeals and supplemental rolls
  change values after the roll is certified. Are they a new valuation run,
  with the certified one left untouched, or a separate kind of row?
- **What else is frozen.** Only the value rows, or the valuation run row
  too (its `valuation_date`)? The parcel and improvement rows are left
  writable, and the certified view comes from history; is that enough, or
  must some of them be frozen as well?
- **Assessment period and name.** A unique assessment period per
  deployment, a free-text name, or both? Several runs per period
  (preliminary, final) suggest a name plus a period that isn't unique.
- **Which legal time** the certified view resolves at: `valuation_date`,
  the roll's lien date, or the legal ranges of the value rows themselves
  ([`../valuation-legal-time/intent.md`](../valuation-legal-time/intent.md)
  touches the same question).
- **Creating valuation runs.** Only loaders create them today. Does this
  feature also add `CreateValuation`, or does certification work on runs
  loaders made?
- **Events.** Should certifying emit an event that the exporter listens to,
  or does the exporter poll for certified rolls without an export?

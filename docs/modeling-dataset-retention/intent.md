# Intent: deleting, retaining and pinning modeling datasets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-18 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | The modeling datasets spec (`docs/archive/modeling-datasets/spec.md`, PR #236), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md) |
| **Related** | [`../users/intent.md`](../users/intent.md) (who pinned or deleted), [`../archive/modeling-runs/intent.md`](../archive/modeling-runs/intent.md) (objects that cite a dataset) |

## Problem

The modeling datasets spec stores every dataset requested, and leaves
deletion and retention to later:

- **Nothing is ever removed.** Each request writes a new dataset, even for
  the same arguments. A county of a million parcels makes a dataset of
  about 1 GB, and modelers will request many while they experiment.
- **Nothing can be removed by hand either.** A dataset made by mistake, or
  with the wrong sales window, stays listed forever.
- **Citations alone can't decide what to keep.** The workflow intent keeps
  what a certified roll cites, and input sets and runs will cite the
  dataset they were built from. But a modeling period can take three
  months, with every modeler working from one dataset frozen as of the
  assessment period's legal date (often January 1). For weeks nothing may
  cite it, yet it must not be removed: work in progress, outside civil-os,
  depends on it.

## Proposed outcome

All in the real property assessment module, next to the datasets.

1. **Pins.** A user can pin a dataset to keep it, with a note saying why
   ("base dataset for this assessment period"). A pinned dataset is never
   removed by retention or by hand. Unpinning makes it subject to the
   usual rules again. A dataset may hold several pins (for example, one
   per team using it), and is kept while any is in effect. A pin may have
   an end date, after which it no longer counts.
2. **Citations keep a dataset.** A dataset that a registered object cites
   (an input set, run, cost estimate set, parcel enrichment set, or a
   certified roll's evidence) can't be removed while the citation stands. What a
   certified roll cites is kept for as long as the roll is.
3. **Retention removes the rest.** A periodic job-runner job removes
   datasets that are neither pinned nor cited, once they are older than a
   retention period set per deployment. It removes the files first and then
   marks the catalog row, so a failure leaves at worst an object with no
   live row, which the job retries.
4. **Deleting by hand.** An RPC deletes a dataset now, refused with the
   reason (pinned, or cited and by what) when the rules above keep it.
5. **The rules are visible.** Reading a dataset shows its pins, whether
   anything cites it, and when retention would remove it if nothing
   changes.
6. **A deleted dataset leaves a record.** Its catalog row stays, marked
   deleted with the time and the reason (retention or by hand), so an ID
   in a log, a notebook or a tool's output still says what it was and
   what became of it. Its files are gone, and download requests say so.
7. **One pattern for the module.** Input sets, runs, cost estimate sets and
   both kinds of enrichment set follow the same pin, citation and retention rules when
   they gain deletion, so this design names what's shared.

## Constraints

- **Citations are checked inside the module.** Datasets and the objects
  citing them share the `real_property_assessment` schema, so foreign keys
  can refuse a delete. A citation from outside the schema (from
  `core.valuations`, until valuations move) follows the cross-module
  references rules ([`../cross-module-references/intent.md`](../cross-module-references/intent.md)).
- **Pins are records**, with who made them (once the caller is known,
  [`../users/intent.md`](../users/intent.md)), when, the note and the end
  date. Unpinning ends a pin; it isn't edited away.
- **Policy decides** who may pin, unpin and delete, by method, as for the
  other dataset RPCs.
- **Retention is a deployment setting**, not a constant, and can be off.
- **Synthetic data only**, in fixtures, examples and docs.

## Success criteria

- A dataset pinned for a modeling period is still downloadable after the
  retention period has passed, and is removed by the next retention run
  after its last pin ends.
- A dataset an input set or run cites can't be deleted by hand, and the
  error names what cites it.
- A dataset neither pinned nor cited is removed once older than the
  retention period, and reading it afterwards shows when and why.
- Deleting a dataset removes all its objects from storage.

## Open questions (carry into spec)

- **The default retention period**, and whether it counts from when the
  dataset was made or from when it was last downloaded.
- **End dates on pins**: required, optional or left out? An end date stops
  forgotten pins keeping data forever; a pin per assessment period could
  end with the period.
- **Should a pin name the assessment period it serves**, once assessment
  periods are records?
- **Which citations keep a dataset**: any registered object, or only those
  a certified roll depends on, with uncertified runs and sets subject to
  their own retention?
- **Who may unpin** someone else's pin, once callers are known.
- **Tombstones forever?** Whether deleted datasets' catalog rows are kept
  indefinitely or removed after a longer period.

## Out of scope

- Retention for exports, operations and objects outside the real property
  assessment module.
- Archiving to cheaper storage classes. Storage is cheap per dataset; this
  is about clutter and audit as much as cost.

# Intent: storing modeling runs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft. Depends on [`../archive/object-storage/intent.md`](../archive/object-storage/intent.md) and [`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md). Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

Modelers value parcels with [openavmkit](https://github.com/larsiusprime/openavmkit).
Each run writes its outputs to the modeler's own disk, under
`out/models/<model_group>/…`:

- per-subset predictions and contributions (`contributions_{test,sales,universe}.csv`
  and `params_*.csv`);
- ensemble metadata;
- the `settings.json` the run used.

So:

- **Modelers can't find each other's work.** Picking up a colleague's run, or
  their own from another machine, means passing files around.
- **The defense grid app can't get its input.** It is built on
  [opengrids_engine](https://github.com/JohnKossa/opengrids_engine) and needs a
  run's SHAP contributions: one row per sale with `key`, `key_sale`, one dollar
  column per model feature, `base_value` and `prediction`
  (`base_value + Σ contributions = prediction`).
- **A run's inputs are lost with it.** *(Added 2026-12-14.)* Modelers
  generate assessment neighborhoods (groups of parcels that market evidence
  shows trade as a unit) and land tables with tools such as
  [land_painter](https://github.com/JohnKossa/land_painter), then feed them to
  a run. They are rarely reused in another assessment period or by another
  modeler, but they are evidence for the values in a roll, and must outlive
  the run unchanged. Today they live on the modeler's disk, in each tool's
  own export format. The neighborhood tables hold only neighborhoods with legal
  standing ([`../archive/neighborhood-writes/intent.md`](../archive/neighborhood-writes/intent.md)).

Runs aren't certified values and must stay out of the legal valuation tables
([`../valuation-certification/intent.md`](../valuation-certification/intent.md)).

## Proposed outcome

1. **A run catalog in Postgres**, in its own schema, append-only and not
   bitemporal. A run has a public_id and records:
   - who ran it, and when;
   - the openavmkit version;
   - the settings JSON and the valuation date;
   - its model groups, models and ensemble;
   - the run it was based on, if any;
   - the input sets it used (item 6);
   - free-text notes.

   Model groups stay run settings: their IDs and filters are in the
   settings, and each parcel's group is in the run's files. They aren't
   neighborhoods or input sets.
2. **Run files in object storage**
   ([`../archive/object-storage/intent.md`](../archive/object-storage/intent.md)) as parquet, in
   the shape the tools read and write. Each file has a catalog row with its kind,
   subset, model, checksum and row count. Wide SHAP tables stay in files, not rows.
3. **Keys are civil-os public_ids.** openavmkit's `key` is the parcel's
   public_id, and `key_sale` is the real property transfer's public_id. The keys
   are checked when a run is registered, but stored without foreign keys, so a
   stored run never blocks voiding a parcel or transfer.
4. **Register, then share.** A modeler uploads a run's files through signed URLs
   and registers the run. A batch job checks the files and records the catalog.
   Anyone allowed can then list runs, filter them (by modeler, valuation date,
   model) and download their files.
5. **A grid-ready contributions file.** Each registered run that has sales
   contributions publishes them as one parquet file that opengrids_engine
   reads as is.

Added 2026-12-14, for a run's inputs:

6. **Input sets.** An input set is registered like a run, with signed
   uploads and a checking job, and has a catalog row: a public_id, its kind,
   who made it and when, the tool and version that produced it, the
   valuation date it is meant for, the set it was derived from, if any,
   free-text notes, and each file's checksum and row count. Kinds to start:
   **neighborhood sets** and **land tables**.
7. **Input sets are immutable.** A registered set never changes. A change is
   a new set that names the old one as its source. A set exists before any
   run, and several trial runs can use one set, so a set is its own catalog
   row, not part of a run.
8. **A civil-os format, not any tool's.** Input files follow a documented,
   tool-neutral parquet format that civil-os defines. A neighborhood set is
   at least:
   - an assignment file: one row per parcel, with the parcel's public_id and
     a neighborhood key;
   - a neighborhood file: one row per key, with an optional parent key (for
     nesting to any depth) and an optional label.

   Keys are opaque strings, unique within the set. Converting a tool's
   export into the format happens outside the registration job.
9. **Neighborhoods with legal standing are packaged the same way.** A batch
   job snapshots one definition's assignments as of a date into a
   neighborhood set, recording the definition and the date. An office that
   models with those neighborhoods gets the same provenance as one that
   generates its own.
10. **Runs name their inputs.** Registering a run that names an unknown input
    set fails. Keys in input sets are checked at registration and stored
    without foreign keys, as in item 3, so a set stays as evidence after its
    parcels are split or voided.

## Questions for the spec

- **Producing `base_value`.** openavmkit's tree-model SHAP is approximate for
  XGBoost and CatBoost, isn't checked for additivity by default, and may not
  write `base_value`. Does registration compute
  `base_value = prediction − Σ contributions`, store a `check_delta`, and reject
  runs past a tolerance?
- **Who converts the files:** a small client tool (or an openavmkit export step)
  that writes the agreed parquet files, or the registration job converting
  openavmkit's CSVs?
- **Which files are required.** Universe predictions and sales contributions
  at least? NGBoost's log-space `*_std_*` files are optional, and labelled with
  their units.
- **A predictions table.** Should per-parcel predictions also be rows
  (`run_id, parcel public_id, prediction, prediction_std`), so a run can be
  compared with a certified roll in SQL? SHAP stays in files either way.
- **Ownership and visibility.** Can runs be private to their modeler until
  shared? Can runs be deleted? Deleting a catalog row would leave its files to the
  orphan-cleanup job.
- **Size limits** on uploads, and retention for old runs.
- **Linking to rolls.** A certified roll may record the runs it came from. Does
  anything here need to know that?
- **The land table format.** Tools model land rates differently (units of
  measure, rate curves, adjustment rules). Is a land table set per-parcel
  results (units, unit of measure, rate, land value) with per-neighborhood
  rates, plus its rules as an attachment, or something more structured?
  Does it need a neighborhood set alongside it?
- **From a set to openavmkit.** openavmkit reads neighborhoods as location
  columns, listed specific to general. Does a nested set become one column
  per level, and who names the columns: the set, or the run's settings?
- **Coverage.** Must a neighborhood set place every parcel in the universe,
  or may it cover part of it?
- **Packaging time.** Does the packaging job take any date, or always a
  run's valuation date? Can it pack several definitions into one set?
- **Deleting a set** that a run used: refused, or left to retention rules?

## Out of scope

- Running models in civil-os. Modelers run openavmkit themselves.
- The defense grid app itself, and any opengrids_engine computation.
- Generating neighborhoods or land tables in civil-os, and converters for
  particular tools' exports.
- Writes to neighborhoods with legal standing
  ([`../archive/neighborhood-writes/intent.md`](../archive/neighborhood-writes/intent.md)).
- Certified values ([`../valuation-certification/intent.md`](../valuation-certification/intent.md)).

# Intent: storing modeling runs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft. Depends on [`../archive/object-storage/intent.md`](../archive/object-storage/intent.md) and [`../batch-jobs/intent.md`](../batch-jobs/intent.md). Accepted when merged. |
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
   - free-text notes.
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

## Out of scope

- Running models in civil-os. Modelers run openavmkit themselves.
- The defense grid app itself, and any opengrids_engine computation.
- Certified values ([`../valuation-certification/intent.md`](../valuation-certification/intent.md)).

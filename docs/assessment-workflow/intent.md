# Intent: the real property assessment workflow

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-16 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **New with it** | [`../modeling-datasets/intent.md`](../modeling-datasets/intent.md), [`../cost-estimates/intent.md`](../cost-estimates/intent.md), [`../enrichment-sets/intent.md`](../enrichment-sets/intent.md), [`../valuation-provenance/intent.md`](../valuation-provenance/intent.md) |
| **Lines up** | [`../modeling-runs/intent.md`](../modeling-runs/intent.md), [`../valuation-certification/intent.md`](../valuation-certification/intent.md), [`../roll-certification/intent.md`](../roll-certification/intent.md), [`../roll-exports/intent.md`](../roll-exports/intent.md), [`../valuation-writes/intent.md`](../valuation-writes/intent.md), [`../platform-architecture/intent.md`](../platform-architecture/intent.md) |

## Problem

An assessment office produces an assessment period's roll with several
tools, each run by its own users, that pass their work to one another
through civil-os:

1. **[Land Painter](https://github.com/JohnKossa/land_painter)** draws
   neighborhoods and tunes land tables against sales. It exports each
   parcel's neighborhood and land value, the land tables (one per
   neighborhood: a unit of measure and a rate), and their adjustments
   (multipliers and additions applied to parcels that match a filter on
   their characteristics).
2. **A tool built on [openavmkit](https://github.com/larsiusprime/openavmkit)**
   takes those, with the parcel, improvement and sales data, and runs
   models on the model groups its user picks. A run values each parcel in
   its groups as a whole. Its vacant-land model values the land alone, and
   SHAP contributions explain each prediction.
3. **Cost tools** look each improvement up in a cost book, a schedule of
   construction costs, and estimate its replacement cost new, its
   depreciation and its cost value.
4. **[Roll Reviewer](https://github.com/civil-labs/opencama-roll-reviewer)**
   imports several runs, from openavmkit or other tools, for different
   parcels and neighborhoods, and cost estimates for improvements. Its user
   decides which source's value applies to each parcel and improvement,
   keeps the draft roll, and once the roll is final pushes it to civil-os,
   recording where each value came from.
5. **[opengrids](https://github.com/JohnKossa/opengrids_engine)** takes a
   certified roll and every modeling object behind it, and builds a
   comparable-sales grid for every property in that assessment period. Each
   grid's adjustments must agree with the model that produced the subject's
   value.

Each step needs the step before it to have left its output in civil-os,
unchanged and findable by ID. The intents written so far cover pieces of
this, each on its own, and don't line up end to end:

- **Two intents certify rolls, in incompatible ways.**
  [`roll-certification`](../roll-certification/intent.md) keeps draft
  rolls in civil-os, gives them a `DRAFT`/`CERTIFIED` status, and freezes
  values with a trigger.
  [`valuation-certification`](../valuation-certification/intent.md) keeps
  drafts out of civil-os: Roll Reviewer pushes the certified roll, and later
  changes are corrections. The workflow is the second.
  [`roll-exports`](../roll-exports/intent.md) and
  [`valuation-writes`](../valuation-writes/intent.md) still depend on the
  first.
- **No data to start from.** Land Painter and openavmkit start from the
  jurisdiction's parcels, characteristics, sales and prior values, before
  any roll exists. Roll exports only export certified rolls, and the API is
  paginated at 100 rows. Each modeler assembles CSVs by hand, and nothing
  records which data a land table or run was built on. Land Painter's
  adjustments filter on columns by name, so without that record they can't
  be reapplied.
- **Runs are openavmkit-shaped.** The modeling runs intent records "the
  openavmkit version" and stores files "in the shape the tools read and
  write". Roll Reviewer must also take runs from other tools, so it needs
  one predictions format whatever the tool.
- **A run's contributions arrive without the values they explain.** A grid
  shows each comparable's characteristics and the adjustment for each one.
  The SHAP contributions file holds the dollars, not the square footage or
  the time-adjusted price the model saw. Most of those values are already
  in civil-os, or in an enrichment set. What's missing is a way for a run
  to name them, and the values the run made itself, such as time-adjusted
  prices.
- **Enrichment has no home.** openavmkit enriches parcels with data
  civil-os doesn't hold, such as Census data, distances to water and parks
  from OpenStreetMap, and the office's own columns, such as waterfront
  access. When the models use them, the SHAP contributions explain values
  with them, and opengrids must show them on grids. They aren't civil-os
  fields, their sources drift, and several runs and tools use the same
  ones.
- **A roll records its sources once, optionally, for the whole roll.**
  Valuation certification lists "optionally the modeling runs it came
  from" among its metadata questions. The workflow picks a run per parcel
  and per improvement, and opengrids needs that choice for every value.
- **Parcels and improvements are valued differently.** openavmkit values
  a parcel as a whole, and its land through the vacant model. Land Painter
  values land through land tables. Cost tools value improvements one at a
  time. The roll holds a land, market and assessed value per parcel, and a
  value per improvement. How a parcel's
  value is split, and which tool each part came from, isn't recorded
  anywhere.
- **Cost estimates have no home.** The runs intent stores model runs:
  per-parcel predictions by model group, with SHAP contributions. A cost
  estimate is per improvement, from a cost book, with no model or sales,
  and is only evidence if the book and edition are recorded. The datasets
  intent asks where cost values come from, since civil-os holds none.
- **Roll exports assume the model lives outside civil-os.** They say a
  grid's "SHAP contributions and predictions come from the valuation model,
  not civil-os", and give opengrids the neighborhoods with legal standing
  for its spatial ladder. Once runs and neighborhood sets are stored, the
  grids should use the roll's own sources, and the neighborhoods the runs
  used.
- **The tables aren't the module's.** Valuations are in `core`. The
  platform intent moves assessment's tables into the module's own schema,
  and valuation certification changes `core.valuations` in place. Runs,
  input sets, datasets and rolls belong together in one module.

## Proposed outcome

1. **One module.** Everything in this workflow belongs to the real property
   assessment module ([`../platform-architecture/intent.md`](../platform-architecture/intent.md)):
   - valuations and rolls, moved out of `core`;
   - modeling datasets, input sets, runs and cost estimate sets;
   - their catalog tables, object storage purposes, batch job kinds, RPCs
     and policy package.
   References inside the module may use foreign keys. References to core
   records (parcels, improvements, transfers) are public_ids, checked when
   written.
2. **A chain of immutable, registered objects**, each named by public_id
   and naming what it was made from:

   ```
   dataset ─┬─▶ input sets ──────┐
            │   (Land Painter)   │
            ├─▶ enrichment sets ─┴─▶ runs ───────────┐
            │   (openavmkit,         (openavmkit,    │
            │    other tools)         other tools)   │
            └─▶ cost estimate sets ──────────────────┴─▶ certified roll ──▶ grids
                (cost tools)                             (Roll Reviewer)    (opengrids)
   ```

   civil-os makes the dataset; the tools in brackets make the rest.

   - **A dataset** ([`../modeling-datasets/intent.md`](../modeling-datasets/intent.md))
     is a point in time: a legal date and a system time. Its files are
     built from history on request and never stored. It is what Land
     Painter and openavmkit start from.
   - **An input set** ([`../modeling-runs/intent.md`](../modeling-runs/intent.md),
     items 6 to 10) is a neighborhood set or a land table set. A land table
     set holds its tables and adjustments, and names the neighborhood set
     they apply to. Its per-parcel land values follow from those and the
     dataset, so they are computed, not stored. It names the dataset it
     was built from.
   - **A run** ([`../modeling-runs/intent.md`](../modeling-runs/intent.md))
     holds per-parcel predictions in one format for every tool, and its
     contributions. Of the values its models saw, it stores only those it
     made itself, such as time-adjusted prices or spatial lags, and the
     choices it made, such as which sales it used. Every other feature
     names a dataset or enrichment field. It names its dataset, input sets
     and enrichment sets.
   - **An enrichment set** ([`../enrichment-sets/intent.md`](../enrichment-sets/intent.md))
     holds per-parcel values from outside civil-os, with a dictionary
     defining each field and its source. Runs and land table sets name
     the sets whose fields they use.
   - **A cost estimate set** ([`../cost-estimates/intent.md`](../cost-estimates/intent.md))
     holds per-improvement cost estimates (replacement cost new and
     depreciation; the cost value follows from them) and names its cost
     book, edition and dataset. Land Painter and openavmkit may use one too.
   - **A certified roll** ([`../valuation-certification/intent.md`](../valuation-certification/intent.md))
     records a source for each value
     ([`../valuation-provenance/intent.md`](../valuation-provenance/intent.md)).
     Its values are stored once, in the valuation tables. The uploaded
     file is deleted once it's loaded.
   - **Grids** are built outside civil-os, from the roll and what it cites.
3. **From a roll back to its evidence.** Given a certified roll's ID, a
   client can list every run, input set, enrichment set, cost estimate set
   and dataset behind its values, and
   download their files. That is all opengrids needs.
4. **Drafts stay in the tools.** civil-os stores what a tool registers and
   the certified roll. Land Painter sessions and Roll Reviewer's draft
   rolls stay in those tools.
5. **civil-os stores, checks and serves. It never runs the tools.**
   Registering an object checks it (files, checksums, keys, the objects it
   names) in a batch job ([`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md)).

### Changes to existing intents

These follow from the outcome. Each is made in that intent, or its spec,
when its work starts:

- **[`roll-certification`](../roll-certification/intent.md) is
  superseded** by valuation certification, whose push model the workflow
  uses. Its useful parts move there:
  - the certified view of parcel and improvement rows, read from history at
    the certification time;
  - roll names and assessment periods;
  - its open questions on undoing a certification and on what else is
    frozen.
  Roll exports and valuation writes then depend on valuation certification
  alone.
- **[`modeling-runs`](../modeling-runs/intent.md):**
  - A run records the tool and its version, not the openavmkit version.
  - A run has a required, tool-neutral predictions file: per parcel, the
    model group and market value, with land value when the run has one.
    Tool-specific files are optional.
  - A run stores only the feature values it made itself, beside the
    contributions, and the choices it made (the sales it used, its
    training and test split). Every other feature names a dataset or
    enrichment field, so its values aren't copied.
  - Its "grid-ready contributions file" (item 5) is dropped: it would
    copy the contributions. opengrids reads the contributions file.
  - Neighborhoods with legal standing (item 9) aren't snapshotted into a
    neighborhood set. That set is a reference instead: a definition at a
    legal date and system time, built from history on request, as a
    dataset is.
  - Runs and input sets name the dataset they were built from, and the
    enrichment sets whose fields they use.
  - A land table set holds the tables and their adjustments, with filters
    on dataset or enrichment fields, and names its neighborhood set. Its
    per-parcel results are computed, from a formula civil-os documents,
    not stored.
  - This answers its question on linking runs to rolls: rolls cite runs,
    and a run a certified roll cites can't be deleted.
- **[`valuation-certification`](../valuation-certification/intent.md):**
  - Its roll lives in the module's schema.
  - Its upload carries a source for each value, as in the provenance
    intent.
  - The uploaded file is deleted once its rows are loaded. The roll
    records the file's checksum, not the file.
- **[`roll-exports`](../roll-exports/intent.md):**
  - A roll's export carries each value's source.
  - The grids' contributions and spatial ladder come from the runs and
    neighborhood sets the roll cites.
  - Its "exports of current data" question becomes the datasets intent.
  - The two share one exporter and one file schema.
  - Exports are built on request from history and expire, as datasets
    are. They are never stored.

## Constraints

- **Formats are civil-os's, not a tool's.** Every file a tool registers or
  downloads follows a documented, versioned, tool-neutral parquet format.
  Converting a tool's own export is outside civil-os: a small client step
  in each tool.
- **Registered objects never change.** A change is a new object naming the
  old one, as the runs intent already says for input sets.
- **Only new data is stored.** A registered object holds only data that
  exists nowhere else in civil-os:
  - **Nothing civil-os can rebuild is stored.** Data in civil-os's tables
    is named by a point in time and rebuilt from history. That covers
    datasets, roll exports and neighborhood sets of neighborhoods with
    legal standing.
  - **Nothing another object holds is copied.** An object names the other
    object's fields instead.
  - **Nothing computable is stored.** That covers per-parcel land values
    from a land table set, and cost values from replacement cost and
    depreciation. civil-os documents each formula and computes the values
    when a file is built or a roll is checked.
  - **A revision stores only what changed.** A new object naming its
    source holds only the rows or columns that differ. The full set is
    assembled on request.
  - **Uploads that are loaded into tables are deleted once loaded.**
  - **Built files are a cache.** Files civil-os builds on request expire,
    and are built again when asked for.
  The one exception is the certified roll. Its values are the legal
  record, read by every parcel read and tax figure, so they are stored
  in the valuation tables even when they equal a run's prediction. They
  are frozen there, not left to depend on a file in object storage.
  When opengrids pulls a roll and its evidence, no file it downloads
  repeats another's data, apart from those values.
- **Evidence outlives its parcels.** Keys to core records are checked when
  an object is registered and stored without foreign keys. Voiding or
  splitting a parcel never changes a run, a set or a certified roll.
- **What a certified roll cites is kept** for as long as the roll is.
- **Synthetic data only**, in fixtures, examples and docs.
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Success criteria

- An end-to-end test on synthetic data works through the gateway only:
  1. request a dataset and download it;
  2. register a neighborhood set and a land table set built from it;
  3. register two runs that name the dataset and the sets, each covering
     different model groups;
  4. register a cost estimate set built from the dataset;
  5. certify a roll whose values cite one run or the other, parcel by
     parcel, a land table set for land, and the cost estimate set for some
     improvements;
  6. from the roll's ID alone, list every run, set and dataset behind each
     value, and download the files an opengrids example needs to build a
     grid for a parcel valued by each run.
- Every intent named in "Lines up" agrees with this one, or says where it
  differs.

## Open questions (carry into the specs)

- **The module's ID.** The platform and object storage docs use
  `assessment` (`assessment/rolls/...`,
  `CIVIL_OS_JOB_RUNNER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL`). Is real
  property assessment that module, or will personal property, exemptions
  or appeals be modules of their own, and the ID say which this is?
- **Order of work.** Datasets come first, since input sets and runs name
  them. Then input sets, runs, valuation certification with provenance, and
  exports. Does moving valuations out of `core` come before certification,
  or with it?
- **Roll values and predictions.** A roll value taken unchanged from a
  run repeats that run's prediction. Is that copy acceptable, as the legal
  record, or should runs' predictions be rows that a roll value can point
  to rather than repeat?
- **Computed values and tolerance.** A land value computed from a land
  table set must match the tool's to the cent. Does the format pin
  rounding, and does certification recompute every cited value?
- **Grids back in civil-os.** opengrids' grids defend values in appeals.
  Should a roll's grids be registered in civil-os too, like runs, or stay
  with the grid application?
- **Visibility.** Can a modeler's datasets, sets and runs be private until
  shared, and do any become public once a roll that cites them is
  certified?
- **Who may register what.** Is registering a run, a set or a roll open to
  any authenticated caller in the default policy, as writes are today?

## Out of scope

- The tools themselves, and converters between their exports and civil-os's
  formats.
- Running models, drawing neighborhoods, reviewing rolls or building grids
  in civil-os.
- Draft rolls and Land Painter sessions.
- Personal property and other roll types.

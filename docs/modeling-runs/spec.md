# Spec: modeling runs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-31 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md), as amended by [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Lines up with** | The draft input sets standard, [PR #251](https://github.com/civil-labs/civil-os/pull/251) |

A run is one finished set of model values for a dataset's parcels, with the
evidence behind them. This spec defines the files a modeling tool uploads, the
checks civil-os makes, and the API to upload, list and download runs. It covers
runs only, not input sets. The order of work goes in `plan.md`, once this is
accepted.

## Problem

See the intent. In short: a run stays on the disk of the tool that made it, so
colleagues can't find it, a certified roll can't cite it, and
[opengrids](https://github.com/JohnKossa/opengrids_engine) can't get the
contributions it builds grids from.

## Decisions

| Question | Decision |
|---|---|
| First version | **Contributions are included, there's no deletion, and [Model Runner](https://github.com/civil-labs/opencama-model-runner) uploads first** (owner, 2026-12-31). The API is open to any tool. |
| Who converts files | **The tool.** civil-os checks files and never changes them (owner, 2026-12-15). |
| Required files | **Manifest, settings, predictions and sales.** Contributions are optional in the format, since some tools can't make them. Model Runner always sends them, and grids need them. |
| Which model's results | **Only the final one for each group**, such as the ensemble. Comparing the models inside a run stays in the tool. A file for the others can be added later without breaking anything. |
| Land values | **A run values either whole properties or land alone, and says which.** Every part of the format then explains a land value as fully as a property's: contributions, weights and a ratio study. A land value with nothing behind it couldn't be defended ([Land runs](#land-runs)). |
| Ensembles | **A run says how each ensemble combined its models, and each row's weights** (owner, 2026-12-31). A median takes each row from the middle model, so neighboring parcels can be explained by different models. Readers need to see that ([Model weights](#model-weights)). |
| `base_value` | **Written by the tool.** civil-os checks that each row adds up and never fills in the gap, which would hide the errors the check is for ([Adding up](#adding-up)). |
| Feature values | **A variable names a dataset field if the model saw exactly that value.** Otherwise the run stores the values ([Variables](#variables)). |
| Predictions as rows | **No, files only.** Values reach the database when a roll is certified. |
| Input sets | **Can't be named yet.** They're added in a minor version once civil-os can register them ([Later additions](#later-additions)). |
| Checking keys | **Against the dataset's files, not the live tables.** The dataset is what the run valued, and it never changes. |
| Visibility | **Everyone policy allows** (owner, 2026-12-15). The default policy lets any signed-in caller use every RPC here, as for datasets. |
| Who uploaded it | **Not recorded yet**, as for datasets. It waits for [`../users/intent.md`](../users/intent.md). |
| Which service | **job-runner issues upload URLs and runs the check. database-reader serves the rest.** job-runner already writes to the bucket and this schema, so no other service needs to. |

## The files

| File | Required | One row per |
|---|---|---|
| `manifest.json` | Yes | |
| `settings.json` | Yes | |
| `predictions.parquet` | Yes | Valued parcel |
| `sales.parquet` | Yes | Sale the models used |
| `contributions_parcels.parquet` | No | Valued parcel |
| `contributions_sales.parquet` | No | Sale in `sales.parquet` |
| `parcel_features.parquet` | If a variable needs it | Valued parcel |
| `sale_features.parquet` | If a variable needs it | Sale in `sales.parquet` |
| `parcel_model_weights.parquet` | With `contributions_parcels`, if a group's ensemble is `median`, `mean` or `local` | Valued parcel and model |
| `sale_model_weights.parquet` | With `contributions_sales`, if a group's ensemble is `median`, `mean` or `local` | Sale and model |
| `allocations.parquet` | If `land_method` is `allocation` | [Allocation area](#allocation) |

The rules match the draft input sets standard, which doesn't have the one on
encodings:

- **IDs** are civil-os public IDs: lower-case UUIDs with hyphens, as strings.
- **Names are exact.** A missing required file, column or key is an error, and
  so is one this spec doesn't list.
- **Missing values** are null. `NaN` and infinity are errors.
- **Numbers** may be `float`, `double` or `decimal`. Money is in the dataset's
  currency.
- **Encodings** may be any of Parquet's except `DELTA_BYTE_ARRAY`, which can
  unpack a few kilobytes into gigabytes. Common tools don't use it by default.
- **Row order** never matters.
- **No personal data:** no names of owners, buyers or sellers, in any file.
  civil-os can't check this for `settings.json` or notes, so it's the tool's job.

### `manifest.json`

```json
{
  "format": "civil-os.modeling-run",
  "format_version": "1.0",
  "dataset_id": "3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10",
  "revises_id": null,
  "value_kind": "property",
  "property_run_id": null,
  "land_method": null,
  "land_method_description": null,
  "valuation_date": "2026-01-01",
  "tool": {"name": "Model Runner", "version": "0.2.0"},
  "notes": "Second pass, without the 2021 sales.",
  "model_groups": [
    {"id": "houses", "name": "Houses", "models": ["lightgbm", "mra", "multi_mra"], "ensemble": "median", "ensemble_description": null}
  ],
  "variables": [
    {
      "name": "land_use",
      "label": "Land use",
      "type": "string",
      "field": {"source": "dataset", "name": "land_uses.name"}
    },
    {
      "name": "bldg_area_sq_m",
      "label": "Building area",
      "type": "number",
      "field": {"source": "run", "unit": "sq_m"},
      "description": "Sum of improvements.area_sq_m over the parcel's buildings"
    }
  ]
}
```

| Key | Meaning |
|---|---|
| `format`, `format_version` | As shown. civil-os refuses a version it doesn't know. |
| `dataset_id` | The dataset the run was made from |
| `revises_id` | The run this one is a new version of, or null. It must have the same `value_kind`, and may be of another dataset. |
| `value_kind` | `property` if the values are for land and buildings together, or `land` for [land alone](#land-runs) |
| `property_run_id` | For a land run, the property run that goes with it, or null. It must be a `property` run of the same dataset and valuation date. Always null for a property run. |
| `land_method` | For a land run, [how the land was valued](#land-runs): `vacant_sales`, `buildings_zeroed`, `residual`, `allocation` or `other`. Null for a property run. |
| `land_method_description` | How an `other` method works, or where an `allocation`'s values and shares came from. Required for those two, and may be null for the rest. Null for a property run. |
| `valuation_date` | The date the values are for, as `YYYY-MM-DD`. It must be a real date, and has no time or time zone. Usually the dataset's legal date, but a tool may let its user choose another. |
| `tool` | What made the run. Both parts are required. |
| `notes` | Free text, or null |
| `model_groups` | Each group with values: its ID in the files, its name, and the models behind its final value. With more than one model, `ensemble` says how they were combined: `median`, `mean` (weighted or not), `local` (one model chosen by location) or `other`. With one model it's null. `ensemble_description` says how an `other` ensemble works, such as "Ridge regression stacked on three models". It's required for `other`, and may be null for the rest. |
| `variables` | Every variable in the final models. Empty only if the run has no contributions. |

### `settings.json`

The tool's own settings, as any JSON object. civil-os stores it without reading
it. It should be enough to repeat the run in that tool, including decisions
about individual sales and the versions of any libraries that matter.

### `predictions.parquet`

| Column | Type | |
|---|---|---|
| `parcel_id` | string | Unique. In the dataset, and in effect on its legal date |
| `model_group` | string | One of the manifest's groups |
| `value` | number | The final value: of the whole property, or in a land run, of the land as if vacant |
| `allocation_area` | string | Only if `land_method` is `allocation`: the parcel's [area](#allocation) |

A run needn't value every parcel. Negative values are allowed and counted,
since a run is a record of what the models said, not a roll.

### `sales.parquet`

| Column | Type | |
|---|---|---|
| `sale_id` | string | Unique, and in the dataset |
| `model_group` | string | One of the manifest's groups |
| `adjusted_price` | number or null | The price the models used, if it isn't the dataset's, such as one adjusted for time |
| `fold` | int32 or null | Which test fold held the sale out. Null if it was only trained on. |
| `held_out_value` | number or null | The final model's value for the sale when it was held out. The column may be left out if no sale is in the ratio study. |
| `in_ratio_study` | boolean | Whether the tool judged its results on this sale |
| `is_vacant` | boolean | Whether the tool treated it as a sale of vacant land. Datasets don't say. |

`held_out_value` lets anyone repeat the run's ratio study. The predictions
can't do that, because the final models trained on the same sales.

`fold` shows how each sale was tested: sales with the same number were held out
together. A reader can then see whether one fold did much worse, or whether
related sales were split between training and testing, and another model can be
tested on the same split.

Three rules keep these columns consistent:

- **A sale in the ratio study has a `held_out_value`.** Otherwise the study
  couldn't be repeated. A tool that doesn't hold sales out sets
  `in_ratio_study` to false for all of them.
- **A sale with a `held_out_value` has a `fold`.** A tool with a single set of
  test sales gives them all the same number.
- **In a land run, a sale in the ratio study has `is_vacant` true.** Only a
  vacant sale's price is a price for land.

The sale's parcels aren't here, because the dataset has them in `sale_parcels`.
Sales the tool left out aren't here either. The reasons belong in
`settings.json`.

### The contributions files

How much each variable adds to each value, in money: SHAP values for tree
models, or the equivalent for linear ones.

| Column | `_parcels` | `_sales` | Meaning |
|---|---|---|---|
| `parcel_id` | Yes | | |
| `sale_id` | | Yes | |
| `base_value` | Yes | Yes | What the contributions are added to |
| `prediction` | | Yes | The final model's value for what was sold, as it was then |
| One per variable | Yes | Yes | What the variable adds. The column has the variable's name. |

- **Rows match exactly:** `contributions_parcels` has the parcels of
  `predictions`, and `contributions_sales` has the sales of `sales`.
- **`contributions_parcels` has no `prediction`,** since it would repeat
  `value`.
- **A null means the variable isn't in any of that group's models.** So within a
  group, a column is either all null or has no nulls. A variable that's only
  missing from the models with weight in a row is 0 there.
- **A categorical variable is one column.** A tool that splits it into one
  column per category adds them back together.

#### Adding up

`base_value` plus a row's contributions should equal its value. Some tools'
contributions are approximate, so small gaps are allowed:

- A row's **gap ratio** is the size of its gap divided by the size of its value,
  or by 1 if the value is smaller than that. Signs are ignored.
- A row is **off** if its gap ratio is more than 0.05. Model Runner already uses
  5%.
- A file is refused if any group has more than 1% of its rows off, and more than
  one row off. So a few odd parcels don't block a run, nor does one odd sale in a
  small group. Contributions in log units, or from another run, do.
- One refused file refuses the whole run, including its other groups.
- The largest gap ratio and the number of rows off are stored for each group, in
  [`modeling_run_model_groups`](#tables), and returned with the run. So a reader
  can judge a run that passed.

An ensemble's contributions can add up without meaning much, if the tool
defines the base as whatever is left over. civil-os can't detect that, because
it doesn't see the separate models. Model Runner checks it, and shouldn't
publish contributions that fail.

### Model weights

In a `median`, `mean` or `local` ensemble, the contributions are the models'
contributions, multiplied by each model's weight in that row and added up. The
weights files hold those weights:

| Column | Type | |
|---|---|---|
| `parcel_id` or `sale_id` | string | The row the weight is for |
| `model` | string | One of the group's `models` |
| `weight` | number | More than 0, and at most 1. A row's weights add up to 1, within 0.00001. |

Models with no weight in a row aren't listed. With a median of three models,
each parcel usually has one entry, with weight 1.

Every parcel and sale in a `median`, `mean` or `local` group has its weights
here. Groups with one model aren't listed, and nor are `other` groups. If that
leaves no groups, the files are left out.

`other` is only for an ensemble that can't be written as weights that add up to
1, such as most stacking. An average with fixed weights, such as 50/30/20, is a
`mean`. For `other`, civil-os stores the tool's `ensemble_description` but can't
check it. The contributions still have to [add up](#adding-up).

`sale_model_weights` goes with the values in `contributions_sales`, not with
`held_out_value`, whose weights may differ.

civil-os checks that the weights are complete and add up. It can't check that
they're the right ones, because it doesn't have the separate models' values.

### Variables

Each entry in `variables` says where the values the model saw can be found.

| Key | Meaning |
|---|---|
| `name` | Lower-case letters, digits and underscores, starting with a letter, up to 63 characters. Unique, and not another column name in this spec. |
| `label` | What to show people |
| `type` | `number`, `boolean` or `string` |
| `field` | Where the values are, as below |
| `description` | How the run made the value. Required when `source` is `run`. |

**`"source": "dataset"`** means the value is in the dataset, unchanged, for the
parcel on the dataset's legal date, or for a sale, on the date of the sale.
`name` is one of:

- a column of `parcels`, including `properties.*`;
- a numeric column of `parcel_geometry`;
- a column of `land_uses` or `land_use_types`, for the parcel's land use;
- a column of `neighborhoods`. The field then also has a
  `neighborhood_definition_id`, since a parcel has a neighborhood in each
  definition.

**`"source": "run"`** means the run worked the value out. The values are in
`parcel_features.parquet` and, if the run has `contributions_sales`, in
`sale_features.parquet`. Each has its ID column and one column per run-made
variable, under the variable's name. `unit` is optional.

Anything the tool summed, filled in, chose or calculated is run-made. That
includes a building's year built, because a parcel can have several buildings
and the tool chose one. It repeats some dataset values where a parcel has one
building, but the alternative is for every reader to copy each tool's rules
exactly, and a small difference would give a grid the wrong characteristics.

The draft input sets standard allows fewer dataset fields: those of `parcels`
and `parcel_geometry`. The names mean the same where both allow them.

### Land runs

A property run can't explain a land value. Its base value isn't split between
land and buildings, and a variable such as location adds to both. So land
values come from a run of their own, with `value_kind` `land`. It has the same
files, checks and rules, and these differences:

- **Each `value` is for the land as if vacant**, whether or not the parcel has
  buildings. `contributions_parcels` adds up to that land value.
- **The ratio study uses vacant sales only.**
- **`property_run_id`** names the property run it goes with, if there is one, so
  a reader can compare the two. civil-os doesn't compare them. Land can be worth
  more than the property, for example where a building is due to be demolished,
  so that's for the person reviewing the roll.

A tool that makes both kinds of value uploads two runs, the property run first.

**`land_method`** decides what the sales rows hold. In every case,
`held_out_value` and `prediction` value the same thing as the price the models
used, so they can be compared with it:

| `land_method` | How it works | Sales listed | Price used | `held_out_value` and `prediction` |
|---|---|---|---|---|
| `vacant_sales` | A model of vacant sales | Vacant | The sale's, adjusted for time or not | The land |
| `buildings_zeroed` | A property model, with the buildings set to zero for each parcel | Vacant and improved | The sale's, adjusted for time or not | What was sold, with any buildings |
| `residual` | A model of what's left after subtracting the buildings' value | Vacant and improved | `adjusted_price`, with the buildings taken out | The land |
| `allocation` | A share of what's typical in each area, spread by land size ([Allocation](#allocation)) | Any used to set or test the shares, or none | The sale's if vacant, otherwise `adjusted_price`, with the buildings taken out | The land |
| `other` | Anything else, including groups or models that use different methods | Either | As described | The same thing as the price |

civil-os checks what it can: with `vacant_sales`, every sale has `is_vacant`
true, and with `residual` or `allocation`, every sale that isn't vacant has an
`adjusted_price`. It can't check that the method is the one the tool used.

With `buildings_zeroed`, the zeros are values the run made, so those variables
are stored in the features files. The contributions add up, but they start from
the average property and take the buildings off, which is a weaker explanation
than a model of land alone.

A land table set also explains its land values, and a roll can cite one
directly. A land run is for land values that come from a model.

#### Allocation

This is the "Right Way" in Lars Doucet's
[Valuing Land: The Simplest Viable Method](https://blog.landeconomics.org/p/valuing-land-the-simplest-viable).
Each area, usually a neighborhood, gets one land rate, and every parcel in it is
valued at that rate:

```
land rate = land_share × typical_value / typical_land_area_sq_m
value     = land rate × the parcel's land area, with any adjustments
```

His "Least We Can Do" is the same with one share for the whole jurisdiction,
even a guessed one. It needs only whole-property values and neighborhoods, and
no sales. Shares set area by area, from vacant or teardown sales, fit the same
file.

`allocations.parquet` has one row for each area in `predictions`:

| Column | Type | |
|---|---|---|
| `allocation_area` | string | Unique |
| `land_share` | number | The share of the typical property's value that's land. More than 0, and at most 1. |
| `typical_value` | number | The whole-property value of a typical property in the area, such as the median. More than 0. |
| `typical_land_area_sq_m` | number | The land area of a typical property there. More than 0. |

- **A share of each parcel's own value isn't `allocation`.** It gives a better
  building more valuable land, so the result isn't the land as if vacant. The
  article calls this the "Wrong Way". A tool that does it uses `other`.
- **`land_method_description` says where the numbers came from**, such as
  "Medians of the property run's values, by legal neighborhood. One share of 20%
  for the whole county, assumed." If the typical values came from a property
  run, `property_run_id` names it.
- **Adjustments**, such as a curve for lot size, or a flood plain, are variables
  in the contributions files, so that the effect of each can be seen.
- **Without sales**, `sales.parquet` has no rows and there's no ratio study. A
  tool can still list vacant sales to test the result. A sale that wasn't used
  to set the shares or typical values counts as held out.
- **civil-os doesn't recalculate the values**, since it doesn't know a tool's
  adjustments. A reader can work out each rate from the file.

### What opengrids gets

`contributions_sales` holds what opengrids needs for each sale: a money column
for each variable, `base_value` and `prediction`. The grid application still
has to:

- look up each sale's parcel, price, date and location in the dataset;
- take characteristics from the fields named in `variables`, or from the
  features files;
- tell opengrids that its sale key is `sale_id`;
- for a grid of land values, use a land run and only its vacant sales;
- allow for mixed models. opengrids fits each rate, such as money per square
  metre, over a pool of sales. If different models explain those sales, the rate
  may match none of them. The weights show when that happens. What to do about
  it, such as fitting only on sales explained by the subject's model, is up to
  the grid application.

A sale of several parcels has one row here and several in the dataset. Whether
a grid can use it is up to the grid application.

### Later additions

Each is a new optional key or file, so a minor version:

- `input_set_ids` and the field source `set`, when civil-os can register input
  sets. A run and its sets must name the same dataset.
- `enrichment_set_ids` and a field source for them.
- Predictions from each model, not only the final one.

Nothing in version 1.0 depends on parts of the input sets draft that may still
change. Until then, a run that used a tool's own neighborhoods or land tables
stores the resulting values as run-made variables, and names the tool in their
descriptions.

## Uploading a run

1. **Ask for upload URLs** with `CreateModelingRunUploadUrls`, giving each
   file's name, size, type and SHA-256. The answer has an upload ID and a signed
   URL for each, valid for 15 minutes.
2. **Upload** each file to its URL.
3. **Register** with `CreateModelingRun`, giving the upload IDs. It returns an
   operation.
4. **Follow the operation.** On success its response is the run. On failure its
   error lists what's wrong.

An upload URL that expires before it's used is replaced by asking again. Uploads
never registered are deleted after 7 days by the bucket's `pending/` rule.

### The job

Kind `real_property_assessment.modeling_run`, with 3 attempts and a 2-hour
timeout. Each attempt:

1. returns the run if an earlier attempt already recorded it;
2. checks each upload's size and SHA-256 and copies it to its permanent key;
3. checks the contents against the rules above;
4. in one transaction, inserts the run and its groups and marks its files
   recorded;
5. deletes the pending uploads.

So a run is complete or absent.

**Two operations for the same uploads make one run.** The transaction locks the
uploads' rows. An operation that finds them already recorded as one run, with no
file missing or extra, returns that run. If they don't match one run exactly, it
fails with `ALREADY_EXISTS`.

**Problems are reported together.** The job fails with `INVALID_ARGUMENT` and a
`google.rpc.BadRequest` with one entry for each problem: the file and column,
what's wrong, how many rows, and up to 5 example IDs. It lists at most 100. A
problem that prevents further checks, such as an unreadable file, stops the
checks that depend on it but not the others.

**Memory.** Files are read from the bucket by range, one column at a time, and
never written to local disk. The job keeps the IDs and one running total per
row. The plan sets a bound and tests it on generated runs of 100,000 and
250,000 parcels, as for datasets.

**Untrusted files.** Before reading rows, the job refuses a Parquet file with
more rows than the dataset has parcels or sales, or more than 500 columns. A
weights file has a row for each model, so its limit is that many times the most
models in any group. It also refuses a Parquet footer over 16 MiB, and a file
that needs more than 256 MiB of memory to read one column. Those stop a small
file from unpacking into a huge one.

**A failed check leaves its copies in the bucket.** Nothing refers to them, and
the object storage spec's planned cleanup job will delete them. That job doesn't
exist yet, so tools should check their own files first.

## Storage

| Module | Purpose | Max size | Content types |
|---|---|---|---|
| `real_property_assessment` | `modeling-runs` | 5000 MiB per file; 1 MiB for the manifest, 10 MiB for settings | `application/vnd.apache.parquet`, `application/json` |

Permanent keys are
`real_property_assessment/modeling-runs/<upload id>.<ext>`. They don't include
the run's ID, which doesn't exist until the checks pass.

**Size and time:** these numbers barely compress, so a contributions file is about
10 bytes per parcel per variable. Measured with `mise run perf:runs` on generated
runs with every file but `allocations`, 30 variables, a median of three models,
and one sale for every five parcels:

| Parcels | `contributions_parcels` | Whole run | Time to check | Peak memory |
|---|---|---|---|---|
| 100,000 | 35 MB | 68 MB | 0.2 s | 29 MiB |
| 250,000 | 80 MB | 161 MB | 0.6 s | 58 MiB |

The time is from a local disk. In the job, reading from the bucket takes most of
it. By the same rates, a million parcels is about 650 MB.

### Tables

In the `real_property_assessment` schema. Runs are never changed or deleted.

**`modeling_runs`:** `modeling_run_id`, `public_id`, `modeling_dataset_id`,
`revises_id`, `value_kind`, `property_run_id`, `land_method`,
`land_method_description`, `valuation_date`, `format_version`, `tool_name`,
`tool_version`, `notes`, `operation_id` (unique), `created_at`,
`system_updated_at`, `trace_id`. The dataset, the earlier run and the property
run are foreign keys, since they're in the same module. So a dataset can't be
deleted while a run uses it.

**`modeling_run_model_groups`:** `modeling_run_model_group_id`, `public_id`,
`modeling_run_id`, `position`, `group_key` (the manifest's `id`), `name`,
`models` (`text[]`), `ensemble`, `ensemble_description`, `parcel_count`,
`negative_value_count`, `sale_count`, `parcel_largest_gap_ratio`,
`parcel_rows_off_count`, `sale_largest_gap_ratio`, `sale_rows_off_count`. The
last four come from
[Adding up](#adding-up): the `parcel_` pair is null without
`contributions_parcels`, and the `sale_` pair without `contributions_sales`.
Unique on the run and `group_key`, and on the run and `position`.

**`modeling_run_files`:** the object storage spec's catalog columns, plus `name`,
`row_count` (null for JSON) and `modeling_run_id`. A row is inserted as `pending`
when its URL is issued, before there's a run, so `modeling_run_id` is null until
the file is recorded. A check constraint makes sure a recorded file has its
`name` and its run. Unique on the run and `name`.

Parcel and sale IDs appear only in files, so a run never blocks changes to a
parcel or a transfer.

## Public API

Added to `civil/public/modeling/v1/modeling.proto`, beside the datasets API.
Everything new is below. The `storage`, `operations` and `pagination` messages it
uses already exist.

```proto
// Modeling runs: the values one run of a modeling tool gave a dataset's
// parcels, with the evidence behind them, as Parquet and JSON files.
//
// A run is made from files the tool uploads, and never changes afterwards. The
// files are a versioned contract, documented in the public API README.
service ModelingRunsService {
  // Returns an upload URL for each file, valid for 15 minutes. Ask again for
  // one that expires. Files not registered within 7 days are deleted.
  //
  // `INVALID_ARGUMENT`, naming the file, when one is too large or of the wrong
  // type, and `UNAVAILABLE` on an instance that doesn't run jobs.
  rpc CreateModelingRunUploadUrls(CreateModelingRunUploadUrlsRequest) returns (CreateModelingRunUploadUrlsResponse) {}

  // Starts checking and recording uploaded files as a run, and returns the
  // operation to follow (`OperationsService.GetOperation`). When it succeeds,
  // its response is the `ModelingRun`. When the files break a rule, it fails
  // with `INVALID_ARGUMENT` and a `google.rpc.BadRequest` listing the problems,
  // and there's no run.
  //
  // Fails at once with `INVALID_ARGUMENT` when a required file is missing or
  // one is given twice, `NOT_FOUND` when an upload doesn't exist,
  // `ALREADY_EXISTS`, naming the run, when an upload already belongs to one,
  // and `UNAVAILABLE` on an instance that doesn't run jobs. Safe to retry: the
  // same uploads never make two runs.
  rpc CreateModelingRun(CreateModelingRunRequest) returns (CreateModelingRunResponse) {}

  // Returns the run. `NOT_FOUND` when it doesn't exist, which includes one
  // still being checked.
  rpc GetModelingRun(GetModelingRunRequest) returns (GetModelingRunResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }

  // Returns the runs, newest first (by `create_time`, then ID), optionally only
  // those of one dataset, one value kind, or both.
  rpc ListModelingRuns(ListModelingRunsRequest) returns (ListModelingRunsResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }

  // Returns a signed URL for each file asked for, valid for 15 minutes.
  // `NOT_FOUND` when the run doesn't exist, and `INVALID_ARGUMENT`, naming the
  // file, when the run doesn't hold one asked for.
  rpc GetModelingRunDownloadUrls(GetModelingRunDownloadUrlsRequest) returns (GetModelingRunDownloadUrlsResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }
}

message CreateModelingRunUploadUrlsRequest {
  // The files to upload, each at most once.
  repeated ModelingRunUploadFile files = 1 [
    (buf.validate.field).repeated.min_items = 1,
    (buf.validate.field).cel = {
      id: "files.distinct_names"
      message: "each file must have a different name"
      expression: "this.map(f, f.name).unique()"
    }
  ];
}

message ModelingRunUploadFile {
  ModelingRunFileName name = 1 [(buf.validate.field).enum = {
    defined_only: true
    not_in: [0]
  }];

  // Its size, media type and checksums. The type is `application/json` for the
  // manifest and settings, and `application/vnd.apache.parquet` for the rest.
  civil.public.storage.v1.UploadRequestFields file = 2 [(buf.validate.field).required = true];
}

message CreateModelingRunUploadUrlsResponse {
  // One per file, in the order asked.
  repeated ModelingRunUpload uploads = 1;
}

message ModelingRunUpload {
  ModelingRunFileName name = 1;

  // Where to upload it, and the upload ID to register it with.
  civil.public.storage.v1.UploadTarget target = 2;
}

message CreateModelingRunRequest {
  // The run's uploads, from `CreateModelingRunUploadUrls`, one for each file.
  // Everything else about the run comes from its manifest.
  repeated string upload_ids = 1 [(buf.validate.field).repeated = {
    min_items: 1
    max_items: 100
    unique: true
    items: {
      string: {uuid: true}
    }
  }];
}

message CreateModelingRunResponse {
  // The operation checking the files. Its response is a `ModelingRun`.
  civil.public.operations.v1.Operation operation = 1;
}

// A recorded run. Nothing changes it.
message ModelingRun {
  // The run's UUID.
  string id = 1;

  // The dataset it was made from.
  string dataset_id = 2;

  // The run it's a new version of. That run has the same `value_kind`, may be
  // of another dataset, and isn't changed. Unset when it revises none.
  optional string revises_id = 3;

  // Whether its values are for whole properties or land alone.
  ModelingRunValueKind value_kind = 4;

  // The property run that goes with a land run. Unset for a property run, and
  // for a land run without one.
  optional string property_run_id = 5;

  // How a land run valued the land. Unset for a property run.
  optional ModelingLandMethod land_method = 6;

  // More about the land method, in the tool's words. Always set for
  // `ALLOCATION` and `OTHER`. civil-os doesn't check it.
  optional string land_method_description = 7;

  // The calendar date the values are for. It's always a full date, with no time
  // zone.
  google.type.Date valuation_date = 8;

  // The version of its files and columns, `<major>.<minor>`, such as `1.0`.
  // See the public API README.
  string format_version = 9;

  // The tool that made it.
  ModelingTool tool = 10;

  // Notes from whoever made it. Unset when there are none.
  optional string notes = 11;

  // Its model groups, in the manifest's order.
  repeated ModelingRunModelGroup model_groups = 12;

  // Its files, in the order of `ModelingRunFileName`.
  repeated ModelingRunFile files = 13;

  // When it was recorded.
  google.protobuf.Timestamp create_time = 14;
}

// What a run's values are for.
enum ModelingRunValueKind {
  MODELING_RUN_VALUE_KIND_UNSPECIFIED = 0;
  // Land and buildings together.
  MODELING_RUN_VALUE_KIND_PROPERTY = 1;
  // The land as if vacant, whether or not it has buildings.
  MODELING_RUN_VALUE_KIND_LAND = 2;
}

// How a land run valued the land, as the tool reports it.
enum ModelingLandMethod {
  MODELING_LAND_METHOD_UNSPECIFIED = 0;
  // A model of vacant sales.
  MODELING_LAND_METHOD_VACANT_SALES = 1;
  // A property model, with the buildings set to zero.
  MODELING_LAND_METHOD_BUILDINGS_ZEROED = 2;
  // A model of what's left of prices after subtracting the buildings' value.
  MODELING_LAND_METHOD_RESIDUAL = 3;
  // A share of what's typical in each area, spread by land size.
  MODELING_LAND_METHOD_ALLOCATION = 4;
  // Anything else. `land_method_description` says what.
  MODELING_LAND_METHOD_OTHER = 5;
}

message ModelingTool {
  // Such as `Model Runner`.
  string name = 1;

  // The tool's own version, in its own format.
  string version = 2;
}

// Parcels valued by the same models.
message ModelingRunModelGroup {
  // The group's UUID.
  string id = 1;

  // The group's ID in the run's files: `id` in the manifest, and `model_group`
  // in the rest. It has no meaning outside the run.
  string key = 2;

  // Its name, for people.
  string name = 3;

  // The models behind its final values, as the tool names them.
  repeated string models = 4;

  // How the models were combined. Unset with one model.
  optional ModelingEnsemble ensemble = 5;

  // More about the ensemble, in the tool's words. Always set for `OTHER`.
  // civil-os doesn't check it.
  optional string ensemble_description = 6;

  // How many parcels it values.
  int64 parcel_count = 7;

  // How many of those values are below zero.
  int64 negative_value_count = 8;

  // How many sales its models used.
  int64 sale_count = 9;

  // The largest gap between a parcel's value and what its contributions add up
  // to, as a share of the value: 0.03 is 3%. Unset when the run has no
  // `CONTRIBUTIONS_PARCELS` file.
  optional double parcel_largest_gap_ratio = 10;

  // How many parcels have a gap ratio above 0.05. Unset when the run has no
  // `CONTRIBUTIONS_PARCELS` file.
  optional int64 parcel_rows_off_count = 11;

  // The same as `parcel_largest_gap_ratio`, for sales. Unset when the run has
  // no `CONTRIBUTIONS_SALES` file.
  optional double sale_largest_gap_ratio = 12;

  // The same as `parcel_rows_off_count`, for sales. Unset when the run has no
  // `CONTRIBUTIONS_SALES` file.
  optional int64 sale_rows_off_count = 13;
}

// How a group's models were combined, as the tool reports it.
enum ModelingEnsemble {
  MODELING_ENSEMBLE_UNSPECIFIED = 0;
  // The middle model's value, for each row.
  MODELING_ENSEMBLE_MEDIAN = 1;
  // An average of the models' values, weighted or not.
  MODELING_ENSEMBLE_MEAN = 2;
  // One model for each row, chosen by location.
  MODELING_ENSEMBLE_LOCAL = 3;
  // One that can't be written as weights that add up to 1, such as most
  // stacking. `ensemble_description` says how it works.
  MODELING_ENSEMBLE_OTHER = 4;
}

message ModelingRunFile {
  ModelingRunFileName name = 1;

  // How many rows it has. Unset for the manifest and settings.
  optional int64 row_count = 2;

  int64 size_bytes = 3;

  civil.public.storage.v1.Checksum checksum = 4;
}

// One value per file of every format version so far. The value's name is
// `MODELING_RUN_FILE_NAME_` and the file's name in upper case, without its
// extension.
enum ModelingRunFileName {
  MODELING_RUN_FILE_NAME_UNSPECIFIED = 0;
  MODELING_RUN_FILE_NAME_MANIFEST = 1;
  MODELING_RUN_FILE_NAME_SETTINGS = 2;
  MODELING_RUN_FILE_NAME_PREDICTIONS = 3;
  MODELING_RUN_FILE_NAME_SALES = 4;
  MODELING_RUN_FILE_NAME_CONTRIBUTIONS_PARCELS = 5;
  MODELING_RUN_FILE_NAME_CONTRIBUTIONS_SALES = 6;
  MODELING_RUN_FILE_NAME_PARCEL_FEATURES = 7;
  MODELING_RUN_FILE_NAME_SALE_FEATURES = 8;
  MODELING_RUN_FILE_NAME_PARCEL_MODEL_WEIGHTS = 9;
  MODELING_RUN_FILE_NAME_SALE_MODEL_WEIGHTS = 10;
  MODELING_RUN_FILE_NAME_ALLOCATIONS = 11;
}

message GetModelingRunRequest {
  // The run's UUID.
  string id = 1 [(buf.validate.field).string.uuid = true];
}

message GetModelingRunResponse {
  ModelingRun run = 1;
}

message ListModelingRunsRequest {
  // Only runs made from this dataset.
  optional string dataset_id = 1 [(buf.validate.field).string.uuid = true];

  // Only runs whose values are of this kind.
  optional ModelingRunValueKind value_kind = 2 [(buf.validate.field).enum = {
    defined_only: true
    not_in: [0]
  }];

  // The page size, 1 to 100. Defaults to 25.
  optional int32 first = 3 [(buf.validate.field).int32 = {
    gte: 1
    lte: 100
  }];

  // Return the runs after this cursor, from a previous page of the same
  // request.
  optional string after = 4 [(buf.validate.field).string = {
    min_len: 1
    max_len: 512
  }];
}

message ListModelingRunsResponse {
  // The page's runs, newest first. Fewer than `first` only on the last page.
  repeated ModelingRun runs = 1;
  civil.public.pagination.v1.PageInfo page_info = 2;
}

message GetModelingRunDownloadUrlsRequest {
  // The run's UUID.
  string id = 1 [(buf.validate.field).string.uuid = true];

  // The files to download, each at most once. Empty means every file.
  repeated ModelingRunFileName names = 2 [(buf.validate.field).repeated = {
    unique: true
    items: {
      enum: {
        defined_only: true
        not_in: [0]
      }
    }
  }];
}

message GetModelingRunDownloadUrlsResponse {
  // One per file asked for, in the order asked, or in the order of
  // `ModelingRunFileName` for every file.
  repeated ModelingRunDownload downloads = 1;
}

message ModelingRunDownload {
  ModelingRunFileName name = 1;

  // Where to download it. A browser saves it as `<name>.parquet`, or
  // `<name>.json` for the manifest and settings.
  civil.public.storage.v1.DownloadTarget target = 2;
}
```

- **Everything about a run comes from its manifest**, so the request and the
  files can't disagree.
- **`variables` aren't in `ModelingRun`.** There can be hundreds, and a list of
  runs doesn't need them. They're in the manifest.
- **Filters** by person wait for the users work.

**`valuation_date` is a `google.type.Date`**, from `google/type/date.proto`, and a
`date` in the database. A timestamp would show as the day before to someone
further west. A valuation's `valuation_date` and a dataset's `legal_as_of` are
timestamps, so matching a run's date to one needs the jurisdiction's time zone.
civil-os doesn't compare them. Rolls are matched to runs by dataset.

| Public | Mesh service | Served by |
|---|---|---|
| `CreateModelingRunUploadUrls`, `CreateModelingRun` | `ModelingRunsJobService` | job-runner |
| The other three | `ModelingRunsReadService` | database-reader |

`CreateModelingRunUploadUrls` is the first RPC on a `JobService` that doesn't
start or cancel a job. The mesh naming rule goes by which service answers, so
the name still fits, and `CLAUDE.md` needs no change.

Without job-runner, runs can be read but not uploaded (`UNAVAILABLE`).

## Deploying

- **Settings, both required:**
  `CIVIL_OS_JOB_RUNNER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL` and
  `CIVIL_OS_READER_REAL_PROPERTY_ASSESSMENT_MODELING_RUNS_BUCKET_URL`. Neither service
  starts without its own, so deployments must set them before upgrading.
- **Bucket permissions:**

  | Service | Permissions | On |
  |---|---|---|
  | job-runner | get, put, delete | `pending/real_property_assessment/modeling-runs/*` |
  | job-runner | get, put | `real_property_assessment/modeling-runs/*` |
  | job-runner | get (new: it only writes these today) | `real_property_assessment/datasets/*` |
  | database-reader | get | `real_property_assessment/modeling-runs/*` |

- **Database grants:** job-runner gets `SELECT` and `INSERT` on the three tables,
  `UPDATE` on `modeling_run_files`, and `USAGE` on their sequences.
  database-reader gets `SELECT` on the three tables.
- **The owner's AWS check, part 2.** This is the first feature with client
  uploads, so part 2 of the object storage spec's
  [manual check](../archive/object-storage/spec.md) must pass in one environment
  before any other gets the release.
- **Network.** The tool must reach the bucket's address itself. Model Runner's
  server uploads, not the browser, so it doesn't rely on the bucket's CORS rules.

## Model Runner

Its publish button gets a spec in its own repo. The run files it stores today
are close, but it needs to:

- keep only the final model's contributions, and drop the columns this format
  leaves out;
- write the values its models saw for the variables it works out, which it
  doesn't store today;
- write the `variables` list, saying which are unchanged dataset fields;
- write each ensemble row's model weights, worked out from the models' values the
  way openavmkit does, which doesn't save them;
- add each sale's held-out value, which it calculates but doesn't store;
- rename `price_time_adjusted` and `market_value`, and add `is_vacant`;
- move its settings and sale decisions to `settings.json`;
- leave out its log, which isn't part of the format.

It values whole properties only, so it uploads property runs. Land runs need a
land model there first, which is that repo's work.

Runs finished before that change don't have the feature values, so they need to
be run again to be published.

## Testing

**Unit:** each rule in [The files](#the-files) has a file that breaks it and the
problem reported. Also: several problems in one report, the 100-problem limit,
and the adding-up limits just inside and just outside, including one and two rows
off in a group of fewer than 100.

**Integration** (PostGIS and SeaweedFS), on a synthetic dataset made by the
exporter:

- a full run, and one with only the required files, are recorded with the right
  counts;
- an `other` ensemble is refused without an `ensemble_description`, and accepted
  with one and no weights files;
- a mean with unequal weights is accepted;
- a land run is recorded with the property run it names, and refused if that's a
  land run or of another dataset or valuation date, if it has no `land_method`,
  or if its ratio study has a sale that isn't vacant;
- a run is refused if its `valuation_date` isn't a real date, such as
  `2026-02-30`;
- a run is refused if the run it revises doesn't exist or has another
  `value_kind`, and accepted if that run is of another dataset;
- an `other` or `allocation` land method is refused without a description,
  `vacant_sales` with a sale that isn't vacant, and `residual` or `allocation` if
  such a sale has no `adjusted_price`;
- an `allocation` run with one share for every area and no sales is accepted, and
  one is refused if `predictions` and `allocations` don't have the same areas;
- a median's or mean's weights are refused if a parcel or sale is missing, or its
  weights don't add up to 1;
- a parcel retired before the legal date is refused in `predictions`, but a sale
  of it is accepted;
- a parcel voided after the dataset was made doesn't stop a run;
- an upload whose bytes don't match its SHA-256 is refused;
- an attempt stopped after copying, or after recording, leads to one run;
- two registrations of the same uploads at once make one run;
- runs are listed by dataset, by value kind, and by both;
- a failed check leaves no run, and the uploads can't be downloaded;
- the memory test above, run locally.

**End to end**, through the gateway: make a dataset, upload a run, list it,
download every file and compare checksums.

**Grids:** a Python check builds one grid from a run's files and its dataset's,
with a pinned opengrids. It runs with the integration tests, on a generated
county, since the synthetic fixtures have only seven sales.

## Acceptance criteria

1. A tool other than civil-os's own code can upload a valid run using only the
   public API and its README.
2. Every rule in this spec is enforced, and a file with several problems gets
   them all in one report.
3. From a run's ID alone, a client can download its files and its dataset, and
   build a grid with opengrids.
4. No file repeats a value from another file, apart from IDs and the run-made
   variables described above.
5. A real Model Runner run, on synthetic data, is accepted. This is checked with
   a hand-written conversion before Model Runner's own work starts, so the
   format can still change cheaply. A land run written by hand from the same
   data is accepted too, and opengrids builds a land grid from it.
6. The README documents the format, with a small sample run.
7. Part 2 of the AWS check passes in the first environment.

## Where this departs from the intent

- **No "grid-ready" file** (item 5), no openavmkit version column, and legal
  neighborhoods aren't packaged (item 9), as the workflow intent decided.
- **Keys are checked against the dataset** (item 3), not the live tables.
- **Who ran it** (item 1) and filtering by person (item 4) wait for the users
  work. Filtering by valuation date and model waits until there are enough runs
  to need it.
- **Input sets** (items 6 to 8, and 10) have their own spec.
- **Land values are runs of their own.** The workflow intent had a run's
  predictions hold a land value beside the market value.

## Out of scope

- Deleting runs, and retention.
- Private runs.
- Citing a run from a certified roll, and stopping a cited run's deletion
  ([`../valuation-certification/intent.md`](../valuation-certification/intent.md)).
- The cleanup job for unused copies.
- Building grids, or running models, in civil-os.

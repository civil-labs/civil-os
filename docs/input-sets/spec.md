# Spec: input sets, a shared format for neighborhoods and land tables

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-31 |
| **Status** | **Draft 0.1, for review by the authors of tools that make these sets**, [Land Painter](https://github.com/JohnKossa/land_painter) first. Merging it records the draft and doesn't accept it. Nothing here is built, and no plan is written, until version 1.0 is agreed. |
| **Intent** | [`../archive/modeling-runs/intent.md`](../archive/modeling-runs/intent.md), items 6 to 10, part of [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md) (built, in civil-os v0.11.0) |
| **Used by** | [`../archive/modeling-runs/spec.md`](../archive/modeling-runs/spec.md) (built), which relies only on [what's listed below](#what-runs-may-rely-on-now) |

## For reviewers

civil-os stores a jurisdiction's parcel data. Modeling tools start from a
**dataset**, a frozen copy of that data
([how datasets work](../../api/proto/public/README.md#modeling-datasets)).
This draft is a format for two things tools make from one:

- a **neighborhood set**: which neighborhood each parcel is in;
- a **land table set**: how land is valued in each neighborhood, and the
  land value that gives each parcel.

Any tool can write them, and any tool can read them without knowing which
one wrote them. An office can then show, years later, how a land value was
reached.

Most useful to us: the [questions for tool authors](#questions-for-tool-authors),
and anything your tool can express that this can't. Land Painter's authors
may want to start with [the mapping](#mapping-from-land-painter), which is our
reading of its code at commit `0d76763` and may be wrong.

## Problem

- **Neighborhoods and land tables stay on one person's disk**, in one tool's
  export format, though they're evidence for the values on a roll.
- **An export can be read by a person but not always recalculated.** It may
  name a column without saying which data it came from, or describe a filter
  in words.
- **Supporting tools one by one ties everyone to them.** A modeling tool that
  wants neighborhoods shouldn't need to know who drew them.

## Decisions

| Question | Decision |
|---|---|
| How many formats | **Two kinds of set.** A land table set names the neighborhood set it applies to. Several land table sets can share one neighborhood set, and a run that only needs neighborhoods doesn't load land tables. |
| File types | **JSON for land tables, Parquet for anything with a row per parcel or sale.** Tables are small and nested (rates, breakpoints, filters). This departs from the intent, which says Parquet for everything. |
| Neighborhood identity | **A key, not a name.** Two neighborhoods may have the same name. |
| Nesting | **A parent key, to any depth.** A parcel is in exactly one neighborhood, at any level, not only the lowest. |
| Inherited tables | **Stated, not implied.** Each neighborhood names its table, and several can name the same one. A neighborhood that names none has no land values, whatever its parent has. |
| Fields | **Named, not copied.** A table says `parcels.land_area_sq_m`, and the reader looks it up in the dataset. |
| Fields a dataset lacks | **Carried in the set**, with a description of each: columns from the office's own files, and values the tool cleaned or filled in. They belong to that set only, as a run's own variables belong to the run (owner, 2027-01-01). |
| Data from outside sources | **Named, not carried**, where civil-os supports the source. It will download sources such as OpenStreetMap itself ([Enrichment](#enrichment)). |
| Units | **Stated wherever a number has one.** Datasets are in metres. Rates are usually per acre or per foot. |
| Land values | **Stored, and must be reproducible.** civil-os recalculates each one from the tables and refuses a set that doesn't agree. |
| Geometry | **None.** Parcel shapes are in the dataset. A neighborhood's outline is its parcels'. |
| Changes | **Never.** A new version is a new set that names the old one. |

## Common rules

A set is a folder of files with fixed names:

| File | Neighborhood set | Land table set |
|---|---|---|
| `manifest.json` | Required | Required |
| `neighborhoods.parquet` | Required | |
| `parcel_neighborhoods.parquet` | Required | |
| `land_tables.json` | | Required |
| `land_values.parquet` | | Required |
| `parcel_fields.parquet` | | Only if the tables use fields of the set's own |
| `sales.parquet` | Optional | Optional |

- **IDs** are civil-os public IDs: lower-case UUIDs with hyphens, as strings,
  as in datasets.
- **Parcels** must be in the dataset and in effect on its legal date
  (`legal_as_of`). A dataset also holds some parcels that were retired
  earlier, because they were sold. Those can't be used.
- **Names are exact.** A missing required file or column, or one this spec
  doesn't list, is an error, so a misspelt optional column isn't ignored.
- **Missing values** are null. `NaN` and infinity are errors everywhere.
- **Parquet encodings** may be any except `DELTA_BYTE_ARRAY`, which can unpack a
  few kilobytes into gigabytes. Common tools don't use it by default.
- **Row order** never matters.
- **Text** is UTF-8. No file holds names of owners, buyers or sellers.

### The manifest

```json
{
  "format": "civil-os.land-table-set",
  "format_version": "0.1",
  "dataset_id": "3f0c…",
  "neighborhood_set_id": "a71e…",
  "revises_id": null,
  "tool": {"name": "Land Painter", "version": "1.4.0"},
  "notes": "Lakefront rates revised after the second review.",
  "fields": []
}
```

| Key | Meaning |
|---|---|
| `format` | `civil-os.neighborhood-set` or `civil-os.land-table-set` |
| `format_version` | `major.minor`. A reader refuses a major version it doesn't know. While the major version is 0, any change may break. |
| `dataset_id` | The dataset the set was made from |
| `neighborhood_set_id` | Land table sets only: the neighborhood set it applies to, made from the same dataset |
| `revises_id` | The set of the same kind that this one revises, or null |
| `tool` | What made it. Both parts are required. |
| `notes` | Free text, or null |
| `fields` | Land table sets only: the set's [own fields](#the-sets-own-fields) |

There's no valuation date, since the dataset has it, and no author, since
civil-os will record who registers a set.

## Neighborhood sets

### `neighborhoods.parquet`

One row per neighborhood.

| Column | Type | |
|---|---|---|
| `neighborhood_key` | string | Unique in the set, 1 to 200 characters. It has no meaning outside the set. |
| `parent_key` | string, or null | The neighborhood this one is part of. Null at the top. |
| `name` | string, or null | For people. Needn't be unique. |

There may be several top-level neighborhoods. Parents can't form a loop. A
neighborhood may have no parcels of its own, for example when all of them are
in its children.

### `parcel_neighborhoods.parquet`

| Column | Type | |
|---|---|---|
| `parcel_id` | string | Unique: a parcel is listed once. |
| `neighborhood_key` | string | The most specific neighborhood it's in |

A parcel may be left out. It then has no neighborhood in this set, and
civil-os reports how many there are.

### Reading nested neighborhoods as columns

Many tools want one column per level. So that they all get the same columns
from the same set:

- level 0 is the parcel's top-level neighborhood, level 1 the next one down,
  and so on to the deepest level in the set;
- a parcel whose own neighborhood is higher up repeats it for the levels
  below.

With `Everything / North / Lake`, a parcel directly in `North` reads as
`Everything`, `North`, `North`.

## Land table sets

### How a land value is calculated

```
base_value = rate(quantity)
land_value = base_value × (every multiplier that applies) + (every addition that applies)
```

- Additions are never multiplied. The order of adjustments doesn't change the
  result.
- **A parcel gets no land value** if it's in no neighborhood, its
  neighborhood names no table, or its quantity is missing. A missing quantity
  isn't zero.
- Calculations use 64-bit floating point.

### `land_tables.json`

```json
{
  "tables": [
    {
      "table_key": "lakefront",
      "quantity": {
        "field": {"source": "dataset", "name": "parcels.land_area_sq_m", "unit": "acre"}
      },
      "rate": {
        "type": "marginal",
        "intercept": 5000,
        "breakpoints": [1],
        "rates": [100000, 20000]
      },
      "allocation": {
        "land_share": 0.25,
        "typical_value": 460000,
        "typical_quantity": 1.5,
        "description": "Median value and size of the improved lots. The share is from six vacant sales."
      },
      "adjustments": [
        {
          "name": "View",
          "where": [
            {"field": {"source": "dataset", "name": "parcels.properties.view"},
             "op": "in", "values": ["golf", "water"]}
          ],
          "effect": "multiply",
          "factor": 1.2
        },
        {
          "name": "Long lake frontage",
          "where": [],
          "effect": "add",
          "amount": 50,
          "per": {"source": "set", "name": "lake_frontage", "unit": "ft"},
          "above": 100
        }
      ]
    }
  ],
  "neighborhoods": [
    {"neighborhood_key": "12", "table_key": "lakefront"},
    {"neighborhood_key": "15", "table_key": "lakefront"}
  ]
}
```

**`neighborhoods`** says which table each neighborhood uses. A neighborhood is
listed at most once. Every table is used by at least one.

**`quantity`** is what the rate is per: `{"field": …}`, or `{"lot": true}`,
which is 1 for every parcel. A quantity can't be negative.

**`rate`** is one of:

| Type | Value of a parcel with quantity *q* |
|---|---|
| `flat` | *q* × `rate` |
| `marginal` | `intercept`, plus each part of *q* times the rate for that part. `breakpoints` are above 0 and increasing, and there's one more rate than breakpoints. |

In the example, the first acre is worth 100,000 and each further acre 20,000,
on top of 5,000 for any parcel. Rates and amounts are in the jurisdiction's
currency. Other types, such as a logarithmic curve, can be added in a later
minor version, and a reader refuses a type it doesn't know.

**`allocation`** is optional. It records how the rate was set, if that was by
taking a share of what a typical property is worth, as in
[Valuing Land: The Simplest Viable Method](https://blog.landeconomics.org/p/valuing-land-the-simplest-viable):

| Key | |
|---|---|
| `land_share` | The share of the typical property's value that's land. More than 0, and at most 1. |
| `typical_value` | What a typical property with this table is worth, land and buildings together. More than 0. |
| `typical_quantity` | How much of the table's `quantity` a typical property has, in the same unit. More than 0. |
| `description` | Where these came from, including whether the share was assumed. Required. |

A typical property's `base_value` should then be about `land_share` ×
`typical_value`. In the example, 1.5 acres comes to 115,000, which is 25% of
460,000. civil-os doesn't refuse a table that differs, because people round
rates, but a reader can compare the two. Land values are calculated from `rate`
alone. Tables can all have the same share, or each have their own. The modeling
runs spec records the same figures for runs that value land this way.

**`adjustments`** each have:

- `name`, or null, for people;
- `where`: conditions that must **all** be true. An empty list applies to
  every parcel with the table;
- `effect`:
  - `multiply`, with a `factor` of 0 or more;
  - `add`, with an `amount`, which can be negative. With `per`, the amount is
    for each unit of that field beyond `above` (0 if left out). A missing
    `per` value counts as 0.

**Conditions** compare one field:

| `op` | With | Works on |
|---|---|---|
| `>` `>=` `<` `<=` `=` `!=` | `value`, a number | Numbers |
| `in` | `values`, a list of at least one | Text, true/false and numbers. Values have the field's type, and text must match exactly. |

A missing value never matches, not even `!=`. For "either of these", use `in`
or two adjustments. For a range, use two conditions.

### Naming a field

```json
{"source": "dataset", "name": "parcels.frontage_m", "unit": "ft"}
```

| `source` | `name` |
|---|---|
| `dataset` | `<file>.<column>` in the dataset. Only columns with one value per parcel on the legal date: those of `parcels`, `properties.*` included, and the numeric ones of `parcel_geometry`. |
| `set` | One of the set's own fields |

A third source, for [enrichment](#enrichment), comes later.

**`unit`** is the unit the table works in. The reader divides the stored value
by the factor below. Without a `unit`, the stored value is used as it is.

| Measures | Units | One of them is |
|---|---|---|
| Length | `m`, `ft` | 1 m, 0.3048 m |
| Area | `sq_m`, `sq_ft`, `acre`, `hectare` | 1 m², 0.09290304 m², 4046.8564224 m², 10,000 m² |

A `unit` is only allowed on a field that has one: dataset columns ending in
`_m` or `_sq_m`, and the set's own fields that state theirs. The conversion is
then from the stored unit to the one asked for, and both must be lengths or
both areas.

Fields that are IDs, such as `parcels.land_use_id`, are compared with IDs, not
codes. A tool that shows its user "R1" writes the ID of that land use.

### The set's own fields

For what the dataset doesn't have: a column from the office's own files, or a
column whose values the tool changed, for example by filling in blanks.

`parcel_fields.parquet` has `parcel_id`, unique, and one column per field. The
manifest describes each:

```json
"fields": [
  {
    "name": "lake_frontage",
    "type": "number",
    "unit": "ft",
    "description": "Feet of shoreline. Blank where the parcel isn't on a lake.",
    "source": "Office waterfront survey, 2026-03"
  }
]
```

- `type` is `number` (a double), `boolean` or `string`. `unit` is one from the
  table above, or null.
- `description` and `source` are required. For a changed column, they say what
  it was and what was done, such as "`parcels.frontage_m`, with blanks set to
  the median".
- Only fields the tables use are included. A dataset column that hasn't been
  changed isn't: name it instead.
- **They stay in the set.** Another set that needs the same field carries its
  own copy, and a set's fields never become an enrichment set.
- civil-os can check that the land values follow from these fields, but not
  that the fields are right. An office's lasting facts about a parcel are
  better kept in civil-os, as the parcel's `properties`. Datasets include
  those, so every tool can name them.

### Enrichment

civil-os will download data from outside sources itself, starting with
OpenStreetMap, and calculate values for each parcel, such as the distance to
water ([intent](../enrichment-sets/intent.md)). The result is a **parcel
enrichment set**, with its own ID. Once those exist, a minor version of this
format adds a field source for them, which names the set and the field. The
set must be for the same dataset.

From then on, a tool should name that field rather than carry its own version
of it. civil-os can't fully enforce this, so it's a rule for tool authors.
Until then, such values are the set's own fields.

### `land_values.parquet`

| Column | Type | |
|---|---|---|
| `parcel_id` | string | Unique |
| `base_value` | double | |
| `multiplier` | double | All that apply, multiplied together. 1 if none do. |
| `addition` | double | All that apply, added up. 0 if none do. |
| `land_value` | decimal(19,4) | `base_value × multiplier + addition` |

It has one row for each parcel that gets a land value, and no others. The
neighborhood, rate and quantity aren't repeated, since the other files have
them.

**The check.** civil-os recalculates every parcel. The set is refused if a
parcel is missing or extra, or any of the four numbers is off by more than
0.01 or a millionth of its size, whichever is larger. Without this, a set
could claim values its tables don't give, and nobody would know until an
appeal.

### A worked example

With the `lakefront` table above, and a second table worth a flat 9,000 per
lot:

| Parcel | Table | Data | Base | × | + | Land value |
|---|---|---|---|---|---|---|
| A | `lakefront` | 8,093.7128448 m² (2 acres), water view, 180 ft of lake frontage | 125,000 | 1.2 | 4,000 | **154,000** |
| B | `lakefront` | 2,023.4282112 m² (½ acre), view and frontage missing | 55,000 | 1 | 0 | **55,000** |
| C | lot | | 9,000 | 1 | 0 | **9,000** |
| D | `lakefront` | Area missing, water view | | | | No row |

## `sales.parquet`, in either kind

Which sales the person looked at, and what they decided. This matters most for
a model tested later on the same sales: neighborhoods drawn around them make
its results look better than they are.

| Column | Type | |
|---|---|---|
| `sale_id` | string | Unique, and in the dataset |
| `status` | string | `unflagged`, `known_good` or `disqualified`. The first two were used. |
| `is_vacant` | boolean, or null | Whether the tool treated it as a sale of vacant land. Datasets don't say. |
| `adjusted_price` | decimal(19,4), or null | The price used, if it isn't the dataset's, such as one adjusted for time |

A sale that isn't listed wasn't looked at. A land table set leaves the file
out if its sales are the same as its neighborhood set's.

## Mapping from Land Painter

| Land Painter | Here | Notes |
|---|---|---|
| Neighborhood tree, with "Everything" at the root | `neighborhoods.parquet` | Its internal index can be the key. Deleted neighborhoods are left out. |
| Each parcel's neighborhood | `parcel_neighborhoods.parquet` | |
| Land table | One of `tables` | Children start with their parent's table, so tables that are still the same are written once. |
| Unit of measure, `Lot` | `quantity` | |
| Flat and marginal rates | `flat`, `marginal` | The same calculation |
| Multiply and add adjustments, "per unit of … above …" | `adjustments` | The same calculation |
| Filters, all terms true | `where` | `≠` is `!=`. Value lists are compared as text in Land Painter, and by type here. |
| Columns from any file, with cleaning rules | A dataset field if unchanged, otherwise the set's own | |
| Sale flags, vacant or improved, adjusted price | `sales.parquet` | |
| Colors, undo history, session settings | Nothing | They stay in the session file. |

**What today's export would need.** It has no neighborhood key, and names can
repeat. A filter with several terms is only written as a sentence. Sale flags
aren't exported. Nothing says which dataset the data came from.

## Questions for tool authors

1. **Keys.** Can your tool keep `parcel_id`, `sale_id` and the dataset's ID
   from import to export? Everything else depends on this.
2. **Reading a dataset.** Would you read the files directly, or want a
   converter that gives one row per parcel in the units you use?
3. **What can't you express?** Rates by two units at once, limits on a value,
   a value typed in for one parcel, "or" between conditions?
4. **Is the check workable?** Can you reproduce your own values within those
   tolerances from what's in the set?
5. **Fields of the set's own.** Is a description and source for each one
   reasonable to ask of the person using the tool? Which outside data do your
   users bring today, and which sources should civil-os support first after
   OpenStreetMap?
6. **Filters on dates.** Does anyone adjust land on a date? They aren't
   supported here.
7. **Why a sale was disqualified.** Should `sales.parquet` have a reason, and
   from a fixed list or free text?
8. **Evidence for a rate.** A table can record the
   [land share](#land_tablesjson) behind its rate. Do your users set rates that
   way? Is it worth recording other reasons, such as the sales behind a rate or
   a proposed level, or are notes enough?
9. **Opening a set.** Would you want to load one made by another tool and
   carry on from it? Does anything here prevent that?
10. **Sales.** A set describes parcels on the dataset's legal date, but a model
    learns from properties as they were sold. Does your tool work out a
    neighborhood or land value for a sale as it was then, including sales of
    parcels that have since been retired? If so, should a set carry them
    ([more](#open-how-a-run-names-a-sets-values))?

## What runs may rely on now

The modeling runs work starts from this draft, before 1.0. It may rely on:

- **the two kinds**, and that a run names each set it used by ID and copies
  nothing from it;
- **a set and the run that uses it name the same dataset;**
- **the common rules:** a folder of named files, a manifest with `format`,
  `format_version`, `dataset_id`, `revises_id`, `tool` and `notes`, and
  the rules on IDs, nulls and unknown columns;
- **how a field is named:** `source`, `name` and `unit`.

It must not rely on the contents of `land_tables.json`, or on any other file's
columns. Until civil-os can register input sets, a run can't name one: a run
that uses the dataset's own legal neighborhoods names that field instead.

### Open: how a run names a set's values

Once sets can be registered, a run lists the ones it used, and its variables can
name values in them, with the field source `set`. A reader can then go from a
parcel's value to the neighborhood or land table behind it. Three things need
settling before 1.0:

1. **Which set a field means.** In a land table set, `set` means that set's own
   fields. A run can use several sets, so there the field also needs the set's
   ID. *Proposed:* an `input_set_id` key beside `source` and `name`, in runs
   only.
2. **What a set's values are called.** [Nested neighborhoods](#reading-nested-neighborhoods-as-columns)
   have numbered levels but no field names, and nothing says how to name a land
   value from outside its set. *Proposed:* `neighborhood.level_0`,
   `neighborhood.level_1` and so on, which give neighborhood keys, and
   `land_values.<column>`.
3. **Values for sales.** A set has none. A parcel retired before the legal date
   isn't in it, and a parcel that has changed since its sale may have had another
   land value then. Using the legal date's value for the sale could misstate
   what the model saw. *Proposed:* the run stores the values its models saw for
   sales, and names the set's for parcels. Question 10 asks whether sets should
   carry them instead.

## In civil-os, later

Not designed here. Once 1.0 is agreed, a second part of this spec covers it,
following whatever the runs spec settles for uploading files, checking them in
a job, and recording them. It will need:

- a catalog of sets in the `real_property_assessment` schema, and RPCs to
  register, list and download them;
- every rule above checked at registration, with all the problems found
  reported together, not only the first;
- counts of what's allowed but worth knowing: parcels with no neighborhood,
  parcels with no land value, and negative land values.

## Where this departs from the intent

- **Legal neighborhoods aren't packaged as sets** (item 9). The dataset has
  them already, as the workflow intent decided.
- **Land tables are JSON** (item 8).
- **No valuation date on a set** (item 6). It's the dataset's legal date.

It answers these questions from the intent: a land table set holds both the
rules and the results, it always names a neighborhood set, a set may cover
part of the jurisdiction, and nested levels become columns in one fixed way.

## Before 1.0

1. The questions above have answers from Land Painter's authors.
2. A real Land Painter session, on synthetic data, is written in this format
   and passes the check.
3. openavmkit reads the same neighborhood set as location columns.
4. A second source, such as a script that groups parcels by a column, makes a
   valid neighborhood set.
5. The JSON files have published JSON Schemas, and the worked example is a
   complete sample set in this repo.
6. The [open points on naming a set's values](#open-how-a-run-names-a-sets-values)
   are settled, and the runs spec agrees with them.

## Out of scope

- Drawing neighborhoods or setting rates in civil-os.
- Converters for a particular tool's export.
- Values for buildings, which cost estimate sets and runs cover.
- Choosing which land values go on a roll.

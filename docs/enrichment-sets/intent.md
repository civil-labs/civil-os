# Intent: enrichment sets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-17 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/modeling-datasets/intent.md`](../archive/modeling-datasets/intent.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Used by** | [`../modeling-runs/intent.md`](../modeling-runs/intent.md), [`../valuation-provenance/intent.md`](../valuation-provenance/intent.md) (a roll's evidence) |

## Problem

Much of what moves a parcel's value isn't in civil-os. In a coastal town,
waterfront access may matter more than anything civil-os records about the
parcel. [openavmkit](https://github.com/larsiusprime/openavmkit) adds such
data before it models, as **enrichment**:

- Census block group data;
- distances to features from OpenStreetMap and Overture, such as water,
  parks, schools and golf courses;
- street network measures;
- distances to reference shapes the modeler supplies, such as a downtown or
  school districts;
- land area computed from geometry;
- and any column the modeler joins from their own sources.

When a run's models use these values, its SHAP contributions explain part of
each prediction with them. [opengrids](https://github.com/JohnKossa/opengrids_engine)
then needs them too: a grid shows each comparable's waterfront access beside
the dollar adjustment for it. And an office defending a value in an appeal
must be able to say where a value like "distance to water: 120 m" came from.

civil-os can't hold them today:

- **They aren't civil-os fields.** Each office enriches with different
  sources and columns, and their meaning is the modeler's. civil-os can't
  define a column for every one, and a dataset's field names
  ([`../archive/modeling-datasets/intent.md`](../archive/modeling-datasets/intent.md),
  item 4) cover only what civil-os holds.
- **Their sources drift.** OpenStreetMap changes daily, and openavmkit
  caches what it pulls so a rerun sees the same data. Rerun later without
  that cache, the same settings give different values, so the values used
  must be stored, not just how they were made.
- **They're used by more than one run, and more than one tool.** One
  enrichment feeds several trial runs, and Land Painter may adjust land
  values on the same waterfront flag. Stored inside each run, it would be
  copied each time, with nothing to say it is the same data or where it
  came from.

## Proposed outcome

All in the real property assessment module, built in `core` first for a
demo and moved into the module later
([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
outcome 1).

1. **An enrichment set** is registered like an input set
   ([`../modeling-runs/intent.md`](../modeling-runs/intent.md), items 6 and
   7): signed uploads, then a batch job that checks the files and records
   the catalog. A registered set never changes. A change is a new set that
   names the old one as its source.
2. **A catalog row per set**, with:
   - a public_id;
   - who made it, and when;
   - the tool and version that produced it;
   - the dataset its parcels come from
     ([`../archive/modeling-datasets/intent.md`](../archive/modeling-datasets/intent.md));
   - free-text notes;
   - each file's checksum and row count.
3. **Values in a values file:** one row per parcel, keyed by its public_id,
   with one column per enrichment field. Keys are checked against the
   set's dataset at registration, and stored without foreign keys.
   A field the set's dataset already holds, such as a centroid's
   coordinates or its computed acreage, isn't enrichment: runs name the
   dataset's field, and registration rejects a copy.
4. **The set defines its own fields.** A field dictionary, part of the
   set, describes each column:
   - its name, unique within the set;
   - its type, and its unit when it has one;
   - a description;
   - its source (OpenStreetMap, the Census, a file the office supplied),
     the date that source was read, and its license;
   - how it was computed, such as "distance from the parcel's centroid to
     the nearest water polygon".
   civil-os checks that the dictionary and the values file agree. It
   doesn't decide what a field means.
5. **Fields are named by set and name.** A run, a land table set or a grid
   that uses an enrichment field names the set and the field. Two sets may
   then use the same column name for different things.
6. **Runs name enrichment fields, never copy them.** Each of a run's
   features is a dataset field, an enrichment field (set and name), or a
   feature the run made itself, such as a spatial lag of its own sales.
   Only the last kind is stored in the run.
7. **Listed and downloaded like other objects.** Any caller the policy
   allows can list sets and download their files. opengrids reads the
   values a grid shows, and their meaning and source, from the set.
8. **Evidence for a roll.** A set that a cited run or input set names is
   part of the roll's evidence
   ([`../valuation-provenance/intent.md`](../valuation-provenance/intent.md),
   item 4), and can't be deleted while that roll exists.

## Constraints

- **civil-os never fetches enrichment data.** Tools gather it. civil-os
  stores and checks what they register.
- **No repeated data**
  ([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
  Constraints). A set holds values no other object holds, and runs name
  its fields rather than copy them.
- **The format is tool-neutral and versioned**, apart from the fields
  themselves, which each set defines.
- **Licenses travel with the data.** Each field records its source's
  license. Some, such as OpenStreetMap's, put conditions on sharing data
  derived from it.
- **Synthetic data only**, including example fields and sources.
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Success criteria

- A synthetic enrichment set with a waterfront flag and a distance to
  water registers, is listed with its dictionary, and downloads with the
  checksums its catalog states.
- A set whose values file has a column its dictionary doesn't describe,
  or a parcel not in its dataset, is rejected with the reasons.
- A run that uses the waterfront flag names the set. An opengrids example
  built from the roll's evidence shows the flag on a grid, with its
  description and source.
- Deleting a set that a certified roll's evidence names is refused.

## Open questions (carry into spec)

- **Sale-time values.** Some enrichment changes over time, such as a new
  park. Are values only as of the set's dataset date, or may a set carry
  values per sale, as of the sale's date?
- **Improvements.** Is enrichment always per parcel, or can a set key
  values to improvements?
- **Shapes.** Should a set also store the reference shapes its distances
  were measured to (a downtown, the water polygons), as evidence for an
  appeal?
- **Detecting copies.** How does registration tell that a field repeats
  one the dataset holds: by name only, or by comparing values?
- **Field types.** Which types are allowed: numbers, booleans, categories
  with their categories listed, dates, text?
- **Becoming a civil-os field.** When every office uses a field, such as
  waterfront access, does it move into civil-os's own data, and what
  happens to the sets that already hold it?
- **Licensing.** Can civil-os serve a set to every caller the policy
  allows, whatever its sources' licenses, or does a deployment restrict
  sets by license?
- **Size.** Census and distance enrichment can add hundreds of columns.
  Is there a limit, or is a set split by source?

## Out of scope

- Fetching or computing enrichment in civil-os.
- Turning enrichment fields into civil-os fields.
- Converters from openavmkit's enriched data, or any tool's, into the
  format.

# Intent: enrichment sets

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-17, rewritten 2027-01-01 |
| **Status** | Draft, written at the owner's request. Accepted when merged. Replaces the version merged in #233 ([what changed](#what-changed-from-the-first-version)). |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Used by** | [`../modeling-runs/intent.md`](../modeling-runs/intent.md) (runs and land table sets), [`../valuation-provenance/intent.md`](../valuation-provenance/intent.md) (a roll's evidence) |

## Problem

Much of what moves a parcel's value isn't in civil-os. In a coastal town,
distance to the water may matter more than anything civil-os records about
the parcel. That data exists outside: OpenStreetMap has the water, parks and
golf courses, and commercial providers sell building permits and more.

- **Each tool fetches its own.** [openavmkit](https://github.com/larsiusprime/openavmkit)
  downloads OpenStreetMap data and measures distances to it. Another tool has
  to do the same again, and may get different numbers for the same parcel.
- **Sources drift.** OpenStreetMap changes daily. The same settings give
  different values next month, so an office can't repeat or explain a value
  unless the copy it used was kept.
- **Nobody can check the numbers.** If a tool uploads "distance to water:
  120 m", civil-os can store it, but can't say where it came from or whether
  it's right. An office defending a value in an appeal needs both.

## Proposed outcome

civil-os downloads the data itself, from sources it supports, and works out
the values for each parcel. Two objects, both in the real property assessment
module:

| | Enrichment set | Parcel enrichment set |
|---|---|---|
| **What** | A copy of one source, at one time, for the deployment's area | Values for each parcel, calculated from one enrichment set and one dataset |
| **Example** | Water, parks and golf courses from OpenStreetMap | Each parcel's distance to the nearest water |
| **Made from** | The source | An enrichment set and a [dataset](../archive/modeling-datasets/spec.md) |
| **Files kept** | Unless an admin turns that off | Always |
| **Named by** | Parcel enrichment sets | Runs, land table sets and grids |

1. **A catalog of source types.** civil-os lists the types it supports, with
   what each provides, its license and whether this deployment has it
   enabled. Types are part of a civil-os release: adding one is a code
   change. An admin enables the ones they want, and gives credentials for
   those that need them.
2. **Downloading makes an enrichment set.** A permitted user picks a type and
   its options, and a batch job downloads the source. Each download is a new
   set with its own ID, and a set never changes. One set can serve many
   datasets.
3. **Calculating makes a parcel enrichment set.** A user names an enrichment
   set and a dataset, and a batch job calculates the type's fields for the
   dataset's parcels. This includes parcels that were split or retired after
   a sale in the dataset, since models train on those sales. The result has
   its own ID and never changes.
4. **One interface for every type.** All enrichment sets have:
   - an ID, source type and schema version;
   - the source's own version or date, where it has one, and when it was
     downloaded;
   - the area covered and the options used;
   - the license and the attribution it requires;
   - each file's checksum and row count, and whether the files are kept.

   All are requested, listed, read and downloaded with the same calls. Every
   parcel enrichment set also names its enrichment set, its dataset and the
   version of the calculation.
5. **A schema for each type.** What differs is defined by the type, and
   documented and versioned like the dataset's fields:
   - its request options and credentials;
   - its source files and their columns;
   - its parcel fields: each one's name, type, unit and description, and how
     it's calculated.
6. **Other objects name fields, never copy them.** A run, land table set or
   grid names the parcel enrichment set and the field. civil-os can then
   recalculate a land value that depends on one.
7. **An admin can stop source files being kept**, for any type, when its
   license doesn't allow it ([Licensing](#licensing)).
8. **Evidence for a roll.** A parcel enrichment set that a cited run or land
   table set names is part of the roll's evidence, with the enrichment set
   behind it. Neither can be deleted while that roll exists.

### OpenStreetMap first

It needs no contract or credentials, openavmkit already uses it, and it tests
the hardest part, which is measuring from shapes. openavmkit's built-in
features are the starting list: water, parks, golf courses, universities and
coastline. The spec decides which to include and the exact tags for each.

A building permit provider, such as Shovels, would be a good second type. It
has records instead of shapes, an account and a contract, so it would show
whether the interface really is common. It's not part of the first version.

### Licensing

- **Source files are kept by default.** An admin can turn that off for a
  type. The job then deletes them once it has finished with them.
- **The enrichment set's record always stays**, with its source version,
  dates, license and checksums, marked as not kept. Parcel enrichment sets
  still have something to cite.
- **Turning it off has a cost:**
  - a new dataset needs a new download, which may be a newer version of the
    source. Differences between two datasets may then come from the source,
    not the parcels;
  - an office can show a distance and how it was calculated, but not the
    shape it was measured to.
- **A parcel enrichment set is always kept**, since it's what other objects
  cite. A source whose terms don't allow even that can't be a type.

### Custom data

Enrichment sets hold only what civil-os downloaded. Everything else has
another place:

| Data | Where it goes |
|---|---|
| An office's own facts about a parcel, such as a waterfront survey | The parcel's `properties`, which datasets already include |
| Values a tool made or brought for one land table set | That set's own fields |
| Values a tool made or brought for one run | That run's own variables |

The last two stay inside the object they came with, described by the tool and
not checked by civil-os. They never become enrichment sets. Where civil-os
supports a source, a tool should name the parcel enrichment set instead.
civil-os can't fully enforce that.

## Constraints

- **Only job-runner reaches the sources.** It needs outbound internet access,
  which a deployment can limit to the enabled types' hosts. With no type
  enabled, nothing is fetched and it needs no access.
- **Credentials are deployment secrets.** They're never in the database, a
  log or the API.
- **Sources learn as little as possible.** A request gives the area or keys
  the source needs, and never an owner's name.
- **Downloaded data is untrusted.** Sizes are limited, and files are checked
  against the type's schema before use.
- **No repeated data**
  ([`../assessment-workflow/intent.md`](../assessment-workflow/intent.md),
  Constraints). A type has no field for what a dataset already holds, such as
  a parcel's area.
- **Tests never call a real source.** They use synthetic files in the
  source's format.
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Success criteria

- An admin enables OpenStreetMap, and a user downloads an enrichment set and
  calculates a parcel enrichment set for a dataset, all through the API.
- Calculating twice from the same enrichment set and dataset gives the same
  values.
- One enrichment set is used with two datasets, without a second download.
- With storage turned off, no source files remain after the job, and the
  parcel enrichment set still names its source, version and license.
- A land table adjusts on distance to water by naming a parcel enrichment
  set's field, and civil-os recalculates its land values.
- A second, synthetic source type with records instead of shapes is added in
  a test without changing the shared interface.
- Deleting a set that a certified roll's evidence depends on is refused.

## Open questions (carry into spec)

- **One step or two?** With storage turned off, downloading and calculating
  must be one job. Should they always be, with the option to reuse an
  existing enrichment set?
- **Where OpenStreetMap data comes from.** A query service or a regional
  extract file? Public query services have usage limits, and extracts are
  larger but dated.
- **The area.** civil-os doesn't hold a jurisdiction's boundary. Is it the
  extent of the parcels, and how far beyond? A lake just outside still
  counts.
- **Nothing nearby.** How does a field say "no water within the area we
  downloaded", as opposed to "unknown"?
- **How distances are measured.** From the parcel's edge or its centroid?
  openavmkit's method should be compared, so its models don't lose accuracy.
- **Old sales.** A sale from five years ago gets today's distances, though a
  park may have opened since. Is that acceptable, or are older copies of the
  source needed?
- **Improvements.** Is a field always per parcel? Permits may belong to a
  building.
- **Matching.** Permits come with addresses or parcel numbers. How are they
  matched to parcels, and how are failures reported?
- **Share-alike terms.** What does OpenStreetMap's license require when an
  office shares a parcel enrichment set, or publishes grids built on one?
- **Who may download.** Any user the policy allows, or only admins? Paid
  sources may charge for each request.
- **Schedules.** Are downloads only on request, or can they repeat?

## Out of scope

- Uploading enrichment, by people or tools.
- Source types defined by a deployment, or as plugins.
- Turning enrichment fields into civil-os fields.
- Changing openavmkit to read parcel enrichment sets.

## What changed from the first version

| First version (#233) | Now (owner, 2027-01-01) |
|---|---|
| Tools gather enrichment and register it. civil-os never fetches it. | civil-os downloads it and calculates the values. Nobody uploads it. |
| Each set defines its own fields | Each source type does |
| One object, tied to a dataset | Two: the source's copy, and the values for a dataset |
| An office's own columns are enrichment | They're parcel `properties`, or stay in the set or run that used them |

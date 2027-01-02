# Plan: modeling runs

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `164c90c`, #252, and corrected with this plan), from [`intent.md`](intent.md) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2027-01-01 |
| **Status** | Draft. Accepted when merged. |

## Ground rules

- **Branches and PRs.** The work lands in four PRs. Each is branched from `main`
  **after the previous one has merged**, never from another PR's branch. The
  agent never pushes to `main`. The owner merges each PR.
- **Each step is one commit** with a conventional-commit message. Every commit
  builds and passes `mise run check`. A proto change, its regenerated code and
  every handler it needs are one commit.
- **Plan and code stay in sync.** If the work departs from this plan, `plan.md`
  changes in the same commit. If the departure changes the spec, the agent stops
  and asks the owner first.
- **Checks run before "done"**, and their output goes in the PR description.
- **The schema changes in HCL only.** The owner reviews it and generates the
  migration, following `.claude/skills/atlas-migrations/SKILL.md`. The agent
  never runs Atlas or writes in `database/migrations`.
- **Synthetic data only.**

The e2e tests run in their own compose project, `civil-os-e2e`. The default
project holds data the owner keeps, so it is never taken down. If it's running,
it holds the ports, and the agent asks the owner before stopping it.

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `feat/modeling-run-tables` | `feat: modeling run tables` | Go module minor, migration |
| 2 | `feat/modeling-run-checks` | `feat: modeling run checks` | Go module minor |
| 3 | `feat/modeling-runs-api` | `feat: modeling runs API` | public-api minor and Go module, new required settings |
| 4 | `docs/archive-modeling-runs` | `docs: archive the modeling runs docs` | none |

PR 1 is the schema alone, for the owner's Atlas review. PR 2 is the checker as a
package that nothing calls yet. It's the largest part, and the one most likely to
show that the format needs a change, so it comes before the API. PR 3 makes it a
job with an API. PR 4 moves the docs.

## Owner decisions

Merging this plan accepts these. The spec is corrected to match.

1. **The check on `modeling_run_files` is looser than first written.** The spec
   had a file's run set exactly when it's recorded. The storage package inserts
   the row without a name, and marks it recorded in a statement of its own, so no
   order of statements passes that check. Instead, a recorded file must have its
   name and run.
2. **Two operations for the same uploads return the same run.** The spec said
   they make one run, but not what the second operation returns.
3. **Two more limits on untrusted files:** a 16 MiB Parquet footer, and 256 MiB
   of memory to read a column. A small file can otherwise unpack into gigabytes
   and stop job-runner.
4. **Weights add up to 1 within 0.00001**, since they may be 32-bit numbers.
5. **The grid check moves out of the e2e tests**, to a generated county. The
   synthetic fixtures have seven sales, too few to fit a rate.
6. **The memory test runs locally, not in CI**, as for datasets. The bound is the
   same too: 512 MiB.

## Findings from planning

Checked against the code on `main` at `164c90c`.

1. **`objectstore` can't read by range.** `Store.Read` streams a whole object. A
   Parquet reader needs random access (step 2.1).
2. **Storage errors look like internal ones to a job.** The jobs package only
   recognizes `*connect.Error`, and `objectstore` returns its own type. So a
   checksum mismatch would be retried three times, then reported as "job failed".
   The job converts them (step 3.1).
3. **`MarkRecorded` accepts a row already recorded under the same key.** So it
   doesn't stop a second operation from inserting a second run with no files. The
   job locks the rows and checks them first (step 3.1).
4. **The Parquet library limits a page's unpacked size, but not a column's
   memory**, and some bad files make it panic. It takes the page limit and the
   memory allocator as settings, so a capped one covers most of the rest. Some
   decoders allocate outside it, so step 2.3 checks those itself.
   *(Corrected in PR 2: this first said there was no page limit.)* PR 2 found
   three more ways for a small file to fill the memory, and closes each: some
   codecs unpack more than a page declares, a dictionary of empty text takes six
   times its size, and a 16 MiB footer of tiny entries takes over 500 MiB. So a
   footer can have at most 1,000,000 entries, enough for 500 columns in over 200
   row groups.
5. **Purpose limits are per purpose, not per file.** The RPC checks the manifest's
   1 MiB, the settings' 10 MiB, and each file's type itself.
6. **job-runner can't read from the local store.** Its SeaweedFS identity only has
   `Write`. It now needs `Read` too (step 3.2).
7. **A dataset's own manifest lists its columns**, `properties.*` included, so
   variables can be checked against it without opening every file.
8. **opengrids isn't versioned**, so the check pins a commit (`1b36cce`).

## Reading the spec

Where the spec leaves room, this plan reads it as follows:

- Every model group has at least one parcel in `predictions`.
- With a contributions file, a group with no sales has a largest gap ratio of 0
  and no rows off.
- Every `allocation_area` in `predictions` is in `allocations`, and the other way
  round.
- A variable needs the same Parquet type in both features files: text for
  `string`, a number for `number`, and a boolean for `boolean`.
- `valuation_date` must be written exactly as `YYYY-MM-DD`.
- A problem's field is `<file>` or `<file>.<column>`, such as
  `predictions.value`. For the manifest, it's the key's path, such as
  `manifest.model_groups[2].ensemble`.
- After the 100th problem, one last entry says how many were left out.
- A variable whose type in the manifest doesn't match its dataset column's type
  isn't a problem. The tool may have converted it.

**For the owner to decide before PR 2 merges:** the checker refuses text in the
`DELTA_BYTE_ARRAY` encoding. It stores each value as what differs from the one
before, so a few kilobytes can stand for gigabytes, and the library unpacks it
outside the memory limit. Common tools don't use it unless they're asked to. The
spec doesn't mention encodings, so it would gain a line.

## PR 1: tables (`feat/modeling-run-tables`)

**1.1 Schema** (`feat: modeling run tables`), in `database/schema/schema.pg.hcl`:

- `modeling_runs`, with unique `public_id` and `operation_id`; foreign keys to its
  dataset, `revises_id` and `property_run_id`, all `RESTRICT`; and checks on:
  - the values of `value_kind` and `land_method`;
  - a land method for a land run only, and a property run for a land run only;
  - a description for `allocation` and `other`;
  - the form of `format_version`.
- Two list indexes, newest first: one on `created_at`, and one that starts with
  the dataset, which also serves its foreign key. `value_kind` filters within
  them, since it has two values.
- `modeling_run_model_groups`, with its own ID and `public_id`, unique on the run
  and `group_key`, and on the run and `position`; with checks that `ensemble` is
  null for one model only, and that each pair of gap columns is set or null
  together.
- `modeling_run_files`, with the storage spec's catalog columns and decision 1's
  check.
- A `core.touch_system_updated_at` trigger where a table has
  `system_updated_at`, which `TestSystemUpdatedAtTriggers` requires.

`mise run check`, then the agent stops for the owner's review. The owner runs
`mise run db:diff` and `mise run db:validate`, and the agent reviews the migration
against the HCL before it's committed.

**1.2 Tests** (`test: modeling run constraints`): each check refuses a row that
breaks it. A dataset with a run can't be deleted. The storage package can issue an
upload, and record it, against the real table.

**Checks:** `mise run check`; `mise run test:integration`.

## PR 2: checks (`feat/modeling-run-checks`)

All in a new `internal/modelingruns`, apart from step 2.1. The checker knows
nothing of jobs or buckets. It's given the run's files and its dataset's, each as
something it can read at any offset. Tests and the conversion in step 2.5 give it
a local folder.

**2.1 Ranged reads** (`feat: ranged reads from object storage`):
`Store.OpenAt` returns an `io.ReaderAt` for a recorded object, with its size. It
reads ahead in blocks, so a column isn't thousands of small requests. Tested on
SeaweedFS and Azurite.

**2.2 Manifest** (`feat: modeling run manifest`): parsing that refuses unknown and
repeated keys, and every manifest rule in the spec. Also the list of files a
manifest calls for, which finds missing and unexpected ones. `settings.json` must
be a JSON object, and is otherwise not read.

**2.3 Parquet files** (`feat: modeling run file checks`):

- One Go table defines each file's columns, types and nullability. The README test
  in step 3.3 uses it too.
- The limits come first: footer, rows, columns, and the capped allocator. A panic
  while reading a file becomes a problem with that file.
- Files are read one column at a time. IDs become row numbers as they're read, so
  each is held once. `predictions` and `sales` come first, since the others must
  match their rows.
- Parcels are checked against the dataset's `parcels` versions on its legal date,
  and sales against its `sales`.
- Contributions add to one running total for each row, in 64-bit numbers, and the
  gaps are worked out at the end.
- Problems are collected with a count and the first 5 IDs each.
- Unit tests: a small valid run for each kind and land method, then one change for
  each rule, with the problem it must report. Crafted files cover both new limits.

**2.4 Memory test** (`test: modeling run memory check`): build tag `perf`,
`mise run perf:runs`. It generates runs of 100,000 and 250,000 parcels with 30
variables and a median of three models. Peak heap must stay under 512 MiB. It logs
sizes and times, which go in the spec's Storage section in the same commit.

**2.5 Real runs and grids** (`test: build a grid from a modeling run`):

- A generated county with a few hundred sales, as a property run and a land run.
  `test/modelingruns/build_grid.py` builds one grid from each with opengrids, and
  checks that no contribution or characteristic is missing. It pins its packages
  inline and runs with `uv`, which CI's Go job now installs. The county's models
  are linear, so the grids' rates must be exactly the models'.
- **By hand, before the PR is opened:** a real Model Runner run on its synthetic
  county is converted to this format, checked, and used for a grid. So is a land
  run written from the same data. The script isn't committed, since Model Runner's
  publish button replaces it. The results go in the PR description. **If either
  shows that the format should change, the agent stops and asks the owner.**

**Checks:** `mise run check`; `mise run test:integration`; `mise run perf:runs`.

## PR 3: API (`feat/modeling-runs-api`)

**3.1 Protos, job and handlers** (`feat: modeling runs API`), one commit:

- The public API exactly as the spec gives it. `civil.mesh.modeling.v1` gains
  `ModelingRunsReadService` and `ModelingRunsJobService`. Then
  `mise run generate`.
- **The purpose** `modeling-runs`, declared in `internal/modelingruns` with the
  file names' enum mapping and the run reads. job-runner and the reader both
  register it, and refuse to start without its setting.
- **`CreateModelingRunUploadUrls`:** checks each file's size and type, issues the
  uploads and sets their names in one transaction.
- **`CreateModelingRun`:** checks that the uploads exist, aren't recorded, have
  different names and include the four required files, then queues the job.
- **The job** `real_property_assessment.modeling_run` (3 attempts, 2 hours) does
  the spec's five steps, and reports progress per file. Its transaction locks the
  upload rows in ID order before it inserts anything. Problems become one
  `INVALID_ARGUMENT` with a `google.rpc.BadRequest`. Storage errors keep their
  codes.
- **Reader:** get, list with both filters, and download URLs.
- **Gateway:** routing, `Unavailable` without job-runner's host, `traceparent`
  forwarded, and the `ModelingRun` entry in `operationResponses`.
- **Tests:** the spec's integration list. Two operations for the same uploads are
  run at once, and one is stopped after each of the job's steps. `publicServices`
  gains the new service, so `TestPublicRPCs` covers it.

**3.2 Compose and e2e** (`test: modeling runs through the gateway`): both services
get the setting, and job-runner's SeaweedFS identity gains `Read`. The e2e test
makes a dataset, uploads a small run of it, follows the operation, finds the run
with each filter, downloads every file and checks each checksum. It also uploads a
run with two mistakes, and gets both back.

**3.3 Docs** (`docs: modeling runs`): the format in the public API README, with a
small sample run, and the two settings in `docs/architecture.md`. A unit test
holds the README's columns to the checker's table, and another checks the sample
run with the checker. An integration test runs the job as a role with only the
documented grants.

**Checks:** `mise run check`; `buf format --diff --exit-code` in `api/`;
generated-code freshness; `buf breaking`; `mise run test:integration`; e2e in its
own compose project.

**PR description**, for the owner to apply before upgrading a deployment: the two
required settings, the bucket permissions and the database grants in the spec's
[Deploying](spec.md#deploying) section.

**After release:** it goes to one environment first. Part 2 of the owner's manual
AWS check (object storage spec) must pass there before any other environment gets
it.

## PR 4: archive (`docs/archive-modeling-runs`)

**4.1** (`docs: archive the modeling runs docs`): move `docs/modeling-runs/` to
`docs/archive/modeling-runs/`, and fix every link to it. The input sets draft
(#251) links to the intent, so whichever merges second fixes those links.

## Not in this plan

Model Runner's publish button and land model, which are that repo's work; input
sets; and the cleanup job for unused files.

## Acceptance criteria → steps

| Spec criterion | Where |
|---|---|
| 1. Any tool can upload using the public API and README | 3.2, 3.3 |
| 2. Every rule is enforced, with all problems in one report | 2.2, 2.3, 3.2 |
| 3. A run's ID is enough to get its files and dataset, and build a grid | 2.5, 3.2 |
| 4. No file repeats another's values | 2.3: unlisted columns are refused |
| 5. A real Model Runner run and a land run are accepted | 2.5 |
| 6. The README documents the format, with a sample run | 3.3 |
| 7. Part 2 of the AWS check passes | After PR 3's release |

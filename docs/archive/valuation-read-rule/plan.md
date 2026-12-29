# Plan: a named valuation picks its own values

| | |
|---|---|
| **Implements** | [`spec.md`](spec.md) (accepted in `68c02d1`, #245) |
| **Author** | Claude (drafted for Jackson, owner / approving engineer) |
| **Date** | 2026-12-29 |
| **Status** | Draft. Accepted when merged. |

The queries and fixtures below were prototyped against the integration tests
before this plan was written. [Findings](#findings) says what that showed.

## Ground rules

- **Branches and PRs.** Two PRs, each branched from `main` after the previous
  one has merged. The agent never pushes to `main`. The owner merges.
- **Each step is one commit** with a conventional-commit message. Every commit
  builds and passes `mise run check` and the integration tests.
- **Plan and code stay in sync.** If implementation departs from this plan,
  `plan.md` is updated in the same commit. If the departure changes the spec,
  the agent stops and asks the owner first.
- **Verification before "done".** Checks are run locally, and their output
  goes in the PR description.
- **Generated code is never edited by hand.** Proto changes go through
  `mise run generate`.
- **No schema change,** so no migration and no Atlas.
- **Synthetic data only.**

## PR overview

| PR | Branch | Title | Release effect |
|---|---|---|---|
| 1 | `fix/valuation-read-rule` | `fix: return a named valuation's own values` | public-api patch and Go module patch |
| 2 | `docs/archive-valuation-read-rule` | `docs: archive the valuation read rule docs` | none |

## Files that change

| File | Change |
|---|---|
| `database/fixtures/synthetic.sql` | A second valuation, and three improvements ([Step 1](#step-1-fixtures)) |
| `internal/testutil/fixtures.go` | Constants for them |
| `internal/parcelrow/parcelrow.go` | Land values no longer filter by `legal_as_of` |
| `services/database-reader/improvements.go` | Improvement values, the same |
| `services/database-reader/parcels.go` | The new improvement value totals |
| `internal/datasetexport/schema.go` | `parcel_values` and `improvement_values` no longer filter by `legal_as_of` |
| `api/proto/public/…/{parcels,improvements,modeling}/v1/*.proto` | Descriptions only |
| `api/proto/mesh/…/{parcels,improvements,modeling}/v1/*.proto` | Matching comments |
| `api/gen/go`, `internal/gen/go`, `sdk/js` | Regenerated |
| `api/proto/public/README.md` | A "Values" section, and the dataset notes |
| The modeling datasets `spec.md` | Its two mentions of values in effect at `legal_as_of` |
| Tests | Listed in each step |

The database writer also uses `internal/parcelrow`, but never names a
valuation, so its responses don't change.

## Order of work: PR 1

### Step 1: fixtures

`test: a second valuation and changed buildings in the fixtures`

**Valuation 2** is `FX-2023`, dated 2023-01-01. A record's rows in two
valuations can't overlap, so for the records it values, valuation 1's rows
start at 2025-01-01 instead of 2020-01-01. Valuation 2's rows cover
2023-01-01 to 2025-01-01. Only parcels 13, 16, 18 and 19 are affected, so
the tests that retire other parcels still find the rows they expect.

| Parcel | Case | Improvement |
|---|---|---|
| 13 | Same building throughout | 13, already there |
| 16 | Building demolished | 19, on it from 2020-01-01 to 2024-01-01 |
| 18 | Vacant, then built on | 20, from 2024-01-01, with no value |
| 19 | Building whose link is dated late | 21, from 2024-01-01, valued in valuation 2 |

The three new improvements aren't primary, so the counts of primary
improvements don't change. Market values are below. Assessed values are 90%
of them.

| Valuation 2 | Land | Improvement value |
|---|---|---|
| Parcel n (13, 16, 18, 19) | 90000 + 5000n | |
| Improvement k (13, 19, 21) | | 70000 + 2000k |

The existing value inserts cross-join every valuation, so they now name
valuation 1.

`ImprovementCount` becomes 21, and new constants name valuation 2, its
parcels and the new improvements. The fixture header describes them all. These
tests count fixture rows and need new numbers:

- `TestReferenceData`: two valuations;
- `TestEveryReturnedImprovementIsReadable`: improvement 19 is no longer
  returned by any read as of now, like 17;
- `TestExportThroughObjectStore` and `TestSnapshot`: 19 improvements and links
  rather than 17.

### Step 2: land values and improvement values

`fix: read land and improvement values by valuation alone`

- Remove the `legal_valid_range` condition from the value joins in
  `parcelrow.go` and `improvements.go`. The unique index on record and
  valuation keeps it to one row.
- Update the public descriptions and mesh comments of `valuation_id` and the
  four value fields, and regenerate.

**Tests:** for parcel 13 and improvement 13, both valuations return their own
values with `legal_as_of` unset, in 2022 and in 2024. The existing checks for
no valuation and an unknown one stay.

### Step 3: improvement totals

`fix: total a parcel's improvement values as of the valuation's date`

The value sums leave the `imp_totals` step of the summary query, which goes on
reading today's buildings. Four steps are added:

1. **`valuation`**: the named valuation's row. It's empty for none or an
   unknown one, and then so is everything below.
2. **`value_homes`**: for every improvement ever linked to a requested parcel,
   the one parcel its value belongs to. All its links are considered, including
   links to parcels that weren't requested. `DISTINCT ON (improvement_id)`
   picks the first by:

   ```sql
   ORDER BY pi.improvement_id,
     CASE WHEN pi.legal_valid_range @> v.valuation_date THEN 0
          WHEN lower(pi.legal_valid_range) > v.valuation_date THEN 1
          ELSE 2 END,
     CASE WHEN lower(pi.legal_valid_range) > v.valuation_date
          THEN lower(pi.legal_valid_range) END,
     upper(pi.legal_valid_range) DESC
   ```

3. **`value_totals`**: the sums by parcel, leaving out voided improvements.
4. **`vacant_then`**: requested parcels with an attribute row at the
   valuation's date and no non-voided improvement linked then.

A total is the parcel's sum, else `0` if it's in `vacant_then`, else null.

**`value_totals` and `vacant_then` are `AS MATERIALIZED`,** with a comment
saying why: without it the planner merges them into the outer join, and a
100-parcel read takes nearly twice as long (finding 2).

Update the descriptions of the two totals, and regenerate.

**Tests,** by parcel ID and by feature ID:

| Parcel | Valuation 1 (2025) | Valuation 2 (2023) |
|---|---|---|
| 13 | `106000.0000` | `96000.0000` |
| 16 | `0.0000` | `108000.0000`, with no `improvement_ids` |
| 18 | Unset: its building has no value | `0.0000`, with one `improvement_id` |
| 19 | Unset, the same | `112000.0000` |

Cases the fixtures don't hold are set up in the test's own database copy:

- improvement 18, which moves from parcel 11 to 12 in 2024, given a value in
  each valuation: it counts towards parcel 11 in 2023 and parcel 12 in 2025,
  and never both, whether one or both are requested;
- an improvement whose only link ended before the valuation's date;
- an improvement with two links after it: the earlier one wins;
- a voided improvement counts nowhere, and its parcel reads as vacant;
- a parcel with no record at the valuation's date is unset;
- an unknown valuation leaves every total unset, even on a vacant parcel.

`TestImprovementsAgreeWithSummary` keeps its characteristics check for every
parcel and date. Its value check stays for the parcels whose improvements are
the same at both dates, and its comment says why.

### Step 4: modeling datasets

`fix: export a named valuation's values whatever the legal date`

- Remove the `legal_valid_range` condition from both value files in
  `schema.go`. `SchemaVersion` stays `"1.0"`.
- Update `CreateModelingDatasetRequest.valuation_id`'s description and its mesh
  comment, and regenerate.
- Correct the two lines in the modeling datasets spec.

**Tests,** in `TestValuation`, with a `legal_as_of` in 2026:

- valuation 2 gives parcel 13 and improvement 13 their 2023 values, and
  valuation 1 their 2025 ones;
- improvement 19, demolished, has no row;
- a parcel retired before `legal_as_of`, in the dataset only through a sale,
  has its value.

### Step 5: README and e2e

`docs: explain how values are read`

- **"Values" section:** the read rule, which buildings the totals cover, what
  `0.0000` and unset mean, and that adding up values over `improvement_ids`
  doesn't always give the total.
- **"Modeling datasets":** which records the value files cover, and that
  demolished buildings aren't in them.
- **E2e:** parcel 16 under valuation 2, through the gateway, has land value
  `170000.0000` and improvement total `108000.0000`. The response passes its
  own protovalidate rules.

## Order of work: PR 2

After PR 1 merges, move `docs/valuation-read-rule/` to `docs/archive/`, fix
the links to it, and mark
[`../../valuation-legal-time/intent.md`](../../valuation-legal-time/intent.md) as
resolved by it.

## Findings

From the prototype on `68c02d1`:

1. **Nothing else depends on the old filter.** With all four queries and the
   fixtures changed, the only failures caused by the change were the four count
   checks in step 1. That full run used an earlier form of the totals query.
   The planned form was checked against step 3's table and timed, but not yet
   run against the whole suite.
2. **Speed.** Median time of 200 summary reads with a valuation, on a
   generated county of 50,000 parcels:

   | Parcels per read | Before | Plain CTEs | As planned |
   |---|---|---|---|
   | 1 | 6.5 ms | 6.8 ms | 8.6 ms |
   | 100 | 36.9 ms | 66.5 ms | 41.4 ms |

3. **One unrelated failure, once.** The object store's SeaweedFS test failed in
   the full run, then passed alone, both on `main` and with the prototype. If
   it recurs, it's reported and not worked around.

## Risks

| Risk | Handling |
|---|---|
| **The totals query is the riskiest step.** A wrong tie-break moves a value to another parcel with no error. | The test table, and the moving-improvement tests, which check both parcels. |
| Totals change on upgrade | Expected by the spec. The release note says so. |
| A false `0.0000`: a building linked late, with no value, on a parcel whose record goes back further | The query below counts these before an upgrade. |
| Real link histories differ from the generated county's, which has one link per improvement | The query reads only requested parcels' improvements through indexes, so extra links cost little. |
| #244 moves the modeling datasets docs | Step 4 edits the spec wherever it is on `main`, and fixes this folder's links to it if they moved. |

**Options rejected:**

- **Send the valuation's date as `legal_as_of`.** It would change the owner,
  address and land use too.
- **A second query for the totals.** It avoids the planner problem, but could
  see different data from the first unless both run in one transaction.
- **A database function.** It needs a migration, for one caller.

### Checking a deployment before upgrading

This read-only query counts, for each valuation, the parcels that will show a
zero improvement total although an unvalued building was linked to them after
the valuation's date. Most should be new construction. A count close to all
the parcels with unvalued buildings suggests links dated from a load. On the
fixtures it returns one parcel, 18, for valuation 2.

```sql
SELECT v.public_id, v.valuation_date, count(DISTINCT p.parcel_id)
FROM core.valuations v
JOIN core.parcel_attributes pa ON pa.legal_valid_range @> v.valuation_date
JOIN core.parcels p ON p.parcel_id = pa.parcel_id AND NOT p.is_voided
WHERE NOT EXISTS (
        SELECT 1 FROM core.parcel_improvements pi
        JOIN core.improvements i ON i.improvement_id = pi.improvement_id AND NOT i.is_voided
        WHERE pi.parcel_id = p.parcel_id AND pi.legal_valid_range @> v.valuation_date)
  AND EXISTS (
        SELECT 1 FROM core.parcel_improvements pi
        JOIN core.improvements i ON i.improvement_id = pi.improvement_id AND NOT i.is_voided
        WHERE pi.parcel_id = p.parcel_id AND lower(pi.legal_valid_range) > v.valuation_date
          AND NOT EXISTS (
                SELECT 1 FROM core.improvement_valuations iv
                WHERE iv.improvement_id = i.improvement_id AND iv.valuation_id = v.valuation_id))
GROUP BY v.valuation_id
ORDER BY v.valuation_date;
```

It can count a parcel that also has a valued building, whose total isn't zero,
so it's an upper bound.

## Proof

Before PR 1 is reported as done:

- `mise run check`, `mise run test:integration`, `buf format --diff
  --exit-code`, `buf breaking`, and no diff in generated code after
  `mise run generate`;
- the e2e tests, in their own compose project (`-p civil-os-e2e`). If the
  default stack is running, the agent asks before stopping it;
- the summary read timed before and after on a generated county of 50,000
  parcels, as in finding 2. A median for 100 parcels more than 25% slower than
  `main` is investigated before the PR is opened;
- each of the spec's success criteria, matched to the test that shows it.

**Release note,** in the PR description for the owner to add to the GitHub
release, since release-please lists only the title:

> Reads that name a valuation now return its values whatever the legal date. A
> parcel's improvement totals cover the buildings on it at the valuation's
> date, so some totals will change. Modeling datasets made before this release
> that name a prior valuation may be missing values: make them again.

## Out of scope

Everything the spec leaves out, and Record Keeper's selector, which has its own
spec and plan in its repo.

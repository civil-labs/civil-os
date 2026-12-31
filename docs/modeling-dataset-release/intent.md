# Intent: a modeling dataset says which civil-os release made it

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-31 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Extends** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md) |
| **Depends on** | The instance version intent (`docs/instance-version/intent.md`, PR #249), for how a running service learns its release |

## Problem

A modeling dataset never changes, and is meant to be evidence for the values
built on it. It records what was asked for, when the database was read and the
`schema_version` of its files. It doesn't record which code wrote them.

`schema_version` can't stand in for that. It describes the files' layout and
what their columns mean, so it stays the same when a bug in the export is
fixed. Suppose a release left some sales out by mistake and the next one put
them back. Datasets from both say `1.0`, and nothing in either tells them
apart. Finding the affected ones means comparing each dataset's `create_time`
with a record of when that deployment was upgraded, which civil-os doesn't
keep. Someone holding only the downloaded files can't do even that.

## Proposed outcome

1. **Each new dataset records the civil-os release that made it,** such as
   `0.11.1`: the release of the job-runner that wrote its files.
2. **The API and the manifest both show it.** A client sees it when it reads or
   lists datasets, and a person with only the files finds it in
   `manifest.json`.
3. **It comes from the running build,** not from a deployment setting.
4. **A build that isn't a release says so,** and identifies its commit, so a
   dataset from a `main` image doesn't pass for a release's.
5. **Datasets made before this say it's unknown.** They aren't given a guess.

## Success criteria

- A dataset made by a release image reports that release, the same in the API
  and in its manifest.
- After an upgrade, older datasets still report the release that made them.
- Given a release with a known export bug, someone can list the datasets it
  made, using the public API.
- A dataset made before this change still reads and downloads, with no release
  shown.
- A dataset made on the compose stack is marked as not from a release.

## Affected users and systems

- **Modelers and support staff** can tell whether a known bug affects a
  dataset, and so whether to make a new one.
- **job-runner** records the release. **database-reader** and the **gateway**
  return it.
- **The dataset catalog** gains somewhere to keep it.
- **Tools that read datasets** don't have to change.

## Constraints

- **It's for tracing problems, not for compatibility.** Tools keep checking
  `schema_version` to decide whether they can read a dataset. The README should
  say so.
- **One way to learn the release.** Images are built from `main` and given
  their release tag later, so no service knows its release today. The instance
  version work has to solve that, and this uses its answer rather than a second
  one.
- **Finished datasets don't change.** Existing manifests aren't rewritten.
- **Schema changes:** the owner generates the migrations
  ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Questions for the spec

- **Does a new manifest key raise `schema_version`?** The rule covers files and
  columns, and doesn't mention the manifest's own keys. The suggestion is a
  minor version, `1.1`, since tools already have to accept those.
- **One value or two?** The release and the commit could be one string or
  separate fields. It should match what the instance version work reports.
- **Is a filter needed** on `ListModelingDatasets`, or is it enough that each
  dataset listed shows its release? The suggestion is no filter until there are
  enough datasets to need one.

## Out of scope

- **The database's schema or migration version.** The files are a layer over
  the tables, and tools shouldn't depend on what's beneath.
- **Finding or flagging affected datasets automatically,** or remaking them.
- **Modeling runs and input sets.** Other tools make those, and their formats
  name the tool and its version.
- **Other files civil-os writes,** such as roll exports. They can follow the
  same approach when they're built.

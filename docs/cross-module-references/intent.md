# Intent: keeping references between modules correct

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Depends on [`../platform-architecture/intent.md`](../platform-architecture/intent.md), [`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md) (the job service, working name `job-runner`) and [`../live-updates/intent.md`](../live-updates/intent.md). Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Related** | The module service grouping intent (PR #196), whose cross-module read question this relies on |

## Problem

The platform architecture intent splits civil-os into a core and modules,
each owning its own schema. References that leave a schema, **between
modules** or **into the core**, are `public_id`s with no foreign key.
Nothing says how those references are kept correct.

A plain foreign key between two module schemas would work today, since all
schemas share one database, but it conflicts with the platform intent:

- **It stops working when a module moves to its own cluster.** Postgres has
  no foreign keys across databases, and the platform intent plans for the
  move.
- **It gives one office power over another's records.** `ON DELETE
  RESTRICT` lets one module's rows block another office from changing its
  own records; `CASCADE` lets one office's change remove another's rows. The
  platform intent rules out "reject" for voids of referenced records.
- **It couples migrations and restores.** One module's schema change must
  allow for another's table, and restoring one module to an earlier point
  leaves the other's references dangling.
- **It guarantees little.** civil-os voids rather than deletes, so a
  referenced row nearly always exists. A foreign key points at the identity
  table (e.g. `parcels`) and can't say the record was live at the legal time
  that matters. It catches an ID that never existed, and not much more.

All of this holds for the core too. The core is always on, but a module
moved to its own cluster is in a different database from it, and a core
record can be voided like any other. References across instances
(federated IDs, in the platform intent) can't have foreign keys at all,
and need the same answer.

Without one:

- a module can store a `public_id` that never existed, or that names a
  record not live when it should be;
- a record voided, retired or merged by its owning office leaves other
  modules pointing at it with no one told;
- loaders writing SQL can do both without any check.

## Proposed outcome

Three layers, and no foreign keys between modules or into the core. The
core counts as an owning module here: references to core records are
checked, followed and reconciled the same way, and core voids, retires and
merges are events like any module's.

1. **Checked on write.** Before a module stores a reference, it asks the
   owning module, through that module's read interface, whether the record
   exists and is live at the legal time the reference covers. A reference
   that fails is `FAILED_PRECONDITION`, naming it. This checks more than a
   foreign key would (liveness, not just existence), and works the same
   whether the two modules share a process or not.
2. **Followed by events.** Owning modules' voids, retires and merges are
   events in the live-updates outbox, which triggers capture whatever made
   the change (API, loader or SQL). A module that holds references to a kind
   of record consumes those events on the server and applies **its own
   rule** for each reference: keep it and flag it, repoint it (after a
   merge), end it at the event's legal time, or nothing. The owning office's
   change is never blocked, and the referencing office decides what it means
   for its records.
3. **Reconciled on a schedule.** A periodic job in the job service lists
   every cross-module reference that's dangling, points at a voided record,
   or falls outside its target's legal life, and reports them to the office
   that owns the referencing records. It catches what layers 1 and 2 missed:
   loader writes, events consumed while a module was down, and bugs.

Each module **declares its cross-module references** (table, column, target
module and record kind, and the rule for each event) in code, as it declares
storage purposes. The write check, the event consumer and the reconciliation
job all read that declaration, so a new reference gets all three layers by
being declared.

References across instances (federated IDs) get layers 2 and 3 through the
federation feed, and layer 1 through the other instance's public API, when
federation is specced.

## Constraints

- **The platform intent stands:** no foreign keys between modules or into
  the core, and "reject" is never the rule for voids of referenced records.
  Foreign keys stay inside one schema.
- **No office blocks another.** Nothing in these layers stops the owning
  module from voiding, retiring or merging its records.
- **The same interface in-process and across services.** The write check
  calls the owning module's read interface; it mustn't matter whether that's
  a function call or a mesh call (the cross-module read question in PR #196).
- **Cross-module lookups are batched.** Every read one module offers
  another takes a list of `public_id`s (bounded, as the reverse-lookup reads
  take 1 to 100) and returns them in one call. No module looks up references
  one row at a time: in-process that's a loop of queries, and across
  services it's a round trip per row. The owning module turns the
  `public_id`s into its own `bigint` IDs once, at its edge, and joins on
  `bigint` inside its schema, so the UUID is paid for once per call, not once
  per join.
- **Loaders keep writing by SQL.** They skip layer 1, so layers 2 and 3 must
  cover their writes.
- **No public API change is required.** Reconciliation reports and flags may
  add reads later; the spec decides.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- A module refuses to store a reference to a record that doesn't exist, or
  isn't live at the reference's legal time, through the API.
- Voiding a record in one module is never refused because another module
  refers to it, and the referencing module applies its declared rule within
  a set time of the void (the spec sets it).
- A reference written by SQL to a missing or voided record appears in the
  next reconciliation report for the referencing office.
- Merging two records in an owning module repoints references in modules
  whose rule says to, and flags them in modules whose rule says to flag.
- The same tests pass with the two modules in one process and in separate
  services.
- A batched cross-module lookup of a full batch, at a synthetic scale the
  spec sets, is benchmarked against the same lookup by `bigint` in one
  schema, in one process and across services, so the cost of resolving
  `public_id`s is known rather than assumed.

## Open questions (carry into spec)

- **Hot paths across modules.** Some reads need another module's fields on
  every call, such as a search in one module filtered by a field another
  module owns. A batched call per request may still be too slow there. Should
  a module keep a local, read-only copy of the few fields it needs, kept
  current by the same layer 2 event consumer? If so: which fields may be
  copied (the source module's classification and confidentiality labels
  travel with them), how stale a copy may be, and how one is rebuilt from
  scratch.

- **A database backstop for loaders.** A one-way constraint trigger on the
  referencing table (checking the other schema on insert and update, nothing
  on the referenced side) would catch bad loader writes at once. It only
  works while both schemas share a database and must be dropped before a
  module moves. Allowed per reference, or never?
- **Event rules.** What rules can a reference declare (flag, repoint, end,
  ignore), and are rules allowed to write the referencing module's rows
  without a person, or only to flag them?
- **Where a flag lives.** A column on the referencing row, a shared
  "reference issues" table per module, or only the reconciliation report?
- **Ordering and replay.** Layer 2 relies on the outbox keeping events long
  enough for a module that was down to catch up. The live-updates intent's
  retention question has to answer this case too.
- **Legal time.** Does layer 1 check the reference's whole legal range, or
  only its start? Does a retire that shortens a target's life count as an
  event for references past the new end?
- **Report delivery.** Who sees the reconciliation report, and how: a read,
  a file in object storage, or a notification to the office's admins?

## Out of scope

- Federation itself, beyond noting that federated IDs follow the same layers.
- Merging records (parties first), which is its own feature; this intent only
  says merges are events references can react to.
- Moving a module to its own cluster.

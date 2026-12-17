# Intent: civil-os as a platform of modules, shared by offices and federated between instances

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-11 |
| **Status** | Draft, from a brainstorm on combining government operations in one platform. Accepted when merged. Later domain specs (parking first) build on it. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Related** | [`../users/intent.md`](../users/intent.md), [`../payments/intent.md`](../payments/intent.md), [`../scim/intent.md`](../scim/intent.md), [`../multiple-issuers/spec.md`](../multiple-issuers/spec.md), [`../opa-authorization-v2/intent.md`](../opa-authorization-v2/intent.md), [`../live-updates/intent.md`](../live-updates/intent.md), [`../roll-exports/intent.md`](../roll-exports/intent.md) |

## Problem

civil-os was built for property assessment, but it's meant to be a general platform for
local government. Parking is the first new domain, and others will follow: the clerk's
recordings, permits, service requests. Putting different government operations into
one source of truth is most of civil-os's value: one address and parcel authority,
one identity, one way to pay, one audit trail. It also raises problems that the
current design doesn't address.

**Who owns the data is a legal question.**

- Offices such as the assessor or property appraiser, the clerk and the tax collector
  are often separately elected, with their own budgets and their own legal duty to
  keep their records. They won't accept a shared administrator, or another office,
  having power over their records.
- civil-os has one admin group (`civil-os-admins`) and one policy for everything.
- Statute often names the official record (the recordings index, the certified roll).
  civil-os must meet each office's requirements for the records it holds.

**Records laws differ by record.**

- Retention schedules differ by kind of record: deeds are kept forever, parking
  sessions perhaps a few years. Backups of the whole cluster keep data past its
  destruction date.
- Public-records status differs: assessment data is mostly public, recordings need
  redaction, and plate and location history is often confidential.
- Address confidentiality programs hide protected people's addresses. A shared
  `parties` or `addresses` record must carry that protection into every domain.

**Linking across domains is both the benefit and the risk.**

- Joining a person's parking history to their property ownership builds a profile that
  no single office was ever allowed to build.
- A restriction on one source spreads to every domain that can read it. Motor vehicle
  records under the Driver's Privacy Protection Act are one example.
- A wrong merge of shared party records damages every office's records at once.

**Compliance rules stack up.** PCI DSS, CJIS, HIPAA, IRS Publication 1075 and state
privacy laws apply to whatever holds the data they cover. The strictest one tends to
cover everything around it.

**Operations are coupled.**

- Parking runs round the clock for the public. Assessment comes in seasonal batches.
  Recording has statutory hours.
- Everything shares one gateway, one database-reader and database-writer, and one
  Postgres. A roll certification load slows parkers' payments, and a gateway that
  won't start blocks every office.
- Point-in-time restore covers the whole cluster. Restoring one domain after an
  incident rolls back every other domain, including recordings, whose order has
  legal weight.
- There's one Go module, one release train and one public API version. One office's
  change freeze blocks another office's fixes, and one domain's breaking change
  bumps every client's version.

**The current design assumes one domain.**

- The `core` schema holds assessment data.
- Nothing marks which domain a table belongs to, or stops one domain's code from
  writing another's tables.
- "Voiding a referenced record is rejected" would let one office block another's
  correction.
- Each domain means something different by legal time: assessment periods for
  assessment, recording instants for the clerk, real time for parking.

**Not every jurisdiction wants every domain.** A city may want parking but not
assessment. A county may want assessment and recordings but run parking on another
system. Today an instance runs everything civil-os has.

**One instance can't be the whole picture.** Offices in one jurisdiction may each run
their own instance, by choice or because of compliance. They still need each other's
data: the assessor needs the clerk's recorded transfers. Higher levels of government
aggregate their child jurisdictions' data: a state collects counties' rolls for
equalization, or a county builds one parcel layer from its cities' data. Each of these
is a custom export today, if it exists at all.

## Proposed outcome

### 1. Modules and a shared core

- civil-os is a **shared core** plus **domain modules**.
  - **The core** is what every module may depend on. **Which tables belong in it is
    an open question** (see [Questions](#questions-for-the-specs)). Candidates are
    identity and users, addresses, parcels, parties, payments, object storage, jobs
    and audit, but some of these may turn out to be modules of their own.
  - **Modules** are the domains: assessment, parking, recordings and later ones.
- **Each module owns its data:** its own Postgres schema, its own policy package and
  its own public API packages.
- **Modules share the services.** The gateway, the database-reader and the
  database-writer serve every enabled module, with one database role each, as today.
  A module is a set of packages inside those services, not a service of its own.
  A separate service or role is added only where there's a real boundary to enforce
  (a module moved to its own cluster), not by default.
- **Only a table's module writes it.** Other modules use the owning module's code to
  read it, not their own SQL against its tables. Tests or lint check this, not
  database grants.
- **Foreign keys stay inside one schema.** A reference that leaves its schema, to
  another module or to the core, is a public_id without a foreign key. A module moved
  to its own cluster is in a different database from the core, and Postgres has no
  foreign keys across databases. The core differs from a module only in being always
  on, so a module never has to handle the core being disabled. Voiding a record that
  other schemas refer to follows a rule for references across schemas, not "reject"
  ([`../cross-module-references/intent.md`](../cross-module-references/intent.md)).
- **Each module says what its legal time means**, within the bitemporal write pattern.
- **What isn't core moves out of `core`** into its module's schema, assessment's
  tables first, leaving `core` to hold only the shared core, once its contents are
  decided.

### 2. Enabling and disabling modules per instance

- **An instance lists the modules it runs**, in deploy-time config (e.g.
  `CIVIL_OS_MODULES=assessment,parking`). The core is always on.
- **Modules declare their dependencies** (parking needs users and payments). Startup
  stops if an enabled module needs one that isn't enabled.
- **A disabled module isn't served.** Its RPCs aren't registered in the gateway, so
  calls to them fail as unknown, and its tile sources and jobs don't run. Its policy
  package isn't loaded.
- **Apps can find out which modules are on.** `InstanceService.GetInstanceMetadata`
  lists the enabled modules and their versions, so apps hide features an instance
  doesn't have.
- **Turning a module off keeps its data.** Turning it back on serves the same data.
  Deleting a module's data is a separate, deliberate step.

### 3. Offices own their modules' data

- **Offices are part of authorization.** An instance names its offices and which
  modules or records each one owns. Each office has its own administrators and its
  own policy rules, and sees its own audit trail. The single `civil-os-admins` group
  becomes per-office admin groups, plus a platform administrator who runs the
  instance but doesn't hold office data rights.
- **Data is labelled.** Every table, and fields where needed, carries:
  - a records classification (public, confidential, exempt);
  - a retention schedule;
  - any regulation that applies to it.

  Public-records requests, destruction and redaction then follow the labels, not each
  module's own code.
- **Protected people stay protected.** Address confidentiality and similar flags live
  in the core, and every module's reads honour them.

### 4. Modules are isolated in operation

- Jobs are queued and prioritized per module
  ([`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md)), so one module's long jobs
  can't starve another's.
- A module's schema can move to its own Postgres cluster later, through config, so it
  can be restored, scaled or moved on its own.
- Each module's public API version moves on its own, so one module's breaking change
  doesn't break other modules' clients.
- Domains under regulations that civil-os can't meet as a whole (CJIS, HIPAA, IRS
  Publication 1075) run as separate instances, which federate with others (below).

### 5. Instance federation

Two kinds of federation, both built on the same pieces.

**Peers: offices and agencies in the same jurisdiction** run separate instances and
share data:

- One instance can read another's records, as its data-sharing terms allow. For
  example, an assessor's instance reads the clerk's instance's recorded transfers.
- References to a record in another instance use a **federated ID**: the other
  instance's ID plus the record's `public_id`. The instance's ID is likely its domain
  name (e.g. `records.example.gov`), which is already globally unique, owned by the
  government that runs the instance, and where its metadata and API are found.
- Changes can be followed as a feed ([`../live-updates/intent.md`](../live-updates/intent.md)),
  so a peer keeps an up-to-date copy or reacts to changes, instead of polling.

**Hierarchy: higher levels of government aggregate their children's data.** A state
collects its counties', or a county its cities':

- A parent instance pulls snapshots or feeds of chosen data from its children, for
  example certified rolls ([`../roll-exports/intent.md`](../roll-exports/intent.md))
  or parcels with geometry.
- The parent keeps where each record came from (which instance, and which version or
  certification).
- The parent's copies are read-only. Corrections go back to the child that owns the
  record.

**Shared pieces:**

- **Instance identity.** Every instance has a stable, globally unique ID, likely its
  domain name, and publishes metadata at that domain describing itself, its modules
  and what it shares.
- **Trust between instances.** An instance calls another as a machine client, with a
  token from an issuer the other trusts ([`../multiple-issuers/spec.md`](../multiple-issuers/spec.md)).
  Peers are configured statically, as issuers are.
- **The source instance decides what leaves.** Its policy chooses which modules,
  records and fields each peer or parent may read. Classification and confidentiality
  labels travel with the data, and the receiver must honour them.
- **Versioned contracts.** Federation uses the public API and documented export
  formats, so instances on different civil-os versions can still exchange data within
  a supported version window.

## Questions for the spec(s)

This intent is likely to split into several specs: modules and the core, module
enabling, offices in authorization, data labelling and retention, and federation. The
questions below are grouped the same way.

**Modules and the core**

- **What's in the core.** Open. Which of identity and users, addresses, parcels,
  parties, payments, object storage, jobs and audit are core, and which are modules?
  For example, are parcels and parties core, or part of assessment, with other modules
  depending on assessment? Is payments a module that only some instances enable? The
  answer decides what every instance must run and what every module may depend
  on.
- **Enforcing module boundaries in code:** a Go package layout per module, and a
  test or lint that fails when one module's SQL names another module's schema.
- **When a module needs its own service or role.** Moving a module's schema to its
  own cluster needs its own connection, at least. Is anything else (a confidential
  module, very different load) a reason to split it out?
- **Migrations per module.** Atlas generates one migration history today. Does each
  module get its own, so a disabled module's schema can be left out entirely?
- **Moving assessment out of `core`:** a large rename for every query, the migrations
  and the history triggers, and its foreign keys to core records become public_ids
  with the cross-module checks. When, and in how many steps?
- **References between schemas:** what happens to them when the record they point to
  is voided? Kept as a dangling reference or flagged, but never refused, core records
  included.

**Enabling modules**

- **Config or database:** is the module list only deploy-time config, or also
  recorded in the database so a module turned off and on again is detected?
- **Public API packaging:** one npm package and Go module for every module, or one per
  module, so a parking app doesn't ship the assessment API?
- **Disabled-module calls:** `Unimplemented` or `NotFound`, and does
  `GetInstanceMetadata` list modules that exist but are off?

**Offices**

- **Where offices are defined:** config, or records an administrator manages? How
  does a record that two offices care about (a parcel) get an owner?
- **The platform administrator:** what may they do without being an office
  administrator (restarts and upgrades, but no reading of confidential records)?
- **Labels:** in the schema (table comments or a catalog table), or in code? Who
  maintains retention schedules, which differ by state?

**Federation**

- **Pull or push**, or both? Does a parent pull from children, or do children publish?
- **Live or snapshots:** a change feed for peers, and certified snapshots for
  parents? Who stores the copies, and how much of a child's schema does a parent
  need?
- **Domain names as instance IDs.** Which name: the gateway's public host, or a name
  set aside for identity? How is a federated ID written (e.g.
  `records.example.gov/<public_id>`, or with the module in it)? What happens when an
  instance's domain changes: does it keep answering at the old name, or do peers
  update stored references? Are government codes (FIPS or GNIS) recorded alongside,
  so a parent can tell which jurisdiction an instance serves?
- **Data-sharing terms:** are agreements recorded in civil-os (which peer may read what,
  why, and until when), or only enforced by policy?
- **Records law:** is a parent's copy a public record of the parent? Does the child's
  retention schedule bind the copy?
- **Different versions:** how long must an instance support older peers' formats?
- **Normalizing across children:** counties code land use, quality and condition
  differently. Does the parent map codes, or does federation only carry each child's
  own codes?
- **Federated writes:** is a peer ever allowed to write, for example the clerk's
  instance creating a party in the assessor's, or is federation read-only?

## Out of scope

- Any one module's design (parking, recordings, permits). Each gets its own spec.
- Running regulated domains (CJIS, HIPAA) in civil-os.
- Cross-jurisdiction identity: a person keeps separate users per instance.
- Deployment and infrastructure: the Helm chart, clusters and networking between
  instances.

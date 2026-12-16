# Intent: which services host which modules, chosen per deployment

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Builds on [`../platform-architecture/intent.md`](../platform-architecture/intent.md) and doesn't amend it. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Related** | [`../archive/object-storage/intent.md`](../archive/object-storage/intent.md), [`../archive/batch-jobs/intent.md`](../archive/batch-jobs/intent.md) |

## Problem

The platform architecture intent makes civil-os a shared core plus domain
modules, each with its own schema, policy package and independently
versioned public API. It also says modules **share the services**: the
gateway, database-reader and database-writer serve every enabled module,
and a separate service is added "only where there's a real boundary to
enforce".

A module's public API and the process that serves it are separate choices.
One process can serve many independently versioned API packages, and one
API can be served by several processes, as `ParcelsService` already is
(reads from the reader, writes from the writer). So independent public APIs
don't require separate services. But several of the platform intent's own
problems come from processes being shared, and independent APIs alone don't
fix them:

- **Operations are coupled.** A roll certification load in the writer slows
  parking payments in the same writer. A bad deploy, crash or memory leak in
  one module's code takes down every module in that process.
- **One release train.** Separate API versions still ship in one reader and
  one writer binary, so one office's change freeze blocks another office's
  fixes.
- **Ownership is enforced by lint, not by the database.** With one writer
  role for every module, "only a table's module writes it" rests on tests.
  A role per module would let grants enforce it. The same goes for bucket
  credentials under the object storage spec.
- **Offices want separation.** An elected office that won't share an
  administrator may not accept its records being written by a process that
  another office's code also runs in.

Splitting every module into its own services by default has costs too:

- more pods and memory, in a stack where the gateway has already run out of
  memory at its limit;
- more chart configuration in every deployment;
- reads of core records (parcels, addresses, parties) become network calls
  instead of in-process calls.

Small jurisdictions with a module or two shouldn't pay those costs.

Today the gateway has one `CIVIL_OS_GATEWAY_READER_HOST` and one
`CIVIL_OS_GATEWAY_WRITER_HOST`, and sends every mesh service to one of the
two. Each service has one set of database credentials.

## Proposed outcome

1. **Grouping is a deployment choice, not a code change.** Any backend
   binary (reader, writer, and later the job service) can host any set of
   enabled modules, chosen in its config. The core is hosted with whichever
   modules need it in-process (the spec decides how).
2. **The default stays shared.** With no grouping config, one reader and
   one writer host every enabled module, as the platform intent describes.
   Small deployments run exactly what they run today.
3. **Isolation when wanted.** A deployment can run a module, or a group of
   modules, in its own reader and writer deployments, for example
   `writer-assessment` and `writer-parking`, each with:
   - its own database role, whose grants cover only that module's schema and
     the core it reads;
   - its own bucket credentials, for only its own purposes;
   - its own scaling, resources and rollout.
4. **The gateway stays the single entry point.** It routes each module's
   mesh services to the deployment that hosts them, from config. Clients see
   one host and the same public API whatever the grouping.
5. **One Go module and one image per service, as today.** Grouping changes
   what a process starts, not what's built. Separate release trains per
   module are a later, larger step (see open questions).

## Constraints

- **No public API change.** Grouping is invisible to clients: the same
  packages, RPCs, versions and host. That's also why this can wait until a
  deployment needs it: adding it later breaks nothing.
- **The platform intent stands.** Modules own their schemas, policies and
  public APIs, whether or not they share a process. This intent only makes
  "share the services" the default rather than the rule.
- **The mesh naming rule and `TestMeshServiceNames` keep working.** A
  module's mesh services keep their names wherever they're hosted.
- **The same binary must start the same way in compose** with no grouping
  config, so local development doesn't need one container per module.
- **Deployment repos aren't edited from here.** The chart changes that let a
  deployment run several readers and writers follow in the chart repo.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- With no grouping config, the stack runs one reader and one writer serving
  every enabled module, and nothing about deployment changes.
- With grouping config, the e2e stack runs two writers each hosting one
  module, and the gateway sends each module's writes to the right one.
- A writer hosting one module, with a role granted only that module's
  schema, can't write another module's tables: the database refuses it.
- A writer for one module can be stopped while the other module's writes
  keep working.
- `buf breaking` reports no change to the public API.

## Open questions (carry into spec)

- **Gateway config shape.** A host per module per access
  (`CIVIL_OS_GATEWAY_<MODULE>_WRITER_HOST`), a routing table in one setting,
  or service discovery? Unset falls back to the shared host.
- **The core's place.** Does every backend host the core in-process, does
  the core get its own deployment that modules call, or does it depend on
  what's read? Writes to core records (addresses, parcels) need one owner.
- **Cross-module reads.** The platform intent says modules read each other
  through the owning module's code. In-process that's a function call; across
  deployments it's a mesh call. Is it the same interface either way?
- **Jobs.** Does the job service group the same way, so one module's jobs run
  in their own deployment? The batch jobs intent already queues jobs per
  module.
- **Release trains.** Is grouping enough to let offices release on their
  own schedule, or does that need a module per image (and a Go module per
  domain)? That's a bigger change, and may be its own intent.
- **Policy.** Does each deployment load only its modules' policy packages,
  or does the gateway keep enforcing all of them?
- **Health and readiness.** If one module's writer is down, the gateway
  answers that module's writes with `UNAVAILABLE`, as it does with no writer
  today. Does any status or metadata read report which modules are up?

## Out of scope

- Moving a module's schema to its own Postgres cluster, which the platform
  intent covers.
- Federation between instances.
- Separate Go modules, images or repositories per domain module.

# civil-os: notes for coding agents

A parcel-data platform as one Go module: gateway → database-reader /
database-writer / job-runner / tile-server (Martin) → PostGIS. See `docs/architecture.md`.
This repo is **public**.

## Commands

```sh
mise run generate          # regenerate api/gen, internal/gen, sdk/js/gen from api/proto
mise run check             # go build, go vet, buf lint, unit + handler tests
mise run test:integration  # testcontainers PostGIS: reader, writer, migrations (needs Docker)
mise run up                # build + start the compose stack on synthetic data
mise run test:e2e          # starts/rebuilds the stack, then runs the smoke tests
TOKEN=$(mise run token)    # bearer token for the local test user
mise run down              # stop the stack and delete its database
mise run db:diff           # Atlas, local only: the owner runs it, never an agent (see below)
mise run db:validate       # Atlas, local only: the owner runs it, never an agent (see below)
```

CI also runs these, so run them before you push:
- `buf format --diff --exit-code` (in `api/`);
- a generated-code freshness check: `git diff --exit-code api/gen/go internal/gen/go` after `generate`;
- `buf breaking` on the public module.

PRs that only change `docs/` or `*.md` files skip CI's Go, protos, SDK and e2e
jobs (`scripts/changed-code.sh`). If a docs change affects anything a build or
test reads, run `mise run check` yourself.

## Layout

| Path | What |
|---|---|
| `api/proto/public` | Public API, versioned and released as `public-api-vX.Y.Z` + npm. Breaking changes need `!` in the PR title. |
| `api/proto/mesh` | Gateway ↔ backend API, internal, no compatibility promise |
| `api/gen/go`, `internal/gen/go` | **Generated, committed. Never edit by hand.** |
| `services/<svc>` | One `package main` per service, plus a `dockerfile` built from the repo root |
| `database/schema`, `database/migrations` | Atlas HCL schema; generated plain-SQL migrations + `atlas.sum` |
| `database/fixtures/synthetic.sql`, `internal/testutil` | Synthetic data and fixed IDs shared by tests and compose |
| `compose.yaml`, `dev/` | Local stack with throwaway credentials |
| `docs/<feature>/{intent,spec,plan}.md` | Design docs: a spec must be merged before its plan. A spec usually follows a merged intent, but can start without one when the owner wants work to begin immediately; its header then says so. When a feature's last planned PR merges, its folder moves to `docs/archive/<feature>/` |

## Rules

- **No customer or jurisdiction data, ever:** no real place names, hostnames,
  deployment codes, IDs or configs, in code, fixtures, docs or commit messages.
  Use the synthetic fixtures. CI greps the tree against a secret denylist.
- **Conventional commits.** PRs are squash-merged and the PR title becomes the
  commit that release-please reads. Use `feat:`, `fix:`, `docs:`, `test:`,
  `ci:`, `build:`, `refactor:` and `chore:`, with `!` for breaking changes.
  Only `feat`, `fix` and other user-facing types trigger a release.
- **Mesh naming:** a mesh service is the public service's domain plus
  `ReadService` (served by the reader), `WriteService` (served by the
  writer) or `JobService` (served by job-runner): `ParcelsService` →
  `ParcelsReadService`, `ParcelsWriteService`; `OperationsService` →
  `OperationsReadService`, `OperationsJobService`.
  New public services take a plural domain name unless the noun has none
  (`ZoningService`). `TestMeshServiceNames` in the gateway enforces it.
- **RPC placement:** an RPC lives on the service of the records it returns,
  whatever it looks them up by. A link record belongs to the side the request
  doesn't name. See `docs/archive/reverse-lookups-by-returned-type/spec.md`.
  The exception: an RPC that starts a job lives on the domain's service and
  returns an `Operation`, which is a handle, not a record
  (`docs/archive/batch-jobs/spec.md`).
- **Writes follow the pattern in `docs/archive/address-writes/spec.md`:** no `Update`
  verbs, a field mask, legal bounds and an etag on the read message, and a
  response message per RPC that holds it.
- **A proto change and its handlers are one commit.** Every commit must
  build, and adding or removing an RPC breaks every service that serves it
  (the gateway's `TestPublicRPCs` also needs a handler for each public RPC).
  So a plan never makes a `.proto` change a step or commit of its own: the
  commit that changes a proto also regenerates the code and changes the
  reader, writer and gateway handlers, with real code rather than stubs, and
  their tests.
- **Config:** env vars are `CIVIL_OS_<SERVICE>_<SETTING>`. Services refuse to
  start if a pre-rename `CIVIL_*` variable is set. Update the table in
  `docs/architecture.md` when you add one.
- **Never push to `main`.** Work on a branch and open a PR. The owner merges.
- **No Atlas in CI or compose.** It's licensed for local use only.
- **Agents never run Atlas**, even when it's logged in. Agents never run
  `db:diff`, `db:validate` or any `atlas` command, and never write files in
  `database/migrations`. Change the HCL, let the owner review it, and ask
  them to run the commands. Follow the `atlas-migrations` skill
  (`.claude/skills/atlas-migrations/SKILL.md`).
- **Don't touch the deployment repos** (Helm chart, gitops, jurisdiction repos)
  from here.

## Known mistakes

- Editing generated code. Change the `.proto` and run `mise run generate`.
- Assuming a parcel has geometry. It may not, and reads return it with no
  `feature_id` (`docs/archive/parcel-writes/spec.md`).
- Assuming a party has a mailing address. It may not, and reads return it
  with none (`docs/archive/party-writes/spec.md`).
- Forgetting that current reads hide voided parcels (`NOT p.is_voided`). Every
  new query needs that filter too.
- Assuming the tile server only serves `get_parcel_tiles`. Martin publishes
  every geometry table (`docs/tile-source-allowlist/intent.md`).
- `mise` refuses to run tasks in an untrusted checkout. Run `mise trust`, or set
  `MISE_TRUSTED_CONFIG_PATHS` the way CI does.
- release-please `extra-files` paths are relative to the package unless they
  start with `/`.
- protobuf-es output needs `import_extension=js` for Node ESM. It's already set
  in `api/buf.gen.public.yaml`.
- Treating a US territory as having one form. `PR`, `GU`, `VI`, `AS` and `MP`
  are both countries and US administrative areas, and addresses are stored as
  written: country `PR`, or country `US` with area `PR`. Anything that selects,
  groups or validates addresses in a territory must handle both
  (`docs/archive/countries-and-administrative-areas/spec.md`).
- Writing a `SECURITY DEFINER` function with an unqualified name in it. It
  runs with the caller's `search_path`, so a caller can substitute their own
  `now()` or `=` and have it run as the owner. Qualify every function, type
  and operator (`pg_catalog.now()`, `OPERATOR(pg_catalog.=)`), as the history
  trigger functions do. Atlas's HCL can't pin a function's `search_path`.
  `TestDefinerFunctions` probes them (`docs/history-function-hardening/spec.md`).
- Adding a bind mount to `compose.yaml` without `z`, or dropping it as
  unexplained. SELinux hosts need it (`docs/archive/compose-selinux-relabel/spec.md`).
  Never use it on a path outside the repo.

# GitHub and npm setup

These are the one-time settings the repository needs, outside the code, for CI
and releases to work. Only a repository or organization admin can make them.

## 1. Merge settings and branch rules

In **Settings → General → Pull Requests**:
- [ ] Allow **squash merging** only, with the default commit message set to
  **"Pull request title"**. release-please reads the squashed title as a
  conventional commit.
- [ ] Turn off merge commits and rebase merging.

In **Settings → Rules → Rulesets**, add one ruleset for `main`:
- [ ] Require a pull request, with at least one approval, before merging.
- [ ] Allowed merge method: squash.
- [ ] Block force pushes and deletions.
- [ ] Require these status checks to pass. They appear in the list once they've
  run at least once:
  - `Go build, vet, unit and integration tests`
  - `Protos and generated code`
  - `Public API breaking changes`
  - `JS SDK packs and imports`
  - `E2E (docker compose)`
  - `No customer-specific data`
  - `conventional-title`

  Two notes on these checks:
  - On PRs that only change `docs/` or `*.md` files, the Go, protos, SDK and
    e2e jobs are skipped by an `if:` condition, which counts as passing. They
    depend on the `Detect docs-only changes` job, which is deliberately **not**
    required: if it fails, the code jobs run anyway.
  - `Public API breaking changes` skips `buf breaking` itself when no public
    API file changed, and still reports, so it's safe to require. It compares
    each PR against the PR's base, so it only fails for a break the PR makes
    itself, and release-please PRs are also checked against the last
    `public-api-v*` tag
    ([`archive/breaking-check-baseline/spec.md`](archive/breaking-check-baseline/spec.md)).
    It isn't in the live ruleset yet: the owner adds it once it has run green
    on a few PRs.
- [ ] Bypass list: repository admins only, if anyone. The release-please App
  doesn't need to bypass, because its release PRs are merged like any other.

> **History import (done once, in PR #1).** The pre-monorepo histories were
> brought in with merge commits, and PR #1 was merged with "Create a merge
> commit". A squash would have flattened that history. If a source repo is ever
> re-imported, turn merge commits on for that one PR, then off again.

## 2. Repository secrets

In **Settings → Secrets and variables → Actions → Repository secrets**:

| Secret | Used by | Value |
|---|---|---|
| `CUSTOMER_DENYLIST` | `ci.yml` | Newline-separated terms that must never appear in the repo: jurisdiction names, deployment codes, hostnames. Matched case-insensitively as fixed strings. CI prints only file names, never the matching terms. |
| `BUF_TOKEN` *(optional)* | `ci.yml`, `public-api-release.yml` | A buf.build token, if remote-plugin rate limits become a problem |

The release-please App's credentials are set once for the organization, not
here (step 3).

Workflows triggered from forks don't receive secrets. The denylist check skips
with a warning in that case, and those PRs need a maintainer's review.

## 3. release-please GitHub App

Tags created with the default `GITHUB_TOKEN` don't trigger other workflows. A
GitHub App token makes the release tags start the image, migration and npm
workflows.

- [ ] Create a GitHub App under the `civil-labs` organization, with no webhook
  and these repository permissions:

  | Permission | Access |
  |---|---|
  | Contents | Read and write |
  | Pull requests | Read and write |
  | Issues | Read and write (for release labels) |
  | Metadata | Read (set automatically) |

- [ ] Install it on `civil-os` and the other repositories that release with it
  (`opencama-record-keeper`).
- [ ] In **Organization → Settings → Secrets and variables → Actions**, save
  its App ID as the **variable** `RELEASE_PLEASE_APP_ID` and a private key
  (`.pem` contents) as the **secret** `RELEASE_PLEASE_PRIVATE_KEY`, both
  available to the repositories that release with it. `release-please.yml`
  reads them as `vars.RELEASE_PLEASE_APP_ID` and
  `secrets.RELEASE_PLEASE_PRIVATE_KEY`.

## 4. GitHub Container Registry

The first push from `images.yml` creates the packages
`ghcr.io/civil-labs/civil-os/{gateway,database-reader,database-writer,tile-server}`.
The first run of `migrations-release.yml` creates
`ghcr.io/civil-labs/civil-os/db-migrations`, the migrations ConfigMap as an OCI
artifact. Deployments pull it anonymously, so it must be public too.

For each package, in **Organization → Packages → *package* → Package settings**:
- [ ] Set **visibility** to public.
- [ ] Under **Manage Actions access**, make sure `civil-os` has **Write** access.
- [ ] Link the package to the `civil-os` repository, if GitHub didn't already.

## 5. npm

The `public-api-release.yml` workflow publishes `@civil-labs/civil-os-api` with
[trusted publishing](https://docs.npmjs.com/trusted-publishers), so there's no
long-lived npm token.

- [ ] Create the **`civil-labs`** organization on npmjs.com (the free plan
  covers public packages).
- [ ] Turn on two-factor authentication for your npm account. npm requires it
  to publish.
- [ ] Publish a placeholder once, because npm only shows trusted-publisher
  settings for a package that exists. Use version `0.0.0`, so it doesn't
  collide with a real release:

  ```sh
  mise run generate
  cd sdk/js
  npm login
  npm pkg set version=0.0.0
  npm publish --access public --provenance=false
  git checkout package.json
  npm deprecate @civil-labs/civil-os-api@0.0.0 "Placeholder; use 0.1.0 or later"
  ```

- [ ] In **@civil-labs/civil-os-api → Settings → Trusted Publisher**, add
  **GitHub Actions** with:
  - organization `civil-labs`;
  - repository `civil-os`;
  - workflow filename `public-api-release.yml`;
  - no environment;
  - allowed action **npm publish** only.
- [ ] Under **Publishing access**, choose **"Require two-factor authentication
  and disallow tokens"**.

If you'd rather use a token, add an `NPM_TOKEN` repository secret instead. The
workflow passes it to npm when it's set.

## 6. After the first releases

- [ ] The first release PRs propose `v0.2.0` for the app and
  `public-api-v0.1.0` for the public API.
- [ ] The `v*` tag promotes the `main` images of the tagged commit to
  `:vX.Y.Z` (see [§7](#7-release-images-missing) if it fails), attaches
  `migrations-configmap.yaml` to the release, and pushes
  `ghcr.io/civil-labs/civil-os/db-migrations:vX.Y.Z`.
- [ ] For a release tagged before the OCI artifact existed, run **Actions →
  Migrations ConfigMap → Run workflow** with that tag (for example `v0.3.0`).
  The same run republishes a tag whose publish failed.
- [ ] The `public-api-v*` tag publishes to npm and attaches `openapi.yaml`.
- [ ] Clusters switch to the new image names and `CIVIL_OS_*` variables
  together, using the table in [architecture.md](architecture.md#configuration).
  That rollout happens outside this repository.
- [ ] Once clusters run civil-os images, archive the pre-monorepo repositories
  (the old service, schema and API repos), each with a README pointing here.

## 7. Release images missing

A `v*` tag doesn't build images: the Images run's `promote` jobs add the tag to
the `:sha-<short>` images that the `main` run built for the same commit
([`archive/image-promotion/spec.md`](archive/image-promotion/spec.md)). A `promote` job fails
when that image never appears, usually because the `main` Images run failed,
or when `:vX.Y.Z` already points at a different image (it never moves a
published tag).

To recover:
1. Re-run the failed `main` Images run for the tagged commit, and wait for it.
2. On the tag's Images run, choose **Re-run failed jobs**.

As a last resort, promote one service by hand, then check both tags have the
same digest:

```sh
docker buildx imagetools create \
  --tag ghcr.io/civil-labs/civil-os/<service>:vX.Y.Z \
  ghcr.io/civil-labs/civil-os/<service>:sha-<short>
docker buildx imagetools inspect ghcr.io/civil-labs/civil-os/<service>:vX.Y.Z --format '{{.Manifest.Digest}}'
docker buildx imagetools inspect ghcr.io/civil-labs/civil-os/<service>:sha-<short> --format '{{.Manifest.Digest}}'
```

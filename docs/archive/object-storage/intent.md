# Intent: object storage for civil-os

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-10 |
| **Status** | Draft, written with [`../../batch-jobs/intent.md`](../../batch-jobs/intent.md), [`../../valuation-certification/intent.md`](../../valuation-certification/intent.md) and [`../../modeling-runs/intent.md`](../../modeling-runs/intent.md). Accepted when merged. [`spec.md`](spec.md) changes outcomes 1 (buckets may be shared, with purposes kept apart by prefix) and 3 (a module, not a service, owns each purpose). |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

Two planned features need to store files too large to send through the API or
store as rows:

- **Certified rolls.** Roll Reviewer pushes a whole certified roll, hundreds of
  thousands of rows, as one file.
- **Modeling runs.** Each [openavmkit](https://github.com/larsiusprime/openavmkit)
  run produces wide parquet files: predictions and SHAP contributions. Other
  modelers and the defense grid app read them.

Later features will need files too (document attachments, exports). Today the
only use is the gateway reading instance metadata through `gocloud.dev/blob`
(`CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL`). Nothing sets out how a service gets a
bucket, who may write to it, or how clients upload and download.

Jurisdictions may run on AWS, Google Cloud, Azure or their own hardware, so the
answer can't depend on one cloud.

## Proposed outcome

One strategy that every feature needing files follows:

1. **One bucket per purpose.** Buckets are split by access, retention,
   versioning and object lock, not shared with prefixes. Within a bucket, prefixes
   group objects that share a policy.
2. **Configured by URL.** A service gets each bucket as a `gocloud.dev/blob` URL
   in `CIVIL_OS_<SERVICE>_<PURPOSE>_BUCKET_URL`: `s3://`, `gs://`, `azblob://`, or
   `s3://…?endpoint=…` for S3-compatible stores on a jurisdiction's own hardware.
   Service code is the same on every host.
3. **One owning service per bucket.** Only it holds write credentials. Other
   services and clients never get credentials.
4. **Postgres is the catalog and the source of truth.** Each object has a row
   with its key, checksum, size and owning record. Objects are immutable once
   recorded, and keys are based on IDs (e.g. `runs/<run public_id>/<artifact>`).
   A job, not a constraint, removes orphaned objects.
5. **Files don't pass through the gateway.** Clients upload and download with
   short-lived signed URLs, which the owning service issues through the API.
6. **Compose runs MinIO**, with a step that creates the buckets, so local
   development uses signed URLs and S3 semantics as the cloud does.
7. **Infrastructure code creates the buckets** and the workload identity for each
   cloud. This repo documents what a deployment must provide, per bucket.

## Questions for the spec

- **Signed URLs on each host.** AWS works with Pod Identity. GCS under Workload
  Identity needs `iam.serviceAccountTokenCreator` to sign. Azure needs a user
  delegation SAS. MinIO and other S3-compatible stores use access keys. The spec
  lists what each host must grant.
- **The signed-URL API.** A generic `CreateUploadUrl` / `CreateDownloadUrl` pair,
  or one RPC per feature (e.g. `CreateRollUploadUrl`)? Per-feature RPCs are easier
  to authorize.
- **URL lifetime** for uploads and downloads, and the largest upload allowed.
- **Checksums.** Does the client send a checksum to verify against on upload, or
  does the server compute one after?
- **Uploads never used** (a roll uploaded but never certified): how long they are
  kept, and what deletes them.
- **Encryption**: rely on the cloud's default, or require customer-managed keys?
- **CORS** for browser uploads from Roll Reviewer and other apps: per bucket,
  set by infrastructure code, using the same origins the gateway allows.
- **The naming convention** a deployment should follow for buckets, so it can be
  documented without naming a real deployment.

## Out of scope

- Creating buckets from civil-os. Infrastructure code owns that.
- Public buckets. Basemaps and tiles have their own setup.
- The batch service itself ([`../../batch-jobs/intent.md`](../../batch-jobs/intent.md)).

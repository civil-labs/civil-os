# Spec: object storage

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-12 |
| **Status** | Draft. Accepted when merged. |
| **Intent** | [`intent.md`](intent.md) |
| **Used by** | [`../../valuation-certification/intent.md`](../../valuation-certification/intent.md), [`../../modeling-runs/intent.md`](../../modeling-runs/intent.md), [`../batch-jobs/intent.md`](../batch-jobs/intent.md), [`../../roll-exports/intent.md`](../../roll-exports/intent.md) |

This spec sets out how civil-os stores files: how a deployment provides
buckets, how objects are laid out and catalogued, how clients upload and
download through signed URLs, and what each host must grant. It covers the
shared plumbing only. Each feature that stores files (certified rolls first)
adds its own RPCs and catalog table in its own spec, following this one. The
order of the work goes in `plan.md`, written after this spec is accepted.

## Problem

See the intent. In short: certified rolls and modeling runs need files too
large for the API or for rows, later features will need more, and nothing
says how a service gets a bucket, who may write to it, or how clients upload
and download. Deployments may run on any cloud or their own hardware.

Since the intent, [`../../platform-architecture/intent.md`](../../platform-architecture/intent.md)
has made civil-os a shared core plus domain **modules**. Modules own their
schemas and data, share the services, and may move to their own Postgres
cluster later. This spec follows that model, which changes two of the
intent's outcomes (below).

Today the only object read is the gateway's instance metadata, opened with
`gocloud.dev/blob` from `CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL`
(`services/gateway/instance.go`). Compose mounts it as a file.

## Decisions

| Question | Decision |
|---|---|
| Scope | **Shared plumbing.** The conventions, an internal Go package, a public message package, per-host requirements, and an S3-compatible store in compose. No feature RPCs and no catalog tables: each feature's spec adds its own. |
| Hosts at launch | **AWS S3, S3-compatible stores, and Azure Blob Storage.** Google Cloud Storage is designed for but not built or tested ([Out of scope](#out-of-scope)). |
| Buckets | **Bucket names are opaque, and buckets may be shared.** *Changes intent outcome 1.* Each purpose has its own bucket URL setting; a deployment may point any number of purposes, across modules, at the same bucket. civil-os keeps purposes apart by a reserved prefix layout ([Key layout](#key-layout)). |
| Bucket-wide settings | **Documented per purpose, not checked.** Versioning, object lock, CORS and the default encryption key apply to a whole bucket. A bucket shared by several purposes must meet the strictest of them. Services don't probe bucket settings at startup. No purpose needs versioning or object lock yet. |
| Ownership | **A module owns each purpose.** *Changes intent outcome 3.* Modules share services, so "one owning service" becomes "one owning module": the services that run a module's storage code get write credentials for its purposes, and nothing else does. Clients never get credentials. |
| Credential scope | **Prefix-scoped credentials are recommended, not required.** A deployment may grant one identity a whole bucket. |
| Catalog | **Per-module tables with a required shape.** Each feature keeps its objects' rows in its module's schema, with the columns in [Catalog rows](#catalog-rows). Modules register their purposes in code so later tooling (cleanup) can find them. There's no shared catalog table. |
| Signed-URL API | **Per-feature RPCs** (e.g. `CreateRollUploadUrl`), authorized by method in policy like every other RPC. The server chooses every key; a client never names one. They return shared messages from a new `civil.public.storage.v1` package. |
| URL lifetime | **15 minutes** for upload and download URLs. A feature may choose shorter. |
| Upload size | **One `PUT`, at most 5000 MiB**, the smaller of S3's single-`PUT` limit (5 GiB) and Azure's single `Put Blob` limit (5000 MiB). A feature may set a lower limit. No multipart yet ([Designed for multipart](#designed-for-multipart)). |
| Checksums | **The client declares a checksum and the size when it asks for an upload URL. The server decides which algorithms it accepts**, per purpose, and today every purpose accepts only SHA-256. Messages carry the algorithm with the value, so adding one later is an enum value and code, not a message change ([Checksums](#checksums)). On S3 the signed URL binds the checksum and size, so the store refuses a mismatched upload. On every host, the server streams the object and checks both before recording it. That check is the only one on Azure and on stores that ignore checksum headers. |
| Unused uploads | **Uploads land under `pending/`, which a lifecycle rule expires after 7 days.** Recording copies a verified upload to its permanent key and deletes the pending object. A cleanup job for orphans is added once the job service exists ([`../batch-jobs/intent.md`](../batch-jobs/intent.md)). |
| Encryption at rest | **Required, with host-managed keys as the default.** Customer-managed keys are a deployment's choice, with the extra grants listed per host. SSE-C (keys sent by the client) is never used. |
| CORS | **Set by infrastructure code, with the same origins the gateway allows**, for `PUT` and `GET` only. |
| Local store | **SeaweedFS** in compose and in integration tests, in place of the intent's MinIO, which no longer publishes community images or binaries. **Azurite** tests the Azure path. |
| Proof in the stack | **The gateway's instance metadata is served from SeaweedFS in compose**, so the stack exercises a real `s3://` bucket URL end to end. |

## Design

### Purposes and configuration

A **purpose** is one kind of object a module stores, with one policy: the
certified roll uploads of the assessment module, say, or a modeling run's
files. A purpose has:

- a **module** name and a **purpose** name, both lower-case
  `[a-z][a-z0-9-]*`, unique together across the instance;
- a **bucket URL** setting;
- a **maximum size** (at most 5000 MiB) and the **content types** it
  accepts;
- the **checksum algorithms** it accepts, in order of preference (SHA-256
  only, for every purpose so far);
- the **bucket-wide needs** it has (none, for every purpose so far).

Each service that runs a module's storage code reads the purpose's bucket
URL from `CIVIL_OS_<SERVICE>_<MODULE>_<PURPOSE>_BUCKET_URL`, in the
existing config naming. Names are upper-cased with `-` as `_`. For example
`CIVIL_OS_JOB_RUNNER_ASSESSMENT_ROLL_UPLOADS_BUCKET_URL`. The value is a
`gocloud.dev/blob` URL with no path:

| Host | URL |
|---|---|
| AWS S3 | `s3://<bucket>?region=<region>` |
| S3-compatible | `s3://<bucket>?endpoint=<url>&region=<region>&use_path_style=true` (plus whatever the store needs) |
| Azure Blob | `azblob://<container>`, with the storage account from `AZURE_STORAGE_ACCOUNT` |

The plan confirms the exact query parameters against the gocloud version in
`go.mod`. A purpose's setting is required when its module is enabled; a
service with a missing or unopenable bucket URL refuses to start, naming the
setting. Each new setting goes in the table in `docs/architecture.md`.

Purposes are declared in Go by the module that owns them, and registered
with the storage package at startup. The registry is how later tooling, such
as cleanup, finds every purpose, bucket and catalog table.

### Key layout

Every key civil-os writes is under a reserved, instance-wide layout, so
purposes never collide in a shared bucket, and a purpose can move to a bucket
of its own later by copying its prefix:

| Prefix | Holds |
|---|---|
| `pending/<module>/<purpose>/<upload_id>` | Uploads not yet recorded. `<upload_id>` is the catalog row's `public_id` ([Catalog rows](#catalog-rows)). |
| `<module>/<purpose>/<feature path>/<upload_id>[.<ext>]` | Recorded objects. The feature's spec defines the path, built from public IDs, and an optional extension; the package always ends the key with the upload ID (e.g. `assessment/rolls/<roll public_id>/<upload_id>.parquet`). |

- `pending` is reserved and can't be a module name. So is any name the
  layout may need later (`tmp`, `system`); the package refuses them.
- `pending/` comes first so one lifecycle rule per bucket covers every
  purpose. S3 lifecycle filters are literal prefixes, so
  `<module>/<purpose>/pending/` would need a rule per purpose.
- Recorded objects are **immutable**. A key is never written twice; a
  changed file is a new object under a new key.
- **Every permanent key names its upload**, so two uploads never share
  one, even when they're for the same record. A roll whose first upload
  was copied but then failed validation can be uploaded again, corrected,
  without colliding with the first copy. A feature finds its current
  object through its catalog row, never by guessing a key.
- A bucket may also hold objects that aren't civil-os's (the instance
  metadata file, for one). civil-os never lists, changes or deletes keys
  outside its own prefixes.

### The storage package

A new `internal/objectstore` package is the only code that talks to buckets
for these purposes. It wraps `gocloud.dev/blob` and gives modules:

- **Open** a purpose's bucket from its URL at startup.
- **Issue an upload**: validate the declared size, checksums and content
  type against the purpose, choose the checksum to use, insert a pending
  catalog row in the purpose's catalog table, inside the feature's
  transaction (the package runs that SQL against the required columns, and
  the feature fills any extra columns in the same transaction; amended by
  [`plan.md`](plan.md)), and return a signed `PUT` URL for the pending key.
- **Record an upload**: check the pending object's size and checksum by
  streaming it, copy it to its permanent key, delete the pending object, and
  mark the row recorded.
- **Issue a download**: return a signed `GET` URL for a recorded object.
- **Read and write directly** for server-side producers, such as an export
  job writing a file it then offers for download.

Host-specific behaviour (binding the checksum on S3, user delegation SAS on
Azure) stays inside the package, behind one interface, so features never
branch on the host. Where gocloud can't express something, the package uses
gocloud's `As` escape hatch to reach the native client, in that one place.

#### Uploading

1. The client calls the feature's RPC (e.g. `CreateRollUploadUrl`) with the
   file's size, its checksums and its content type. The feature authorizes
   the call, decides which record the upload is for, and calls the package.
2. The package refuses a size over the purpose's limit, a malformed
   checksum, or a content type the purpose doesn't accept
   (`INVALID_ARGUMENT`). It chooses the checksum to use
   ([Checksums](#checksums)), inserts a pending catalog row with it, and
   signs a `PUT` for `pending/<module>/<purpose>/<upload_id>`, valid for 15
   minutes.
   - **S3 and S3-compatible:** the signature covers `Content-Type` and
     `Content-Length` as signed headers, and the chosen algorithm's checksum
     (`X-Amz-Checksum-Sha256` today) in the URL's signed query string. S3
     refuses an upload whose length, type or checksum differs. The client
     sends only `Content-Type`; it doesn't send the checksum as a header
     (amended by [`plan.md`](plan.md), step 2.1).
   - **Azure:** a user delegation SAS with create and write permission on
     that one blob. It can't bind the size or checksum.
3. The response is an `UploadTarget` ([Public messages](#public-messages)):
   the upload ID, the expiry, and a `single` signed request with the URL, the
   method and the headers the client must send.
4. The client `PUT`s the file directly to the store.
5. The client calls the feature's RPC that uses the upload, naming the
   upload ID (e.g. `CertifyRoll`). The feature, or the job it starts, calls
   **record**.

#### Recording

Record is safe to run twice, and may run in a job that restarts:

1. Find the catalog row by its `public_id`, the upload ID. A row already recorded returns its
   permanent key and does nothing else.
2. Stat the pending object. Missing is `FAILED_PRECONDITION` ("upload not
   found"). A size different from the declared one is `FAILED_PRECONDITION`.
3. Stream the object and compute its checksum with the row's algorithm. A
   mismatch is `FAILED_PRECONDITION`, and the pending object is deleted so
   it can't be recorded later.
4. Copy it to the permanent key. The key names this upload, so an object
   already there can only be this upload's bytes, copied by an earlier
   attempt: one that crashed or rolled back between this step and step 5,
   or one racing this attempt (a client retry, a job claimed twice). If its
   size matches, go on without copying again; step 3 already verified the
   bytes, so the checksum isn't computed twice. A size that doesn't match
   can't happen and is `INTERNAL`.
5. Mark the row recorded, with the permanent key, in the feature's
   transaction.
6. Delete the pending object. If this fails, the lifecycle rule removes it.

Steps 3 and 4 are pinned to the object's ETag from step 2: the read and the
copy each fail if the object has changed since. On Azure the SAS can't bind
the bytes and stays valid for 15 minutes, so a client could otherwise upload
again between the check and the copy, and the permanent object would hold
bytes nobody checked. A changed object is `FAILED_PRECONDITION`, and record
may run again (amended by [`plan.md`](plan.md), step 2.6).

Step 3 reads the whole object, up to 5000 MiB. Features that record large
files do it in a job, not in a request.

If the feature's transaction rolls back after step 4 (its own validation
fails, say), the copy stays at its permanent key with no recorded row. It's
an orphan: nothing reads it, and the cleanup job deletes it once that job
exists ([Out of scope](#out-of-scope)). A retry of the same upload reuses it
(step 4); a new upload gets a key of its own.

#### Downloading

A feature's download RPC authorizes the call, finds a recorded row, and asks
the package for a `DownloadTarget`: a signed `GET` valid for 15 minutes. It
may set the file name the browser saves (`response-content-disposition` on
S3, `rscd` on Azure). The target carries the recorded checksum, so the
client can check what it downloaded. Pending objects are never
downloadable.

### Catalog rows

Each feature keeps its objects in a catalog table in its module's schema,
one row per upload. That way a module's file metadata moves, restores and is
labelled with its records, and records refer to their files with ordinary
foreign keys.

The catalog is always a table of its own, never the feature's record table.
One record can have several uploads (a roll whose first file failed
validation, then a corrected one), so the record points to the catalog row
it uses, and earlier attempts stay as their own rows.

The table follows the existing table conventions, named for its purpose
(e.g. `assessment.roll_uploads`, with `roll_upload_id`). It may have more
columns, but it has at least:

| Column | Type | Notes |
|---|---|---|
| `<table>_id` | `bigint`, identity (`GENERATED ALWAYS`), primary key | What records' foreign keys refer to. |
| `public_id` | `uuid`, unique, default `gen_random_uuid()` | The upload ID: the client's `upload_id`, and the last part of the object's keys. |
| `object_key` | `text`, unique, null until recorded | The permanent key. |
| `status` | `text`: `pending` or `recorded` | |
| `size_bytes` | `bigint`, `> 0` | Declared, then verified. |
| `checksum_algorithm` | `text`, e.g. `sha256` | The algorithm the server chose. No check constraint lists the algorithms, so adding one needs no migration; the package validates it. |
| `checksum` | `bytea` | Declared, then verified. Its length matches the algorithm (32 bytes for SHA-256). |
| `content_type` | `text` | |
| `created_at` | `timestamptz`, default `now()` | When the URL was issued. Cleanup finds stale pending rows by it. |
| `recorded_at` | `timestamptz`, null until recorded | When the upload was verified and copied. Set once and never changed, so it keeps its meaning even if a later rule allows updates to recorded rows. |
| `system_updated_at` | `timestamptz`, default `now()`, kept current by a touch trigger as on the lookup tables | When the row last changed. Today that's the recording, but unlike `recorded_at` it would move with any later update. |
| `trace_id` | `varchar(32)` | As every other table. |

- **No `legacy_id`, legal time or voiding.** Files aren't loaded from source
  systems and have no legal timeline.
- **No history twin.** A row changes once, from pending to recorded, and
  recorded rows are never updated. The lookup tables without history
  (countries, land uses) are the precedent. If a later rule ever allows
  updates to recorded rows, `recorded_at` still says when the file was
  recorded, and that rule's spec decides whether the table then needs
  history.
- **A check constraint ties the status to its columns**, as
  `chk_voided_logic` does elsewhere: a `pending` row has no `object_key` or
  `recorded_at`, and a `recorded` row has both.
- **The package inserts the row first**, with `RETURNING public_id`, and
  signs the URL for that ID. If signing fails, the row is a pending row that
  never gets an upload, which cleanup handles like any other.

Deleting a catalog row doesn't delete its object; the cleanup job, when it
exists, removes objects with no row.

### Public messages

A new `api/proto/public/civil/public/storage/v1/storage.proto` holds messages
only, no service, as `pagination` and `recordings` do:

```proto
// One HTTP request the client makes directly to the store.
message SignedRequest {
  string url = 1;
  string method = 2;                         // "PUT" or "GET"
  map<string, string> required_headers = 3;  // send exactly these
}

message UploadTarget {
  string upload_id = 1;                      // the catalog row's public_id; pass it to the feature's record RPC
  google.protobuf.Timestamp expires_at = 2;
  // How to upload. A client that finds no case it knows must fail with
  // an "unsupported upload method" error, never guess.
  oneof method {
    SignedRequest single = 3;                // one request with the whole file; the only method today
    // Reserved for later: MultipartUpload multipart = 4;
  }
}

message DownloadTarget {
  SignedRequest request = 1;                 // a GET; range requests work on it
  google.protobuf.Timestamp expires_at = 2;
  Checksum checksum = 3;                     // as recorded
}

enum ChecksumAlgorithm {
  CHECKSUM_ALGORITHM_UNSPECIFIED = 0;
  CHECKSUM_ALGORITHM_SHA256 = 1;             // the only one accepted today
}

message Checksum {
  ChecksumAlgorithm algorithm = 1;
  string value = 2;                          // lower-case hex
}

// Fields a feature's upload-URL request embeds.
message UploadRequestFields {
  int64 size_bytes = 1;                      // 1 to 5000 MiB, or the purpose's lower limit
  string content_type = 2;
  repeated Checksum checksums = 3;           // 1 to 4, distinct algorithms
}

// Detail on INVALID_ARGUMENT when no checksum in the request uses an
// algorithm the purpose accepts.
message UnsupportedChecksum {
  repeated ChecksumAlgorithm accepted = 1;   // in the purpose's order of preference
}
```

Clients follow `UploadTarget` without knowing the host: for `single`, send
its `method` to its `url` with its `required_headers` and the file as the
body. Field names and validation rules are settled in the plan.

**The upload method is a `oneof` from the start** so the server can hand out
other methods later without old clients misreading them. Moving fields into
a `oneof` after release fails `buf breaking` (`FIELD_SAME_ONEOF`), so the
shape is fixed now. Two rules go with it:

- **The server only answers with a method the client accepts.** Today every
  client accepts `single` and nothing else. When another method is added,
  `UploadRequestFields` gains a list of the methods the client accepts; an
  absent list means `single` only, which is what every older client
  effectively says, so the field is non-breaking. A file that needs a method
  the client hasn't accepted is `INVALID_ARGUMENT` with a detail naming the
  method it needs, as `UnsupportedChecksum` does for checksums.
- **A client that finds no case it knows fails clearly.** That covers a
  server bug or a client that sends the list wrongly; the README says so. The package is new messages only, so the
release is `feat:`.

### Checksums

The server, not the client, decides which checksum algorithms an upload may
use, so a future algorithm is a cheap change:

- **Each purpose lists the algorithms it accepts**, in order of
  preference. Today every purpose accepts only SHA-256.
- **A client sends one or more checksums** (`UploadRequestFields.checksums`),
  each with its algorithm. The server uses the purpose's most preferred
  algorithm among them, and ignores the rest.
- **A request with none it accepts is `INVALID_ARGUMENT`**, with an
  `UnsupportedChecksum` detail listing the accepted algorithms. A client
  computes one of them and asks again. There's no separate discovery call.
- **Moving a purpose to another algorithm doesn't strand clients.**
  Updated clients send both the old and the new checksum during the change,
  and the server can switch its preference whenever it's ready.
- **The store's check follows the choice.** The signed URL binds the
  chosen algorithm's checksum where the store can check it (on S3, in the
  signed query string, so the client sends no checksum header). An
  algorithm the store can't check is still checked by record.
- **Adding an algorithm** is an enum value (`feat:`), a hash in
  `internal/objectstore`, how each store binds it, and a purpose accepting
  it. No
  message changes and no migration: the catalog already stores the
  algorithm.

Why SHA-256 is the only one today:

- **Legal records need a cryptographic hash.** A certified roll is the
  official record, and exports go to other governments. SHA-256 makes
  tampering detectable, so a recorded hash can be cited in an appeal or an
  audit. A CRC only catches accidents. Purposes that hold legal records
  accept only cryptographic hashes, whatever else is added later.
- **Speed isn't the bottleneck.** Hashing 5000 MiB with SHA-256 takes
  seconds on current hardware, less than reading the object back.
- **Our clients can compute it.** Roll Reviewer and the modeling upload tool
  are ours.

The likely first addition is CRC64NVME, for multipart uploads
([Designed for multipart](#designed-for-multipart)): S3 can check a whole
multipart object against it, which it can't do with SHA-256. Such a purpose
would accept it alongside SHA-256, so it keeps a cryptographic hash.

**Browsers can't hash large files in one call.** `crypto.subtle.digest`
hashes a buffer held whole in memory, which a 5000 MiB file can't be. Browser
clients need a streaming hash (a WASM implementation such as `hash-wasm`,
fed the file in chunks). Any other algorithm has the same constraint, so it
isn't a reason to choose one.

### Host requirements

What a deployment provides for each bucket, by host. Infrastructure code
creates all of it; civil-os creates nothing.

| | AWS S3 | S3-compatible | Azure Blob |
|---|---|---|---|
| Identity | EKS Pod Identity (or IRSA) for each service that runs a module's storage code. | An access key and secret per service, in a Kubernetes secret, as `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. | AKS workload identity (a managed identity) per service. |
| Object grants | `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject` on `arn:…:<bucket>/pending/<module>/*` and `arn:…:<bucket>/<module>/*` for each module the service runs (or the whole bucket); `s3:ListBucket` on the bucket, so a missing key reads as not found rather than access denied. | The store's equivalent of the same. | `Storage Blob Data Contributor` on the container, optionally narrowed by an ABAC condition on the blob path to the module's prefixes. |
| Signing | The signature acts as the signing identity: no extra grant. | Signed with the access key. | `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey` on the account (in `Storage Blob Delegator`) for user delegation SAS. No account keys. |
| Pending expiry | Lifecycle rule: prefix `pending/`, expire after 7 days. | The store's lifecycle or TTL on `pending/`, if it has one. If not, the deployment clears it until the cleanup job exists. | Lifecycle management rule: `prefixMatch` `<container>/pending/`, delete 7 days after creation. |
| Unfinished multipart | Lifecycle rule: abort incomplete multipart uploads after 7 days (unused today; see [Designed for multipart](#designed-for-multipart)). | The equivalent, if supported. | None needed: uncommitted blocks are discarded after 7 days. |
| Encryption | On by default (SSE-S3). With SSE-KMS, the identity also needs `kms:GenerateDataKey` and `kms:Decrypt` on the key, since a signed URL acts as its signer. Block SSE-C. | The store's at-rest encryption, if it has one; the deployment decides. | On by default. A customer-managed key in Key Vault is set on the account and needs nothing from the service. |
| CORS | `PUT` and `GET` from the gateway's allowed origins. Allow header `Content-Type`. Expose `ETag`. (The checksum is in the signed URL, so clients send no `x-amz-checksum-*` header; allowing one does no harm.) | The same, where the store supports CORS. | `PUT` and `GET` from the gateway's allowed origins. Allow headers `Content-Type`, `x-ms-blob-type` and `x-ms-version`. Expose `ETag`. |
| Public access | Blocked. | Off. | Off. |

The gateway allows any origin today (`services/gateway/main.go`), so the
bucket rule is `*` until the gateway's origins become configurable. A signed
URL is the credential, so an open origin doesn't let anyone without one
upload. The rule is written down so that bucket CORS follows the gateway when
the gateway narrows.

Customer-managed keys could later be per office or per retention class, so an
office can destroy its files at their retention date by destroying the key,
which also covers copies in backups
([`../../platform-architecture/intent.md`](../../platform-architecture/intent.md)).
That's left to a later spec.

### Local stack

- **SeaweedFS** joins `compose.yaml` with its S3 gateway, in a single-node
  setup, at a pinned image digest. A one-shot init service creates a
  `civil-os-dev` bucket and uploads `dev/instance-metadata.json` to it.
- **The gateway reads its instance metadata from SeaweedFS**:
  `CIVIL_OS_GATEWAY_INSTANCE_METADATA_URL` becomes an `s3://` URL with the
  local endpoint, and the gateway gets throwaway access keys. The file bind
  mount goes. `GetInstanceMetadata`'s existing smoke test then proves that a
  service in the stack reaches a bucket by URL.
- Feature purposes later point their URLs at the same `civil-os-dev`
  bucket, as a shared-bucket deployment would.
- Signed URLs in compose name the SeaweedFS host as the services see it. The
  plan makes that host reachable from the browser and from the e2e runner
  too, as the gateway's host already is.

## Testing

### Unit tests (`internal/objectstore`)

- Purpose validation: names, reserved names (`pending`), duplicate module and
  purpose pairs, sizes over 5000 MiB.
- Key layout: pending and permanent keys for a purpose, every permanent key
  ending in its upload ID; a feature path that tries to leave its prefix
  (`..`, a leading `/`) is refused.
- Upload request validation: size bounds, checksum format per algorithm,
  content type.
- Checksum choice: the purpose's most preferred algorithm wins among several;
  none accepted is `INVALID_ARGUMENT` with an `UnsupportedChecksum` detail
  listing the accepted ones; duplicate algorithms and `UNSPECIFIED` are
  refused.
- Config: a missing bucket URL names the setting.

### Integration tests (testcontainers)

Run against **SeaweedFS** and **Azurite**, with the same cases on each:

- Issue an upload, `PUT` the file with a plain HTTP client using exactly the
  returned method and headers, and record it. The object is at its permanent
  key, the pending object is gone, and the row is recorded.
- A body whose checksum differs from the declared one: refused by the store
  where it binds the checksum, and by record on every host, which also
  deletes the pending object.
- A body of a different size: refused at upload or by record.
- An expired URL (issued with a short lifetime for the test) is refused.
- Record run twice, and record resumed after the copy but before the row
  update, both end recorded with one permanent object, copied once.
- A record whose feature transaction rolls back after the copy, followed by
  a second, different upload for the same record: the second records under
  its own key, and the first copy is left unrecorded.
- A download URL returns the recorded bytes; a pending object has none.
- Two purposes in the same bucket don't see each other's keys, and nothing
  outside civil-os's prefixes is touched.

Tests skip themselves without Docker, as the database integration tests do.

### e2e (local stack)

- The stack starts with SeaweedFS, and `GetInstanceMetadata` returns the
  metadata from the bucket.

### Manual check (owner, before wider rollout)

On an AWS deployment with Pod Identity, in two parts. Each runs on a
released version, deployed to one environment first. No other environment
gets that version, or a later one, until the part passes.

*Amended on 2026-12-28.* The check was one step, due before the release. But
the first feature, modeling datasets, has no client uploads, so nothing in it
can run the second part. And migrations are only published for release tags,
so a deployment can't run the check before the release.

1. **Service writes and downloads**, for the first release with a feature
   that stores files:
   - a service writes files, at least one large enough to go up in parts;
   - a download URL returns a file whose checksum matches, from the command
     line and from a browser page on an allowed origin;
   - the URL is refused once it expires;
   - the bucket has the rule that aborts unfinished multipart uploads.
2. **Client uploads**, for the first release with a feature that accepts
   them: issue an upload URL, upload from a browser page on an allowed
   origin, record it and download it. The bucket has the rule that expires
   `pending/`.

Together they prove the IAM grants and CORS, and confirm the lifecycle
rules, as the host table describes.

## Designed for multipart

Single `PUT`s cap a file at 5000 MiB. When a feature needs more, multipart
uploads can be added without breaking what this spec ships:

- **S3** uploads in three steps: start (an upload ID), a signed `PUT` per
  part (5 MiB to 5 GiB, up to 10,000 parts), and complete (the parts' numbers
  and ETags). Unfinished parts are billed and invisible, and only an
  abort-incomplete lifecycle rule removes them.
- **Azure** uploads blocks with client-chosen IDs and commits them with one
  `Put Block List`. One write SAS covers all of it.
- **gocloud can't sign either.** The package would reach the native clients
  through `As`, behind the same interface.
- **Each feature would gain** a way to fetch more part URLs, complete and
  abort, probably on a shared service that acts on upload sessions the
  feature's own start RPC authorized.
- **The host's whole-object SHA-256 disappears.** S3 reports a multipart
  object's SHA-256 as a hash of its parts' hashes, so record's own check
  becomes the only whole-file SHA-256 on every host.
- **Copying past 5 GiB** needs a multipart copy (`UploadPartCopy`) on S3;
  Azure's copy within an account is asynchronous and must be waited on.

What this spec does now to keep that cheap:

1. `UploadTarget` holds the method in a `oneof`, with `single` its only
   case. Multipart becomes a new case (a session and a list of
   `SignedRequest`s for the parts) without a breaking change, and old clients
   that meet it fail clearly instead of uploading to the wrong place.
2. The server only answers with a method the client accepts, and clients
   declare multipart support with a new, optional request field. Old clients
   stay on `single`; a file too large for it is refused with the method it
   needs. The client also declares the size up front, so the server chooses
   by size.
3. The whole-file checksum check is the server's, not the host's, and the
   server chooses the algorithm, so a purpose can add CRC64NVME for S3's
   multipart check without a message change.
4. The host sits behind one interface in `internal/objectstore`.
5. The host table already asks for the abort-incomplete rule on S3.
6. The pending catalog row is already the session record multipart needs.

## Docs

- `docs/architecture.md`: an "Object storage" section with the purpose
  model, key layout, bucket URL settings and the host requirements table (or
  a link to a `docs/object-storage.md` that holds it, if it's long). The
  config table gains the rule for `…_BUCKET_URL` settings.
- `api/proto/public` README: how a client uses `UploadTarget` and
  `DownloadTarget`, including failing on an upload method it doesn't know;
  how it picks a checksum and handles
  `UnsupportedChecksum`; and that browser clients need a streaming hash for
  large files ([Checksums](#checksums)).
- The intent's status notes that this spec changes outcomes 1 and 3 (done
  in this spec's PR).

## Acceptance criteria

1. `internal/objectstore` issues, records and downloads uploads on SeaweedFS
   and Azurite, and the integration tests above pass on both.
2. A mismatched checksum or size is never recorded, on either host, and a
   request with no accepted checksum algorithm is refused with the accepted
   list.
3. Record is safe to run twice and to resume after a crash between steps,
   and a new upload for the same record never collides with an earlier
   upload's copy.
4. Two purposes sharing a bucket stay inside their own prefixes.
5. A service refuses to start without a required bucket URL, naming the
   setting.
6. `civil.public.storage.v1` exists with `SignedRequest`, `UploadTarget`
   (with its `method` `oneof`), `DownloadTarget` and `UploadRequestFields`,
   and `buf breaking` passes.
7. Compose runs SeaweedFS, the gateway reads instance metadata from it, and
   `mise run test:e2e` passes.
8. `docs/architecture.md` documents the conventions and host requirements.
9. The owner's [manual AWS check](#manual-check-owner-before-wider-rollout)
   passes in one environment before any other gets the release: part 1 for
   the first feature that stores files, and part 2 for the first that
   accepts client uploads.

## Out of scope

- **Feature RPCs and catalog tables**, which each feature's spec adds, rolls
  first.
- **Multipart uploads**, designed for above.
- **Google Cloud Storage.** It would need `iam.serviceAccountTokenCreator`
  on the service's own account to sign under Workload Identity, a lifecycle
  rule and CORS. Nothing in the design excludes it.
- **The cleanup job** for orphaned objects and stale pending rows, which
  needs the job service.
- **Versioning and object lock.** No purpose needs them yet; a purpose that
  does lists them as a bucket-wide need.
- **Per-office or per-retention encryption keys.**
- **Creating buckets, identities or lifecycle rules from civil-os.**
  Infrastructure code owns them.
- **Public buckets.** Basemaps and tiles have their own setup.
- **Moving the instance metadata in deployments.** Deployments keep their
  current URL; only compose changes.

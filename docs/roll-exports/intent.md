# Intent: bulk exports of a valuation roll

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft, written at the owner's request. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Depends on** | [`../roll-certification/intent.md`](../roll-certification/intent.md), for exports of a certified roll |

## Problem

Two kinds of application need a whole roll's data at once, not one parcel
at a time:

- **Comparable-sales grids.** A worker job builds the grids that defend a
  certified roll's values in appeals, using
  [opengrids_engine](https://github.com/JohnKossa/opengrids_engine). It
  takes pandas DataFrames, or CSV and Parquet files: a `universe` of
  parcels with their characteristics, and `sales` with price, date,
  `latitude` and `longitude`, characteristics, and neighborhood-style
  areas for its spatial ladder. The model's SHAP contributions and
  predictions come from the valuation model, not civil-os, and are joined
  on the parcel and sale keys.
- **Valuation impact studies.** An application combines a roll's land and
  improvement values with outside geospatial data, such as tree plantings,
  to estimate how they affect values at different tax rates. It joins on
  parcel polygons, not points.

The public API can't serve either well:

- Reads that can return many results are paginated with cursors, at most
  100 a page. A whole roll is hundreds of thousands of parcels: thousands
  of requests, each reading the database afresh, so the pages don't form
  one consistent snapshot.
- The gateway buffers each response, and it has run out of memory at
  128 MiB before ([`../gateway-memory-use/intent.md`](../gateway-memory-use/intent.md)).
- Sales and their parcels' characteristics at the time of sale, a parcel's
  neighborhoods, and its centroid aren't available in one read.
- Tiles carry geometry for maps, not for analysis.

Both consumers are batch jobs in Python. They want files they can read
with `pandas.read_parquet` or `geopandas.read_parquet`, and the same files
every time they rerun against the same roll.

## Proposed outcome

1. **An export is a set of files**, written once by civil-os to object
   storage and immutable afterwards. Clients download them; nothing is
   assembled per request.
2. **A certified roll is exported automatically.** Certifying a valuation
   ([`../roll-certification/intent.md`](../roll-certification/intent.md))
   produces its export, resolved as the roll was certified, so it never
   goes stale.
3. **The bundle**, as GeoParquet with a declared CRS, keyed by civil-os
   public IDs:
   - `parcels`: attributes, land use, neighborhoods, centroid latitude and
     longitude, and polygon; voided parcels left out;
   - `improvements`: attributes, type, condition and quality, and parcel;
   - `valuations`: each parcel's and improvement's market and assessed
     values in the roll;
   - `sales`: transfers in a window before the roll, with amount, date,
     transfer codes, the parcels each covers, a multi-parcel flag, and
     each parcel's characteristics as of the sale;
   - `manifest`: the schema version, the roll and its certification time,
     row counts and checksums.
4. **A small public `ExportsService`** lists exports with their status and
   manifest, and returns a short-lived signed URL for each file. Every call
   goes through the gateway's authorization like any other read.
5. **Owner names are left out.** Neither consumer needs party data, and a
   whole roll's owners is more sensitive than one parcel read.
6. **A minor release**, `feat:`. Everything is new.

## Constraints

- **Storage is the deployment's.** Each deployment names a bucket by URL,
  `s3://`, `gs://` or `azblob://`, as the gateway's instance metadata
  already does (`docs/architecture.md`, Configuration). civil-os doesn't
  create buckets, and doesn't touch the deployment repos from here.
- **The exporter never loads a roll into memory**, and it doesn't run in
  the gateway. It reads the database with a read-only role and writes the
  files in chunks.
- **A consistent snapshot.** One export reads one database snapshot, and a
  certified export resolves rows at the certification time from history.
- **The same rules as the reads**: voided parcels hidden, a parcel without
  geometry still listed with empty geometry and coordinates, and
  `legal_as_of` meaning what it means elsewhere.
- **Signed URLs bypass the policy once issued**, so they're short-lived and
  issued only after the policy allows the request.
- **The file schema is a contract**, versioned in the manifest. A breaking
  change to a column is a breaking change to the public API.
- **Every commit builds**, and a proto change lands with its handlers.
- **Synthetic data only**, including in example files and docs.

## Success criteria

- Certifying a fixture valuation produces an export whose files read back
  with pandas and geopandas, with the row counts and checksums its manifest
  states.
- An opengrids_engine example runs on the export's `parcels` and `sales`
  files plus synthetic contributions, and builds a grid.
- Correcting a parcel after certification doesn't change a rerun of the
  roll's export, or the existing files.
- `ExportsService` lists the export and returns working signed URLs only to
  callers the policy allows. A URL stops working when it expires.
- The exporter's memory stays flat as the parcel count grows, checked on a
  generated roll much larger than the fixtures.
- The public README documents the bundle's files and columns.

## Open questions (carry into spec)

- **Exports of current data.** The impact studies may want today's values
  rather than a certified roll. Should an export also be requestable on
  demand, for a valuation run or "now", before certification exists? It
  would let the feature ship ahead of certification.
- **Sales.** How long a window, and which transfer codes mark a qualified,
  arm's-length sale? Should the export filter on them, or flag them and
  leave the filter to the consumer?
- **Geometry.** Web geometry (WGS 84) only, or the legal geometry in its
  local projection as well, for area measurements?
- **Where the exporter runs.** A new service or job, triggered by an event
  or by polling for certified rolls without an export? Which database role
  does it use?
- **Authorization.** One policy for every export, or per bundle file? Does
  a deployment want exports restricted to admins by default?
- **Formats.** GeoParquet only, or CSV as well for consumers outside
  Python?
- **Retention.** Are certified exports kept forever? Can an export be
  regenerated, for example after a fix to the exporter, and does that make
  a new version?
- **Names in the files.** The column names civil-os uses, or opengrids'
  OpenAVMKit defaults? opengrids accepts renames, which favors civil-os's
  own names.

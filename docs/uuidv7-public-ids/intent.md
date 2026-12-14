# Intent: time-ordered UUIDs for new public IDs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-14 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Related** | The cross-module references intent (PR #199), which resolves references by `public_id` |

## Problem

Every record table has a `public_id uuid` with a unique B-tree index and
the default `gen_random_uuid()`: 21 tables, from `parcels` and `addresses` to
the lookup tables. That function makes **version 4** UUIDs, which are fully
random.

Every public read resolves records by `public_id`, and the platform
architecture makes it the only way modules refer to each other's records,
so these indexes are on every path. A random key costs more than an
increasing one:

- **Inserts land anywhere in the index.** Each new row touches a random leaf
  page, so bulk loads and steady writes dirty pages all over the index
  rather than at its end. Pages split in the middle, the index bloats, and
  more of it has to be in memory to stay fast.
- **Recent records aren't kept together.** Reads usually favour recent
  records (this year's transfers, today's uploads), but with random keys
  those are spread across the whole index, so the cache holds less of what's
  read.
- **The `bigint` identity keys don't have this problem.** They grow at the
  end of their index. But they're specific to one database and can't be
  used between modules or instances.

The lookup itself is cheap either way: a B-tree over tens of millions of rows
is three or four levels deep whether its keys are 8 or 16 bytes. The cost is
in index size and cache use, and it grows with the tables.

Postgres 18, which civil-os runs, has `uuidv7()` built in. A **version 7**
UUID starts with its creation time in milliseconds, then random bits, so new
keys sort after old ones and inserts go to the end of the index, as with
`bigint`.

## Proposed outcome

1. **New rows get UUIDv7 public IDs.** The default on `public_id` becomes
   `uuidv7()` on the tables where the creation time isn't sensitive
   (outcome 3).
2. **Existing IDs never change.** A `public_id` is how clients, other
   modules and other instances refer to a record, so rows keep the IDs they
   have. Old and new UUIDs mix in one column; both are valid UUIDs and sort
   together.
3. **Tables where creation time is sensitive keep UUIDv4.** A UUIDv7 reveals
   when its record was created to anyone who holds the ID. For a parcel or an
   upload that's harmless. For a party, or anything under address
   confidentiality, it can tell someone when a person was entered into the
   system. The spec lists each table and its choice; the default is v7 unless
   a reason is written down.
4. **No public API change.** IDs stay UUID strings. The API never promised
   which version they are, and clients must not parse them.
5. **New tables follow the rule:** UUIDv7 unless the spec for that table says
   why not. The object storage catalog tables are the first.

## Constraints

- **Nothing may depend on a public ID's version or embedded time.** The
  creation time inside a v7 UUID is not a record field: reads don't return it,
  and code mustn't parse it. Records that need a creation time have a column.
- **Paged reads ordered by `public_id` change order, not correctness.** Some
  reads page by ascending `public_id` (e.g. improvements by party). Cursors stay
  valid, since the order is still total and stable, but new rows will come
  back in rough creation order after the old random ones. The spec checks each
  such read and says whether that's acceptable; the API never promised an
  order beyond the one documented.
- **Loaders keep writing by SQL.** A loader that supplies its own `public_id`
  is unaffected; one that relies on the default gets v7 from then on.
- **The migration only changes column defaults**, which the owner generates
  with Atlas. No data is rewritten, and nothing is locked for long.
- **Every commit builds**, and **synthetic data only**.

## Success criteria

- New rows in each v7 table get version 7 public IDs; existing rows keep
  theirs; the sensitive tables still get version 4.
- Every existing test passes, including paging and cursor tests, with a mix
  of v4 and v7 IDs in the fixtures.
- A benchmark at a synthetic scale the spec sets shows the index size and
  insert cost of a v7 table against a v4 one, so the gain is measured, not
  assumed.
- The public README says IDs are opaque UUIDs whose version may vary.

## Open questions (carry into spec)

- **Which tables are sensitive.** Parties and addresses are the obvious
  candidates. Are transfers (they reveal when a sale was entered, not when it
  happened)? Recordings, when they arrive?
- **Re-packing old indexes.** Existing indexes stay as bloated as they are.
  Is a `REINDEX CONCURRENTLY` per table worth recommending to deployments
  after the change, or left to routine maintenance?
- **Generating in Go instead.** Some writes may want the ID before the insert
  (to sign a URL, say). `RETURNING public_id` covers that today; is there a
  case that needs Go-side v7 generation, and must it match Postgres's
  format exactly?
- **Paged reads.** Should reads ordered by `public_id` change to order by
  something meaningful (a name, a date), now that the order is visible?
  That's a behaviour change of its own.

## Out of scope

- Changing existing public IDs.
- Exposing creation times as fields.
- Replacing `bigint` identities as primary keys.

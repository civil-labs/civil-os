# Intent: a short form of public IDs for URLs

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-17 |
| **Status** | Draft, written at the owner's request. Accepted when merged. No spec is planned yet. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Related** | [`../uuidv7-public-ids/intent.md`](../uuidv7-public-ids/intent.md), which decides how the UUIDs themselves are generated |

## Problem

Every record's public ID is a UUID, written as 36 characters:
`9b707b8f-7328-4387-814d-c062ed74fafb`. That's safe in a URL, but long:

- **Links are unwieldy.** A page that names a parcel and a roll carries 72
  characters of IDs. Links wrap in emails and crowd printed notices.
- **The hyphens get in the way.** In many programs, a double-click selects
  one group of the ID, not all of it.
- **Each app would solve it alone.** Without one agreed short form, two
  apps could write the same parcel's ID differently, and a link or ID from
  one wouldn't work in the other.

The length comes from the spelling, not the data. A UUID is 16 bytes, and
hexadecimal with hyphens is a sparse way to write them.

## Proposed outcome

1. **One documented short form of a public ID**: the UUID's 16 bytes in a
   denser alphabet, padded to a fixed length. It converts exactly both
   ways, with no lookup table and no database call.
2. **For links and display only.** Apps use it in their own URLs and where
   people see or copy an ID, and convert it to the UUID before calling
   civil-os.
3. **The UUID stays the ID.** Postgres columns, the public and mesh APIs,
   dataset files, object keys and logs keep the standard UUID form. An ID
   copied from a log still pastes into SQL, and no client breaks.
4. **A shared helper** to encode and decode, so apps don't each write their
   own, with published test vectors for apps in other languages.

The candidates, for the UUID above:

| Form | Length | Example | Notes |
|---|---|---|---|
| Base58 | 22 | `LCGgmegdY3gfC8jhv3bRmL` | Letters and digits only. Leaves out `0`, `O`, `I` and `l`. Case matters. |
| Crockford base32 | 26 | `4VE1XRYWS88E3R2KE0CBPQ9YQV` | Ignores case, and reads `I` and `L` as `1` and `O` as `0`. Better read aloud or typed from paper. |

Base58 is the likely choice, since links are clicked and copied far more
often than typed.

## Alternatives considered

- **CUID2.** 24 characters by default, so longer than base58. Postgres
  can't generate it without an extension, which managed hosts may not
  allow, or a function of our own. It would be stored as text, not as a
  16-byte `uuid`, and existing IDs would have to change or be mapped.
- **Base64url.** Also 22 characters, but it can contain or start with `-`
  or `_`, which breaks double-click selection and looks like an option to
  command-line tools.
- **Short IDs in the API itself.** A breaking change for every client, and
  it leaves two spellings of each ID across files, keys, logs and SQL.

## Constraints

- **Decoding is strict.** A string of the wrong length, with a character
  outside the alphabet, or with a value over 128 bits is refused, never
  guessed at. Each UUID has exactly one short form as written.
- **It hides nothing.** The short form decodes to the same UUID, including
  the creation time in a version 7 one. It's not a secret, and it doesn't
  replace authorization.
- **No migration**, and no change to existing IDs.

## Success criteria

- Any UUID converts to the short form and back unchanged, including ones
  that start with zeros.
- Two apps using the helper, or the published test vectors, write the same
  short form for the same record.
- No public API message, database column or stored file changes.

## Open questions (carry into spec)

- **Base58 or Crockford base32**, or base32 only where people type IDs, such
  as appeal notices? Would the parcel number serve better there?
- **Where the helper lives.** The JS SDK holds generated code only today.
  Does the helper go there, or in a package of its own? Do Go and Python
  tools need one?
- **Kind prefixes.** Should the short form say what it names, such as
  `parcel_LCGg…`? That catches an ID pasted in the wrong place, but makes
  it longer.
- **Old links.** Should apps keep accepting the 36-character form in their
  URLs?

## Out of scope

- How UUIDs are generated, and which version they are.
- Accepting or returning the short form in the API.
- Changing any app. Each adopts the short form in its own repo.

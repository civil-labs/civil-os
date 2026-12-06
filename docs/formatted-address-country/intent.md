# Intent: the country in the formatted address

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-06 |
| **Status** | Draft, raised in the review of the country writes spec (#142). Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

When a write leaves `formatted_address` unset, the writer builds it from the
address's other fields as `{line 1} {line 2} {line 3}, {locality}
{administrative area code} {postal code}`
([`../archive/address-writes/spec.md`](../archive/address-writes/spec.md#formatted-address)).
This follows the single-line form in USPS Publication 28, which covers
domestic US mail, so it leaves the country out.

civil-os will hold international addresses. Without the country, a built
formatted address can't be told apart from one in another country with the
same locality and area code, and it doesn't work as a mailing address from
another country. Every place that shows `formatted_address` (address,
parcel and improvement reads, and the primary owner's address) has the same
gap.

## Proposed outcome

1. **A built formatted address includes the country** whenever the address
   has one. An address with no country is built as it is today.
2. **Stored formatted addresses stay correct.** `formatted_address` is
   stored, not built on read. So the spec says what happens to rows already
   built without the country, and to rows that a country's correction would
   make stale.

## Constraints

- **Formatted addresses are stored and searched.** Address search matches
  `core.search_normalize(formatted_address)` through a trigram index, so a
  change to the stored strings also changes what search matches.
- **History is kept.** `address_attributes` rows have history twins. The
  spec decides whether old versions are rebuilt or keep the string they had.
- **Custom formatted addresses are kept.** A caller that sends its own
  `formatted_address` keeps it, as it does today.
- **Loaders write over SQL** and can set `formatted_address` themselves. The
  spec says whether they must change too, or whether the database builds
  the string.
- **Country corrections now matter.** The country writes spec (#142) says
  that correcting a country's `code` "changes nothing else", because the
  formatted address leaves the country out. Once the country is part of the
  string, renaming a country or correcting its code would make stored
  formatted addresses stale. Whichever spec merges second has to handle
  that.
- **US territories have two forms.** An address in a territory is stored as
  country `PR`, or as country `US` with area `PR`
  ([`../archive/countries-and-administrative-areas/spec.md`](../archive/countries-and-administrative-areas/spec.md)).
  Adding the country gives the same place two different strings, and the
  spec decides whether that's acceptable.
- **The API itself doesn't change.** Only the content of `formatted_address`
  does. Clients that parse the string, rather than reading the separate
  fields, could still break, so the release notes call it out.
- **Synthetic data only.** Fixtures and tests use the synthetic countries.

## Open questions (carry into spec)

- **Code or name?** `US`, or the country's `name`? USPS mail sent abroad puts
  the country's full name on the last line, in capitals. Using the name
  means a country rename also touches its addresses.
- **One format, or one per country?** Countries order the parts differently.
  For example, many put the postal code before the locality. Is it enough to
  add the country to the end of today's US-shaped rule, or does the format
  vary by the address's country? If it varies, where are the templates kept?
- **Leave out the home country?** A domestic mailing address leaves the
  country out. Should a deployment be able to name a home country that's
  left out, or is the country always included?
- **Backfill:** rebuild every built formatted address in a migration, rebuild
  only when an address is next written, or leave old rows alone? Can the
  writer tell a built string from a custom one that happens to match?
- **Staleness on country writes:** when a country's code or name changes,
  rebuild its addresses' formatted addresses in the same transaction, or
  leave them stale?
- **Sublocality:** it's also left out today. Does an international format
  need it?

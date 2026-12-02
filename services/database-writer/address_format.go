package main

import "strings"

// The formatted address rule (docs/archive/address-writes/spec.md, Formatted
// address), after USPS Publication 28's single-line form:
//
//	{line 1} {line 2} {line 3}, {locality} {administrative area code} {postal code}
//
// Empty or unset parts are left out with their separator, the comma appears
// only with something on both sides, whitespace inside a part is collapsed,
// and each part keeps its case. Sublocality and country have no place in it.

// addressParts are the fields a formatted address is built from. The
// administrative area is its code, not its ID.
type addressParts struct {
	line1, line2, line3, locality, areaCode, postalCode *string
}

// formatAddress builds a formatted address. It returns false when every part
// is empty, so there's nothing to build from.
func formatAddress(p addressParts) (string, bool) {
	street := joinParts(p.line1, p.line2, p.line3)
	place := joinParts(p.locality, p.areaCode, p.postalCode)
	switch {
	case street != "" && place != "":
		return street + ", " + place, true
	case street != "":
		return street, true
	case place != "":
		return place, true
	}
	return "", false
}

// joinParts joins the non-empty parts with single spaces, collapsing the
// whitespace inside each.
func joinParts(parts ...*string) string {
	var words []string
	for _, p := range parts {
		if p != nil {
			words = append(words, strings.Fields(*p)...)
		}
	}
	return strings.Join(words, " ")
}

// formattedFrom are the AddressFields paths that go into a formatted address.
var formattedFrom = map[string]bool{
	"address_line_1":         true,
	"address_line_2":         true,
	"address_line_3":         true,
	"locality":               true,
	"administrative_area_id": true,
	"postal_code":            true,
}

// needsRebuild reports whether a masked write (correct or change) builds the
// formatted address: when the mask names formatted_address without a value,
// or names a part of it without also naming formatted_address. A custom
// formatted address then survives an edit to anything else, and an edit to
// its parts can't leave it stale. Creates build it whenever it isn't sent.
func needsRebuild(mask []string, formattedSet bool) bool {
	partMasked := false
	for _, path := range mask {
		if path == "formatted_address" {
			return !formattedSet
		}
		partMasked = partMasked || formattedFrom[path]
	}
	return partMasked
}

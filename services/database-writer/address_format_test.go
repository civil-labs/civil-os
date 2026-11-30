package main

import (
	"fmt"
	"testing"
)

// Every combination of present and empty parts (acceptance criterion 9).
// Part i is present when bit i is set, and empty ("" or unset, alternating
// by combination) otherwise.
func TestFormatAddressCombinations(t *testing.T) {
	values := [6]string{"1 Main St", "Apt 2", "Rear", "Testville", "ZZ-FX", "ZZ000"}
	for combo := range 1 << 6 {
		var ptrs [6]*string
		var present [6]bool
		for i := range 6 {
			present[i] = combo&(1<<i) != 0
			switch {
			case present[i]:
				ptrs[i] = new(values[i])
			case combo%2 == 0:
				ptrs[i] = new("")
			}
		}
		p := addressParts{ptrs[0], ptrs[1], ptrs[2], ptrs[3], ptrs[4], ptrs[5]}

		// The expected value, spelled out part by part.
		want := ""
		for i := range 3 {
			if present[i] {
				if want != "" {
					want += " "
				}
				want += values[i]
			}
		}
		place := ""
		for i := 3; i < 6; i++ {
			if present[i] {
				if place != "" {
					place += " "
				}
				place += values[i]
			}
		}
		if want != "" && place != "" {
			want += ", "
		}
		want += place

		got, ok := formatAddress(p)
		if ok != (combo != 0) || got != want {
			t.Errorf("combination %06b: got (%q, %v), want (%q, %v)", combo, got, ok, want, combo != 0)
		}
	}
}

func TestFormatAddress(t *testing.T) {
	cases := []struct {
		name  string
		parts addressParts
		want  string
	}{
		{
			"fixture form",
			addressParts{line1: new("5 Fixture Way"), locality: new("Testville"), areaCode: new("ZZ-FX"), postalCode: new("ZZ000")},
			"5 Fixture Way, Testville ZZ-FX ZZ000",
		},
		{
			"whitespace collapsed",
			addressParts{line1: new("  5   Fixture\tWay "), line2: new("\n"), locality: new(" Testville  ")},
			"5 Fixture Way, Testville",
		},
		{
			"case kept",
			addressParts{line1: new("5 fixture WAY"), locality: new("testVille"), areaCode: new("Zz")},
			"5 fixture WAY, testVille Zz",
		},
		{
			"whitespace-only parts are empty",
			addressParts{line1: new("   "), locality: new("Testville")},
			"Testville",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, ok := formatAddress(c.parts); !ok || got != c.want {
				t.Errorf("got (%q, %v), want %q", got, ok, c.want)
			}
		})
	}
	if got, ok := formatAddress(addressParts{line1: new(" \t ")}); ok {
		t.Errorf("only whitespace: got %q, want nothing to build from", got)
	}
}

func TestNeedsRebuild(t *testing.T) {
	cases := []struct {
		mask         []string
		formattedSet bool
		want         bool
	}{
		{[]string{"formatted_address"}, false, true},                   // named without a value
		{[]string{"formatted_address"}, true, false},                   // a custom value
		{[]string{"address_line_1"}, false, true},                      // a part, alone
		{[]string{"address_line_1", "formatted_address"}, true, false}, // a part with a custom value
		{[]string{"address_line_1", "formatted_address"}, false, true}, // a part, value cleared
		{[]string{"formatted_address", "postal_code"}, true, false},    // order doesn't matter
		{[]string{"coordinates"}, false, false},                        // a custom value survives
		{[]string{"sublocality", "country_id"}, false, false},          // not part of the rule
		{[]string{"administrative_area_id"}, false, true},              // the area's code is a part
		{[]string{"coordinates", "locality"}, false, true},             // one part is enough
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.mask, c.formattedSet), func(t *testing.T) {
			if got := needsRebuild(c.mask, c.formattedSet); got != c.want {
				t.Errorf("needsRebuild(%v, %v) = %v, want %v", c.mask, c.formattedSet, got, c.want)
			}
		})
	}
	for path := range formattedFrom {
		if !needsRebuild([]string{path}, false) {
			t.Errorf("%s alone doesn't rebuild", path)
		}
	}
}

package main

import (
	"testing"
	"time"
)

// yearOrNil is the start of year y, or nil (unbounded) for 0.
func yearOrNil(y int) *time.Time {
	if y == 0 {
		return nil
	}
	return yearStart(y)
}

func TestClassifyChild(t *testing.T) {
	cases := []struct {
		name       string
		from, to   int // the child row; 0: unbounded
		uFrom, uTo int // U; 0: unbounded
		want       childAction
	}{
		// U = [2024, ∞), as a retirement at 2024.
		{"ends before U", 2020, 2023, 2024, 0, childUntouched},
		{"ends where U starts", 2020, 2024, 2024, 0, childUntouched},
		{"open, starts before U", 2020, 0, 2024, 0, childTrimEnd},
		{"bounded, runs into U", 2020, 2025, 2024, 0, childTrimEnd},
		{"unbounded below, runs into U", 0, 0, 2024, 0, childTrimEnd},
		{"starts where U starts", 2024, 0, 2024, 0, childEmpty},
		{"starts inside open U", 2025, 2026, 2024, 0, childEmpty},
		// U = [2020, 2022), as a first start moved from 2020 to 2022.
		{"wholly before U", 2018, 2019, 2020, 2022, childUntouched},
		{"starts where U ends", 2022, 0, 2020, 2022, childUntouched},
		{"runs out of U", 2020, 0, 2020, 2022, childTrimStart},
		{"inside U", 2020, 2021, 2020, 2022, childEmpty},
		{"exactly U", 2020, 2022, 2020, 2022, childEmpty},
		{"across U", 2019, 2023, 2020, 2022, childSplit},
		{"unbounded across U", 0, 0, 2020, 2022, childSplit},
		{"into U from before", 2019, 2021, 2020, 2022, childTrimEnd},
		// U unbounded below, as a first start moved later from -∞.
		{"unbounded below, U too", 0, 2021, 0, 2022, childEmpty},
		{"unbounded below, runs past U", 0, 0, 0, 2022, childTrimStart},
	}
	for _, c := range cases {
		u := interval{yearOrNil(c.uFrom), yearOrNil(c.uTo)}
		if got := classifyChild(yearOrNil(c.from), yearOrNil(c.to), u); got != c.want {
			t.Errorf("%s: [%d, %d) in U %s = %v, want %v", c.name, c.from, c.to, u, got, c.want)
		}
	}
}

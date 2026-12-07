package main

import (
	"testing"
	"time"
)

func yearStart(y int) *time.Time {
	t := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
	return &t
}

// rowsOf builds rows from [from, to) pairs of years; 0 means unbounded.
func rowsOf(pairs ...[2]int) []legalRow {
	var out []legalRow
	for i, p := range pairs {
		r := legalRow{id: int64(i + 1)}
		if p[0] != 0 {
			r.from = yearStart(p[0])
		}
		if p[1] != 0 {
			r.to = yearStart(p[1])
		}
		out = append(out, r)
	}
	return out
}

func TestUncovered(t *testing.T) {
	cases := []struct {
		name     string
		rows     []legalRow
		from, to int // 0: unbounded
		want     string
	}{
		{"one open row covers everything after its start", rowsOf([2]int{2020, 0}), 2021, 0, ""},
		{"exactly the row", rowsOf([2]int{2020, 2024}), 2020, 2024, ""},
		{"before the first row", rowsOf([2]int{2020, 0}), 2019, 0, "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)"},
		{"after the last row", rowsOf([2]int{2020, 2024}), 2021, 0, "[2024-01-01T00:00:00Z, open)"},
		{"past a bounded end", rowsOf([2]int{2020, 2024}), 2021, 2025, "[2024-01-01T00:00:00Z, 2025-01-01T00:00:00Z)"},
		{"adjacent rows leave no gap", rowsOf([2]int{2020, 2022}, [2]int{2022, 0}), 2020, 0, ""},
		{"a gap between rows", rowsOf([2]int{2020, 2022}, [2]int{2024, 0}), 2021, 2025, "[2022-01-01T00:00:00Z, 2024-01-01T00:00:00Z)"},
		{"an interval inside a gap", rowsOf([2]int{2020, 2022}, [2]int{2026, 0}), 2023, 2024, "[2023-01-01T00:00:00Z, 2024-01-01T00:00:00Z)"},
		{"ending where a gap starts", rowsOf([2]int{2020, 2022}, [2]int{2024, 0}), 2020, 2022, ""},
		{"unbounded below, rows start later", rowsOf([2]int{2020, 0}), 0, 2021, "[an unbounded start, 2020-01-01T00:00:00Z)"},
		{"unbounded below, a row unbounded too", rowsOf([2]int{0, 0}), 0, 0, ""},
		{"no rows", nil, 2020, 2021, "[2020-01-01T00:00:00Z, 2021-01-01T00:00:00Z)"},
		{"an empty interval", nil, 2020, 2020, ""},
		{"rows wholly before the interval", rowsOf([2]int{2010, 2012}), 2020, 2021, "[2020-01-01T00:00:00Z, 2021-01-01T00:00:00Z)"},
	}
	at := func(y int) *time.Time {
		if y == 0 {
			return nil
		}
		return yearStart(y)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := uncovered(c.rows, at(c.from), at(c.to))
			switch {
			case c.want == "" && got != nil:
				t.Errorf("uncovered = %s, want nil", got)
			case c.want != "" && (got == nil || got.String() != c.want):
				t.Errorf("uncovered = %v, want %s", got, c.want)
			}
		})
	}
}

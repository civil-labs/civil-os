package main

import (
	"strings"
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

func TestMoveEffects(t *testing.T) {
	desc := func(i *interval) string {
		if i == nil {
			return "-"
		}
		return i.String()
	}
	// Rows [2020, 2022), [2022, 2024), [2026, ∞): the first start, a
	// boundary between rows, and both sides of a gap.
	rows := rowsOf([2]int{2020, 2022}, [2]int{2022, 2024}, [2]int{2026, 0})
	cases := []struct {
		name         string
		b, to        int
		lost, gained string
		gainerFrom   int // 0: no gainer
	}{
		{"first start later", 2020, 2021, "[2020-01-01T00:00:00Z, 2021-01-01T00:00:00Z)", "-", 0},
		{"first start earlier", 2020, 2019, "-", "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)", 2020},
		{"between rows, later", 2022, 2023, "-", "[2022-01-01T00:00:00Z, 2023-01-01T00:00:00Z)", 2020},
		{"between rows, earlier", 2022, 2021, "-", "[2021-01-01T00:00:00Z, 2022-01-01T00:00:00Z)", 2022},
		{"end before a gap, earlier", 2024, 2023, "[2023-01-01T00:00:00Z, 2024-01-01T00:00:00Z)", "-", 0},
		{"end before a gap, later", 2024, 2025, "-", "[2024-01-01T00:00:00Z, 2025-01-01T00:00:00Z)", 2022},
		{"start after a gap, later", 2026, 2027, "[2026-01-01T00:00:00Z, 2027-01-01T00:00:00Z)", "-", 0},
		{"start after a gap, earlier", 2026, 2025, "-", "[2025-01-01T00:00:00Z, 2026-01-01T00:00:00Z)", 2026},
	}
	for _, c := range cases {
		at, err := classify(rows, *yearStart(c.b))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		lost, gainer, gained := moveEffects(at, *yearStart(c.b), *yearStart(c.to))
		gotFrom := 0
		if gainer != nil {
			gotFrom = gainer.from.Year()
		}
		if desc(lost) != c.lost || desc(gained) != c.gained || gotFrom != c.gainerFrom {
			t.Errorf("%s: lost %s, gained %s by the row from %d; want %s, %s, %d",
				c.name, desc(lost), desc(gained), gotFrom, c.lost, c.gained, c.gainerFrom)
		}
	}
}

func TestPlanRemoval(t *testing.T) {
	rows := rowsOf([2]int{2020, 2022}, [2]int{2022, 2024}, [2]int{2026, 2028})
	cases := []struct {
		name              string
		b                 int
		keep              keepChoice
		kept, from, until int // 0: unbounded; kept is the kept row's start
		dropped           bool
		gained, wantErr   string
	}{
		{"merge, keep later", 2022, keepLater, 2022, 2020, 2024, true, "[2020-01-01T00:00:00Z, 2022-01-01T00:00:00Z)", ""},
		{"merge, keep earlier", 2022, keepEarlier, 2020, 2020, 2024, true, "[2022-01-01T00:00:00Z, 2024-01-01T00:00:00Z)", ""},
		{"merge without keep", 2022, keepUnspecified, 0, 0, 0, false, "", "keep must say"},
		{"end before a gap", 2024, keepUnspecified, 2022, 2022, 2026, false, "[2024-01-01T00:00:00Z, 2026-01-01T00:00:00Z)", ""},
		{"start after a gap", 2026, keepUnspecified, 2026, 2024, 2028, false, "[2024-01-01T00:00:00Z, 2026-01-01T00:00:00Z)", ""},
		{"the last end", 2028, keepUnspecified, 2026, 2026, 0, false, "[2028-01-01T00:00:00Z, open)", ""},
		{"keep with one row", 2028, keepEarlier, 0, 0, 0, false, "", "unspecified"},
		{"the first start", 2020, keepUnspecified, 0, 0, 0, false, "", "first start"},
	}
	for _, c := range cases {
		at, err := classify(rows, *yearStart(c.b))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		r, err := planRemoval(at, *yearStart(c.b), c.keep, "first start")
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: got %v, want an error mentioning %q", c.name, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		span := interval{r.from, r.until}.String()
		want := interval{yearOrNil(c.from), yearOrNil(c.until)}.String()
		if r.kept.from.Year() != c.kept || span != want || (r.dropped != nil) != c.dropped || r.gained.String() != c.gained {
			t.Errorf("%s: kept row from %d spans %s, dropped %v, gains %s; want %d, %s, %v, %s",
				c.name, r.kept.from.Year(), span, r.dropped != nil, r.gained, c.kept, want, c.dropped, c.gained)
		}
	}
}

// A scoped timeline loads only the rows in its scope; an unscoped one builds
// the query it always has (docs/archive/neighborhood-writes/plan.md, finding 5).
func TestTimelineScope(t *testing.T) {
	flat := timeline{table: "core.things", rowID: "thing_id", owner: "parcel_id"}
	if q := flat.loadSQL(); !strings.Contains(q, "WHERE parcel_id = $1\n") || strings.Contains(q, "$2") {
		t.Errorf("unscoped load %q", q)
	}
	scoped := flat
	scoped.scope = "group_id"
	in := scoped.in(7)
	if in.scopeID != 7 || scoped.scopeID != 0 {
		t.Errorf("in set scopeID %d on the copy and %d on the original", in.scopeID, scoped.scopeID)
	}
	if q := in.loadSQL(); !strings.Contains(q, "WHERE parcel_id = $1 AND group_id = $2") || !strings.Contains(q, "ORDER BY lower(legal_valid_range)") {
		t.Errorf("scoped load %q", q)
	}
}

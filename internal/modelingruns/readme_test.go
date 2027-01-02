package modelingruns

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"

	"github.com/civil-labs/civil-os/internal/testutil"
)

// readmeSection returns the public README's section under a third-level
// heading.
func readmeSection(t *testing.T, heading string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(testutil.RepoRoot(), "api/proto/public/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n### "+heading+"\n")
	if !ok {
		t.Fatalf("the README has no section %q", heading)
	}
	section, _, _ = strings.Cut(section, "\n### ")
	return section
}

// cells splits a row of a Markdown table, or returns nil for another line.
func cells(line string) []string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
		return nil
	}
	out := strings.Split(line[1:len(line)-1], "|")
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	return out
}

// The public README describes the files and columns, which are a contract. Its
// table must match what the check accepts.
func TestREADMEDescribesEveryColumn(t *testing.T) {
	section := readmeSection(t, "Run files and columns")
	if !strings.Contains(section, "format version `1.0`") {
		t.Error("the README doesn't describe format version 1.0")
	}
	described := map[string]string{}
	for line := range strings.Lines(section) {
		if c := cells(line); len(c) == 3 && strings.HasPrefix(c[0], "`") {
			described[strings.Trim(c[0], "`")] = c[2]
		}
	}
	for _, f := range fileDefs {
		var want []string
		for _, c := range f.columns {
			typ := c.kind.String()
			if c.kind == kindNumber {
				typ = "number"
			}
			s := "`" + c.name + "` " + typ
			if c.nullable {
				s += "?"
			}
			if c.when != nil {
				s += " (allocation runs only)" // the only condition there is
			}
			if c.mayOmit {
				s += " (may be left out)"
			}
			want = append(want, s)
		}
		switch {
		case f.contributions:
			want = append(want, "then a number? for each variable")
		case f.variables != nil:
			want = append(want, "then a value? for each run-made variable")
		}
		if got := described[f.name]; got != strings.Join(want, ", ") {
			t.Errorf("%s:\nREADME %s\nformat %s", f.name, got, strings.Join(want, ", "))
		}
		delete(described, f.name)
	}
	for name := range described {
		t.Errorf("the README describes %s, which isn't in the format", name)
	}
}

// The README's sample run passes the check, and has every file but allocations.
func TestREADMESampleRun(t *testing.T) {
	types := map[string]arrow.DataType{}
	for _, f := range fileDefs {
		for _, c := range f.columns {
			switch c.kind {
			case kindID, kindText:
				types[c.name] = textType
			case kindInt32:
				types[c.name] = intType
			case kindBoolean:
				types[c.name] = boolType
			}
		}
	}
	x := newFixture()
	x.manifest, x.settings, x.run = "", "", map[string]*frame{}
	var name string // the file the next block or table is for
	var inJSON bool
	for line := range strings.Lines(readmeSection(t, "A sample run")) {
		c := cells(line)
		switch {
		case strings.HasPrefix(line, "```"):
			inJSON = strings.HasPrefix(line, "```json")
		case inJSON && name == fileManifest:
			x.manifest += line
		case inJSON && name == fileSettings:
			x.settings += line
		case c == nil:
			if strings.HasPrefix(line, "`") {
				name, _, _ = strings.Cut(line[1:], "`")
			}
		case x.run[name] == nil:
			var columns []arrow.Field
			for _, column := range c {
				typ := types[column]
				if typ == nil {
					typ = floatType
				}
				columns = append(columns, field(column, typ))
			}
			x.run[name] = newFrame(columns...)
		case strings.HasPrefix(c[0], "---"):
		default:
			var row []any
			for i, s := range c {
				var v any
				var err error
				switch typ := x.run[name].columns[i].Type; {
				case s == "":
				case typ == textType:
					v = s
				case typ == intType:
					v, err = strconv.Atoi(s)
				case typ == boolType:
					v, err = strconv.ParseBool(s)
				default:
					v, err = strconv.ParseFloat(s, 64)
				}
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				row = append(row, v)
			}
			x.run[name].add(row...)
		}
	}
	if len(x.run) != len(fileDefs)-1 || x.run[fileAllocations] != nil {
		t.Errorf("the sample has %d Parquet files; want every one but allocations", len(x.run))
	}
	r, found := x.check(t)
	if found != nil {
		t.Fatalf("the sample run is refused: %v", describe(found))
	}
	g := r.Groups[0]
	if g.Parcels != 3 || g.Sales != 3 || g.ParcelGaps.LargestRatio != 0 || g.SaleGaps.LargestRatio != 0 {
		t.Errorf("the sample's group is %+v, with gaps %+v and %+v", g, g.ParcelGaps, g.SaleGaps)
	}
}

package datasetexport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/civil-labs/civil-os/internal/testutil"
)

// The public README describes the files and columns, which are a contract. Its
// table must match what the exporter writes.
func TestREADMEDescribesEveryColumn(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(testutil.RepoRoot(), "api/proto/public/README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n### Files and columns\n")
	if !ok {
		t.Fatal("the README has no Files and columns section")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	if !strings.Contains(section, "schema version `"+SchemaVersion+"`") {
		t.Errorf("the README doesn't describe schema version %s", SchemaVersion)
	}
	described := map[string]string{}
	for line := range strings.Lines(section) {
		if cells := strings.Split(line, "|"); len(cells) == 5 && strings.HasPrefix(cells[1], " `") {
			name, _, _ := strings.Cut(strings.TrimPrefix(cells[1], " `"), "`")
			described[name] = strings.TrimSpace(cells[3])
		}
	}
	for _, f := range files {
		var want []string
		for _, c := range f.columns {
			s := "`" + c.name + "` " + c.typ.String()
			if c.nullable {
				s += "?"
			}
			want = append(want, s)
		}
		if f.properties != "" {
			want = append(want, "then `properties.*`")
		}
		if got := described[f.name]; got != strings.Join(want, ", ") {
			t.Errorf("%s:\nREADME %s\nfile   %s", f.name, got, strings.Join(want, ", "))
		}
		delete(described, f.name)
	}
	for name := range described {
		t.Errorf("the README describes %s, which the exporter doesn't write", name)
	}
}

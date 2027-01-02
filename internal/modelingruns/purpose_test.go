package modelingruns

import (
	"slices"
	"strings"
	"testing"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
)

// The API names every file of the format, and nothing else.
func TestFileNamesMatchTheAPI(t *testing.T) {
	want := append([]string{fileManifest, fileSettings}, fileNames()...)
	var got []string
	for number := range modelingv1.ModelingRunFileName_name {
		n := modelingv1.ModelingRunFileName(number)
		name := FileName(n)
		if number == 0 {
			if name != "" {
				t.Errorf("UNSPECIFIED is named %q", name)
			}
			continue
		}
		got = append(got, name)
		if back, ok := FileNameValue(name); !ok || back != n {
			t.Errorf("%s reads back as %v, %v", name, back, ok)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the API has %v\nthe format %v", got, want)
	}
	for _, name := range []string{"", "unspecified", "Sales", "parcels"} {
		if n, ok := FileNameValue(name); ok {
			t.Errorf("%q is %v", name, n)
		}
	}
	if FileName(99) != "" {
		t.Errorf("an unknown value is named %q", FileName(99))
	}
}

// The API names every kind, method and ensemble the manifest may have.
func TestManifestValuesMatchTheAPI(t *testing.T) {
	for _, s := range []string{ValueKindProperty, ValueKindLand} {
		if n, ok := enumValue(modelingv1.ModelingRunValueKind(0), valueKindPrefix, s); !ok || ValueKindText(modelingv1.ModelingRunValueKind(n)) != s {
			t.Errorf("value kind %s is %d, %v", s, n, ok)
		}
	}
	for _, s := range []string{LandMethodVacantSales, LandMethodBuildingsZeroed, LandMethodResidual, LandMethodAllocation, LandMethodOther} {
		if _, ok := enumValue(modelingv1.ModelingLandMethod(0), landMethodPrefix, s); !ok {
			t.Errorf("no land method %s", s)
		}
	}
	for _, s := range []string{EnsembleMedian, EnsembleMean, EnsembleLocal, EnsembleOther} {
		if _, ok := enumValue(modelingv1.ModelingEnsemble(0), ensemblePrefix, s); !ok {
			t.Errorf("no ensemble %s", s)
		}
	}
}

// Problems found before the check lead the list, and count towards its limit.
func TestCheckListsKnownProblemsFirst(t *testing.T) {
	x := newFixture()
	x.settings = `[]`
	m := mustParse(t, x.manifest)
	known := []Problem{{Field: "manifest.revises_id", Message: "is no run"}}
	r, found, err := Check(t.Context(), m, x.files(t), x.openDataset(t), known)
	if err != nil || r != nil {
		t.Fatalf("result %v, %v", r, err)
	}
	wantProblems(t, found, "manifest.revises_id: is no run", "settings: must be a JSON object")

	_, found, err = Check(t.Context(), m, x.files(t), x.openDataset(t), slices.Repeat(known, maxProblems))
	if err != nil || len(found) != maxProblems+1 || !strings.HasPrefix(found[maxProblems].Message, "1 more problem") {
		t.Errorf("%d problems, %v; want the limit and how many more", len(found), err)
	}
}

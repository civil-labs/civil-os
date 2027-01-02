package modelingruns

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const propertyManifest = `{
  "format": "civil-os.modeling-run",
  "format_version": "1.0",
  "dataset_id": "3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10",
  "revises_id": null,
  "value_kind": "property",
  "property_run_id": null,
  "land_method": null,
  "land_method_description": null,
  "valuation_date": "2026-01-01",
  "tool": {"name": "Fixture tool", "version": "0.2.0"},
  "notes": "Second pass.",
  "model_groups": [
    {"id": "houses", "name": "Houses", "models": ["gbm", "mra", "multi_mra"], "ensemble": "median", "ensemble_description": null},
    {"id": "condos", "name": "Condos", "models": ["mra"], "ensemble": null}
  ],
  "variables": [
    {"name": "land_use", "label": "Land use", "type": "string", "field": {"source": "dataset", "name": "land_uses.name"}},
    {"name": "area_name", "label": "Area", "type": "string", "field": {"source": "dataset", "name": "neighborhoods.name",
     "neighborhood_definition_id": "7d1b0c5e-2222-4c55-9a53-0f6f5a3f9f10"}},
    {"name": "bldg_area_sq_m", "label": "Building area", "type": "number", "field": {"source": "run", "unit": "sq_m"},
     "description": "Sum of improvements.area_sq_m"}
  ]
}`

// landManifest is propertyManifest as a land run.
var landManifest = replace(propertyManifest,
	`"value_kind": "property"`, `"value_kind": "land"`,
	`"property_run_id": null`, `"property_run_id": "9a4c7a52-5d0e-4c55-9a53-0f6f5a3f9f10"`,
	`"land_method": null`, `"land_method": "vacant_sales"`)

// replace makes each replacement, in pairs, and panics if one isn't there.
func replace(s string, pairs ...string) string {
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(s, pairs[i]) != 1 {
			panic(fmt.Sprintf("%q is there %d times", pairs[i], strings.Count(s, pairs[i])))
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

func describe(found []Problem) []string {
	var out []string
	for _, p := range found {
		out = append(out, p.Field+": "+p.String())
	}
	return out
}

// wantProblems fails unless found is exactly the problems wanted, each given as
// the start of "field: message".
func wantProblems(t *testing.T, found []Problem, want ...string) {
	t.Helper()
	got := describe(found)
	ok := len(got) == len(want)
	for i := 0; ok && i < len(want); i++ {
		ok = strings.HasPrefix(got[i], want[i])
	}
	if !ok {
		t.Errorf("problems:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func mustParse(t testing.TB, manifest string) *Manifest {
	t.Helper()
	m, found := ParseManifest([]byte(manifest))
	if found != nil {
		t.Fatalf("manifest refused:\n  %s", strings.Join(describe(found), "\n  "))
	}
	return m
}

func TestParseManifest(t *testing.T) {
	m := mustParse(t, propertyManifest)
	if m.DatasetID.String() != "3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10" || m.RevisesID != nil ||
		m.ValueKind != ValueKindProperty || m.PropertyRunID != nil || m.LandMethod != nil ||
		m.ValuationDate.Format("2006-01-02T15:04:05Z07:00") != "2026-01-01T00:00:00Z" ||
		m.ToolName != "Fixture tool" || m.ToolVersion != "0.2.0" || *m.Notes != "Second pass." || m.FormatVersion != "1.0" {
		t.Errorf("parsed %+v", m)
	}
	houses, condos := m.ModelGroups[0], m.ModelGroups[1]
	if houses.Key != "houses" || houses.Name != "Houses" || !slices.Equal(houses.Models, []string{"gbm", "mra", "multi_mra"}) ||
		*houses.Ensemble != EnsembleMedian || houses.EnsembleDescription != nil || condos.Ensemble != nil {
		t.Errorf("parsed groups %+v", m.ModelGroups)
	}
	if !houses.weighted() || condos.weighted() {
		t.Error("only an ensemble has weights")
	}
	if run := m.runVariables(); len(run) != 1 || run[0].Name != "bldg_area_sq_m" || *run[0].Field.Unit != "sq_m" ||
		*run[0].Description != "Sum of improvements.area_sq_m" {
		t.Errorf("run-made variables %+v", run)
	}
	if f := m.Variables[1].Field; f.Name != "neighborhoods.name" || f.NeighborhoodDefinitionID == nil {
		t.Errorf("neighborhood field %+v", f)
	}

	land := mustParse(t, landManifest)
	if land.ValueKind != ValueKindLand || *land.LandMethod != LandMethodVacantSales ||
		land.PropertyRunID.String() != "9a4c7a52-5d0e-4c55-9a53-0f6f5a3f9f10" {
		t.Errorf("parsed %+v", land)
	}
}

func TestParseManifestAllows(t *testing.T) {
	for name, s := range map[string]string{
		"a run with no variables":       replace(propertyManifest, propertyManifest[strings.Index(propertyManifest, `"variables"`):], `"variables": []}`),
		"null keys left out":            replace(propertyManifest, `"revises_id": null,`, "", `"land_method": null,`, "", `"notes": "Second pass.",`, ""),
		"a revision":                    replace(propertyManifest, `"revises_id": null`, `"revises_id": "9a4c7a52-5d0e-4c55-9a53-0f6f5a3f9f10"`),
		"a leap day":                    replace(propertyManifest, "2026-01-01", "2028-02-29"),
		"a described mean":              replace(propertyManifest, `"median", "ensemble_description": null`, `"mean", "ensemble_description": "50/30/20"`),
		"a described other":             replace(propertyManifest, `"median", "ensemble_description": null`, `"other", "ensemble_description": "Stacked"`),
		"a land run alone":              replace(landManifest, `"property_run_id": "9a4c7a52-5d0e-4c55-9a53-0f6f5a3f9f10"`, `"property_run_id": null`),
		"a described allocation":        replace(landManifest, `"vacant_sales"`, `"allocation"`, `"land_method_description": null`, `"land_method_description": "Medians"`),
		"a described residual":          replace(landManifest, `"vacant_sales"`, `"residual"`, `"land_method_description": null`, `"land_method_description": "How"`),
		"a run-made value with no unit": replace(propertyManifest, `"source": "run", "unit": "sq_m"`, `"source": "run"`),
	} {
		t.Run(name, func(t *testing.T) { mustParse(t, s) })
	}
}

func TestParseManifestRefuses(t *testing.T) {
	const (
		p      = propertyManifest
		median = `"ensemble": "median", "ensemble_description": null`
		models = `["gbm", "mra", "multi_mra"]`
		id     = `"3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10"`
		group0 = "manifest.model_groups[0]"
		var0   = "manifest.variables[0]"
		var1   = "manifest.variables[1]"
		var2   = "manifest.variables[2]"
	)
	l := landManifest
	for _, c := range []struct {
		name, manifest string
		want           []string
	}{
		{"not JSON", p[:len(p)-1], []string{"manifest: isn't valid JSON"}},
		{"two values", p + "{}", []string{"manifest: isn't valid JSON"}},
		{"not UTF-8", replace(p, "Second", "\xff"), []string{"manifest: isn't valid UTF-8"}},
		{"deeply nested", strings.Repeat("[", 100_000), []string{"manifest: isn't valid JSON"}},
		{"a list", `[]`, []string{"manifest: must be an object"}},
		{"too large", p + strings.Repeat(" ", MaxManifestSize), []string{"manifest: is over 1048576 bytes"}},
		{"another format", replace(p, "civil-os.modeling-run", "civil-os.input-set"), []string{`manifest.format: is "civil-os.input-set"`}},
		{"an unknown version", replace(p, `"1.0"`, `"1.1"`, `"notes"`, `"comments"`), []string{`manifest.format_version: is "1.1"; it must be one of 1.0`}},
		{"no version", replace(p, `"format_version": "1.0",`, ""), []string{"manifest.format_version: is required"}},

		{"an unknown key", replace(p, `"notes"`, `"note"`), []string{`manifest: has an unknown key "note"`}},
		{"a key in another case", replace(p, `"notes"`, `"Notes"`), []string{`manifest: has an unknown key "Notes"`}},
		{"a repeated key", replace(p, `"notes"`, `"value_kind": "property", "notes"`), []string{"manifest.value_kind: is given more than once"}},
		{"an unknown key in a group", replace(p, `"name": "Houses"`, `"name": "Houses", "x": 1`), []string{group0 + `: has an unknown key "x"`}},
		{"an unknown key in a field", replace(p, `"unit": "sq_m"`, `"units": "sq_m"`), []string{var2 + `.field: has an unknown key "units"`}},
		{"an unknown key in the tool", replace(p, `"version": "0.2.0"`, `"version": "0.2.0", "url": ""`), []string{`manifest.tool: has an unknown key "url"`}},

		{"no dataset", replace(p, id, "null"), []string{"manifest.dataset_id: is required"}},
		{"an upper-case ID", replace(p, id, strings.ToUpper(id)), []string{"manifest.dataset_id: must be an ID"}},
		{"an ID with no hyphens", replace(p, id, strings.ReplaceAll(id, "-", "")), []string{"manifest.dataset_id: must be an ID"}},
		{"an ID in braces", replace(p, id, `"{3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10}"`), []string{"manifest.dataset_id: must be an ID"}},
		{"a number for an ID", replace(p, `"revises_id": null`, `"revises_id": 7`), []string{"manifest.revises_id: must be an ID"}},

		{"an unknown kind", replace(p, `"value_kind": "property"`, `"value_kind": "building"`), []string{`manifest.value_kind: is "building"; it must be one of property, land`}},
		{"land keys in a property run", replace(l, `"value_kind": "land"`, `"value_kind": "property"`, `"land_method_description": null`, `"land_method_description": "x"`),
			[]string{"manifest.property_run_id: must be null", "manifest.land_method: must be null", "manifest.land_method_description: must be null"}},
		{"no land method", replace(l, `"vacant_sales"`, "null"), []string{"manifest.land_method: is required"}},
		{"an unknown land method", replace(l, `"vacant_sales"`, `"guess"`), []string{`manifest.land_method: is "guess"`}},
		{"an allocation with no description", replace(l, `"vacant_sales"`, `"allocation"`), []string{"manifest.land_method_description: is required when land_method is allocation"}},
		{"another method with no description", replace(l, `"vacant_sales"`, `"other"`), []string{"manifest.land_method_description: is required when land_method is other"}},

		{"no date", replace(p, `"2026-01-01"`, "null"), []string{"manifest.valuation_date: is required"}},
		{"a date that isn't real", replace(p, "2026-01-01", "2026-02-29"), []string{"manifest.valuation_date: is"}},
		{"a date with a time", replace(p, "2026-01-01", "2026-01-01T00:00:00Z"), []string{"manifest.valuation_date: is"}},
		{"a short date", replace(p, "2026-01-01", "2026-1-1"), []string{"manifest.valuation_date: is"}},
		{"a date in year 0", replace(p, "2026-01-01", "0000-01-01"), []string{"manifest.valuation_date: is"}},

		{"no tool", replace(p, `{"name": "Fixture tool", "version": "0.2.0"}`, "null"), []string{"manifest.tool: must be an object"}},
		{"no tool version", replace(p, `, "version": "0.2.0"`, ""), []string{"manifest.tool.version: is required"}},
		{"empty notes", replace(p, `"Second pass."`, `" "`), []string{"manifest.notes: is empty"}},
		{"a null character", replace(p, `"Second pass."`, `"a\u0000b"`), []string{"manifest.notes: has a null character"}},
		{"a number for notes", replace(p, `"Second pass."`, `7`), []string{"manifest.notes: must be text or null"}},

		{"no groups", replace(p, p[strings.Index(p, `"model_groups"`):strings.Index(p, `"variables"`)], `"model_groups": [], `), []string{"manifest.model_groups: has no groups"}},
		{"groups that aren't a list", replace(p, p[strings.Index(p, `"model_groups"`):strings.Index(p, `"variables"`)], `"model_groups": {}, `), []string{"manifest.model_groups: must be a list"}},
		{"two groups with one ID", replace(p, `"id": "condos"`, `"id": "houses"`), []string{`manifest.model_groups[1].id: is "houses", which another group has`}},
		{"a group with no name", replace(p, `"name": "Houses", `, ""), []string{group0 + ".name: is required"}},
		{"no models", replace(p, models, `[]`), []string{group0 + ".models: has no models"}},
		{"a model listed twice", replace(p, models, `["gbm", "gbm"]`), []string{group0 + `.models[1]: is "gbm", which is already listed`}},
		{"a model with no name", replace(p, models, `["gbm", ""]`), []string{group0 + ".models[1]: must be the name of a model"}},
		{"an ensemble of one", replace(p, models, `["gbm"]`), []string{group0 + ".ensemble: must be null"}},
		{"models not combined", replace(p, median, `"ensemble": null`), []string{group0 + ".ensemble: is required"}},
		{"an unknown ensemble", replace(p, `"median"`, `"stack"`), []string{group0 + `.ensemble: is "stack"; it must be one of median, mean, local, other`}},
		{"another ensemble with no description", replace(p, `"median"`, `"other"`), []string{group0 + ".ensemble_description: is required"}},

		{"a variable in capitals", replace(p, `"name": "land_use"`, `"name": "Land_use"`), []string{var0 + `.name: is "Land_use"; it must be lower-case`}},
		{"a long variable name", replace(p, `"name": "land_use"`, `"name": "`+strings.Repeat("a", 64)+`"`), []string{var0 + ".name: is"}},
		{"a variable named as a column", replace(p, `"name": "land_use"`, `"name": "base_value"`), []string{var0 + `.name: is "base_value", which is another column's name`}},
		{"two variables with one name", replace(p, `"name": "area_name"`, `"name": "land_use"`), []string{var1 + `.name: is "land_use", which another variable has`}},
		{"no label", replace(p, `"label": "Land use", `, ""), []string{var0 + ".label: is required"}},
		{"an unknown type", replace(p, `"type": "number"`, `"type": "integer"`), []string{var2 + `.type: is "integer"`}},
		{"no field", replace(p, `"field": {"source": "run", "unit": "sq_m"},`, ""), []string{var2 + ".field: must be an object"}},
		{"an unknown source", replace(p, `"source": "run"`, `"source": "set"`), []string{var2 + `.field.source: is "set"`}},
		{"a run-made value with no description", replace(p, `"Sum of improvements.area_sq_m"`, "null"), []string{var2 + ".description: is required"}},
		{"a run-made value with a dataset field", replace(p, `"unit": "sq_m"`, `"name": "parcels.depth_m"`), []string{var2 + ".field.name: is only for a dataset field"}},
		{"a dataset field with a unit", replace(p, `"name": "land_uses.name"`, `"name": "land_uses.name", "unit": "x"`), []string{var0 + ".field.unit: is only for values the run made"}},
		{"a dataset field with no name", replace(p, `"source": "dataset", "name": "land_uses.name"`, `"source": "dataset"`), []string{var0 + ".field.name: is required"}},
		{"a neighborhood with no definition", replace(p, `"7d1b0c5e-2222-4c55-9a53-0f6f5a3f9f10"`, "null"), []string{var1 + ".field.neighborhood_definition_id: is required"}},
		{"a definition for a land use", replace(p, `"name": "land_uses.name"`, `"name": "land_uses.name", "neighborhood_definition_id": `+id),
			[]string{var0 + ".field.neighborhood_definition_id: is only for a column of neighborhoods"}},

		{"several problems", replace(p, `"notes"`, `"note"`, `"Houses"`, `7`, `"median"`, `"stack"`),
			[]string{`manifest: has an unknown key "note"`, group0 + ".name: must be text", group0 + ".ensemble: is"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, found := ParseManifest([]byte(c.manifest))
			if m != nil {
				t.Error("returned a manifest")
			}
			wantProblems(t, found, c.want...)
		})
	}
}

func TestProblemLimits(t *testing.T) {
	p := &problems{}
	for i := range maxProblems + 7 {
		p.add("f", "problem %d", i)
	}
	got := p.all()
	if len(got) != maxProblems+1 || got[maxProblems-1].Message != "problem 99" || got[maxProblems].Field != "" ||
		got[maxProblems].Message != "7 more problems aren't listed" {
		t.Errorf("%d problems, ending %+v", len(got), got[len(got)-2:])
	}

	p = &problems{}
	none, one, many := p.tally("a", "none"), p.tally("b", "one"), p.tally("c", "many")
	_ = none
	for i := range 7 {
		many.row(func() string { return fmt.Sprint(i) })
	}
	one.row(func() string { return "x" })
	if got := describe(p.all()); !slices.Equal(got, []string{"c: many (7 rows: 0, 1, 2, 3, 4, ...)", "b: one (1 row: x)"}) {
		t.Errorf("tallies: %q", got)
	}
	if (&problems{}).all() != nil {
		t.Error("no problems isn't nil")
	}
}

func TestCheckFiles(t *testing.T) {
	property, land := mustParse(t, propertyManifest), mustParse(t, landManifest)
	allocation := mustParse(t, replace(landManifest, `"vacant_sales"`, `"allocation"`, `"land_method_description": null`, `"land_method_description": "x"`))
	stacked := mustParse(t, replace(propertyManifest, `"median", "ensemble_description": null`, `"other", "ensemble_description": "Stacked"`))
	plain := mustParse(t, replace(propertyManifest, propertyManifest[strings.Index(propertyManifest, `"variables"`):], `"variables": []}`))
	base := []string{fileManifest, fileSettings, filePredictions, fileSales}
	with := func(more ...string) []string { return append(slices.Clone(base), more...) }

	for _, c := range []struct {
		name  string
		m     *Manifest
		files []string
		want  []string
	}{
		{"everything", property, with(fileParcelFeatures, fileSaleFeatures, fileContributionsParcel, fileContributionsSale, fileParcelWeights, fileSaleWeights), nil},
		{"no contributions", property, with(fileParcelFeatures), nil},
		{"no contributions or variables", plain, base, nil},
		{"only the sales' contributions", property, with(fileParcelFeatures, fileSaleFeatures, fileContributionsSale, fileSaleWeights), nil},
		{"stacked", stacked, with(fileParcelFeatures, fileContributionsParcel), nil},
		{"allocation", allocation, with(fileParcelFeatures, fileAllocations), nil},
		{"nothing", property, nil, []string{"manifest: is missing", "settings: is missing", "predictions: is missing", "sales: is missing", "parcel_features: is missing"}},
		{"no conditional files", property, with(fileContributionsParcel, fileContributionsSale),
			[]string{"parcel_features: is missing: a variable", "sale_features: is missing", "parcel_model_weights: is missing", "sale_model_weights: is missing"}},
		{"sale features with no contributions", property, with(fileParcelFeatures, fileSaleFeatures), []string{"sale_features: isn't a file this run"}},
		{"weights with no contributions", property, with(fileParcelFeatures, fileParcelWeights), []string{"parcel_model_weights: isn't a file this run"}},
		{"weights of a stack", stacked, with(fileParcelFeatures, fileContributionsParcel, fileParcelWeights), []string{"parcel_model_weights: isn't a file this run"}},
		{"allocations of another method", land, with(fileParcelFeatures, fileAllocations), []string{"allocations: isn't a file this run"}},
		{"no allocations", allocation, with(fileParcelFeatures), []string{"allocations: is missing: land_method"}},
		{"features nothing needs", plain, with(fileParcelFeatures), []string{"parcel_features: isn't a file this run"}},
		{"contributions of no variables", plain, with(fileContributionsParcel, fileParcelWeights), []string{"manifest.variables: is empty"}},
		{"an unknown file", plain, with("readme"), []string{"readme: isn't a file this run"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &problems{}
			p.checkFiles(c.m, func(name string) bool { return slices.Contains(c.files, name) }, c.files)
			wantProblems(t, p.all(), c.want...)
		})
	}
}

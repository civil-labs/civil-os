package modelingruns

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	format        = "civil-os.modeling-run"
	formatVersion = "1.0"

	// MaxManifestSize and MaxSettingsSize are the JSON files' limits in bytes.
	MaxManifestSize = 1 << 20
	MaxSettingsSize = 10 << 20
)

// What a run's values are for.
const (
	ValueKindProperty = "property"
	ValueKindLand     = "land"
)

// How a land run valued the land.
const (
	LandMethodVacantSales     = "vacant_sales"
	LandMethodBuildingsZeroed = "buildings_zeroed"
	LandMethodResidual        = "residual"
	LandMethodAllocation      = "allocation"
	LandMethodOther           = "other"
)

// How a group's models were combined.
const (
	EnsembleMedian = "median"
	EnsembleMean   = "mean"
	EnsembleLocal  = "local"
	EnsembleOther  = "other"
)

// Variable types.
const (
	TypeNumber  = "number"
	TypeBoolean = "boolean"
	TypeString  = "string"
)

// Where a variable's values are.
const (
	SourceDataset = "dataset"
	SourceRun     = "run"
)

// Manifest is a run's manifest.json.
type Manifest struct {
	FormatVersion         string
	DatasetID             uuid.UUID
	RevisesID             *uuid.UUID
	ValueKind             string
	PropertyRunID         *uuid.UUID
	LandMethod            *string
	LandMethodDescription *string
	// ValuationDate is midnight UTC on the date.
	ValuationDate time.Time
	ToolName      string
	ToolVersion   string
	Notes         *string
	ModelGroups   []ModelGroup
	Variables     []Variable
}

// ModelGroup is a set of parcels valued by the same models.
type ModelGroup struct {
	// Key is the group's ID in the run's files.
	Key                 string
	Name                string
	Models              []string
	Ensemble            *string
	EnsembleDescription *string
}

// weighted reports whether each of the group's rows has its models' weights.
func (g ModelGroup) weighted() bool {
	return g.Ensemble != nil && *g.Ensemble != EnsembleOther
}

// Variable is one variable of the final models.
type Variable struct {
	Name        string
	Label       string
	Type        string
	Field       Field
	Description *string
}

// Field is where a variable's values are.
type Field struct {
	Source string
	// Name is the dataset field, as <file>.<column>. Source dataset only.
	Name string
	// Unit is the values' unit. Source run only.
	Unit *string
	// NeighborhoodDefinitionID says which of the parcel's neighborhoods a
	// column of neighborhoods is for.
	NeighborhoodDefinitionID *uuid.UUID
}

func (m *Manifest) isLand() bool { return m.ValueKind == ValueKindLand }

func (m *Manifest) landMethodIs(methods ...string) bool {
	return m.LandMethod != nil && slices.Contains(methods, *m.LandMethod)
}

// runVariables are the variables whose values are in the features files.
func (m *Manifest) runVariables() []Variable {
	var out []Variable
	for _, v := range m.Variables {
		if v.Field.Source == SourceRun {
			out = append(out, v)
		}
	}
	return out
}

func (m *Manifest) anyWeighted() bool {
	return slices.ContainsFunc(m.ModelGroups, ModelGroup.weighted)
}

var variableName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// ParseManifest reads a manifest and checks every rule that needs nothing but
// the manifest. It returns nil and the problems if there are any.
func ParseManifest(data []byte) (*Manifest, []Problem) {
	p := &problems{}
	m := parseManifest(p, data)
	if found := p.all(); len(found) > 0 {
		return nil, found
	}
	return m, nil
}

func parseManifest(p *problems, data []byte) *Manifest {
	const path = fileManifest
	if len(data) > MaxManifestSize {
		p.add(path, "is over %d bytes", MaxManifestSize)
		return nil
	}
	v, err := parseJSON(data)
	if err != nil {
		p.add(path, "%v", err)
		return nil
	}
	// Another format, or another version of this one, has its own keys.
	if !knownFormat(p, v) {
		return nil
	}
	f, _ := p.fields(v, path, "format", "format_version", "dataset_id", "revises_id", "value_kind",
		"property_run_id", "land_method", "land_method_description", "valuation_date", "tool", "notes",
		"model_groups", "variables")

	m := &Manifest{FormatVersion: formatVersion}
	if id := f.id("dataset_id"); id != nil {
		m.DatasetID = *id
	} else if f.values["dataset_id"] == nil {
		p.add(f.at("dataset_id"), "is required")
	}
	m.RevisesID = f.id("revises_id")
	m.Notes, _ = f.optionalText("notes")
	m.parseKind(f)
	if s, ok := f.text("valuation_date"); ok {
		// Parse alone would take 2026-1-1.
		if m.ValuationDate, err = time.Parse(time.DateOnly, s); err != nil || m.ValuationDate.Format(time.DateOnly) != s ||
			m.ValuationDate.Year() == 0 {
			p.add(f.at("valuation_date"), "is %q; it must be a real date, written YYYY-MM-DD", clip(s))
		}
	}
	if tool, ok := p.fields(f.values["tool"], f.at("tool"), "name", "version"); ok {
		m.ToolName, _ = tool.text("name")
		m.ToolVersion, _ = tool.text("version")
	}
	m.parseGroups(f)
	m.parseVariables(f)
	return m
}

// knownFormat checks the format and its version before any other key.
func knownFormat(p *problems, v any) bool {
	obj, ok := v.(jsonObject)
	if !ok {
		p.add(fileManifest, "must be an object")
		return false
	}
	f := jsonFields{p: p, path: fileManifest, values: map[string]any{}}
	for _, m := range obj {
		f.values[m.key] = m.value
	}
	_, isFormat := f.oneOf("format", format)
	_, isVersion := f.oneOf("format_version", formatVersion)
	return isFormat && isVersion
}

// parseKind reads the value kind and the keys that depend on it.
func (m *Manifest) parseKind(f jsonFields) {
	kind, known := f.oneOf("value_kind", ValueKindProperty, ValueKindLand)
	m.ValueKind = kind
	m.PropertyRunID = f.id("property_run_id")
	m.LandMethodDescription, _ = f.optionalText("land_method_description")
	if !known {
		return
	}
	if kind == ValueKindProperty {
		for _, key := range []string{"property_run_id", "land_method", "land_method_description"} {
			if f.values[key] != nil {
				f.p.add(f.at(key), "must be null for a property run")
			}
		}
		return
	}
	method, ok := f.oneOf("land_method", LandMethodVacantSales, LandMethodBuildingsZeroed, LandMethodResidual,
		LandMethodAllocation, LandMethodOther)
	if !ok {
		return
	}
	m.LandMethod = &method
	if m.landMethodIs(LandMethodAllocation, LandMethodOther) && f.values["land_method_description"] == nil {
		f.p.add(f.at("land_method_description"), "is required when land_method is %s", method)
	}
}

func (m *Manifest) parseGroups(f jsonFields) {
	list, ok := f.array("model_groups")
	if ok && len(list) == 0 {
		f.p.add(f.at("model_groups"), "has no groups")
	}
	seen := map[string]bool{}
	for i, v := range list {
		g, ok := f.p.fields(v, fmt.Sprintf("%s[%d]", f.at("model_groups"), i),
			"id", "name", "models", "ensemble", "ensemble_description")
		if !ok {
			continue
		}
		var group ModelGroup
		if group.Key, ok = g.text("id"); ok {
			if seen[group.Key] {
				f.p.add(g.at("id"), "is %q, which another group has", clip(group.Key))
			}
			seen[group.Key] = true
		}
		group.Name, _ = g.text("name")
		group.parseModels(g)
		m.ModelGroups = append(m.ModelGroups, group)
	}
}

// parseModels reads a group's models and how they were combined.
func (group *ModelGroup) parseModels(g jsonFields) {
	group.EnsembleDescription, _ = g.optionalText("ensemble_description")
	list, ok := g.array("models")
	if !ok {
		return
	}
	if len(list) == 0 {
		g.p.add(g.at("models"), "has no models")
		return
	}
	for i, v := range list {
		name, isText := v.(string)
		at := fmt.Sprintf("%s[%d]", g.at("models"), i)
		switch {
		case !isText || strings.TrimSpace(name) == "" || strings.ContainsRune(name, 0):
			g.p.add(at, "must be the name of a model")
		case slices.Contains(group.Models, name):
			g.p.add(at, "is %q, which is already listed", clip(name))
		}
		group.Models = append(group.Models, name)
	}
	if len(list) == 1 {
		for _, key := range []string{"ensemble", "ensemble_description"} {
			if g.values[key] != nil {
				g.p.add(g.at(key), "must be null for a group with one model")
			}
		}
		return
	}
	ensemble, ok := g.oneOf("ensemble", EnsembleMedian, EnsembleMean, EnsembleLocal, EnsembleOther)
	if !ok {
		return
	}
	group.Ensemble = &ensemble
	if ensemble == EnsembleOther && g.values["ensemble_description"] == nil {
		g.p.add(g.at("ensemble_description"), "is required when ensemble is %s", EnsembleOther)
	}
}

func (m *Manifest) parseVariables(f jsonFields) {
	list, _ := f.array("variables")
	seen := map[string]bool{}
	for i, v := range list {
		x, ok := f.p.fields(v, fmt.Sprintf("%s[%d]", f.at("variables"), i),
			"name", "label", "type", "field", "description")
		if !ok {
			continue
		}
		var variable Variable
		if variable.Name, ok = x.text("name"); ok {
			switch {
			case !variableName.MatchString(variable.Name):
				f.p.add(x.at("name"), "is %q; it must be lower-case letters, digits and underscores, starting with a letter, up to 63 characters",
					clip(variable.Name))
			case reservedColumns[variable.Name]:
				f.p.add(x.at("name"), "is %q, which is another column's name in this format", variable.Name)
			case seen[variable.Name]:
				f.p.add(x.at("name"), "is %q, which another variable has", variable.Name)
			}
			seen[variable.Name] = true
		}
		variable.Label, _ = x.text("label")
		variable.Type, _ = x.oneOf("type", TypeNumber, TypeBoolean, TypeString)
		variable.Description, _ = x.optionalText("description")
		variable.Field.parse(x)
		if variable.Field.Source == SourceRun && x.values["description"] == nil {
			f.p.add(x.at("description"), "is required when the field's source is %s", SourceRun)
		}
		m.Variables = append(m.Variables, variable)
	}
}

func (field *Field) parse(x jsonFields) {
	f, ok := x.p.fields(x.values["field"], x.at("field"), "source", "name", "unit", "neighborhood_definition_id")
	if !ok {
		return
	}
	field.Source, ok = f.oneOf("source", SourceDataset, SourceRun)
	if !ok {
		return
	}
	notFor := func(key, what string) {
		if f.values[key] != nil {
			f.p.add(f.at(key), "is only for %s", what)
		}
	}
	if field.Source == SourceRun {
		field.Unit, _ = f.optionalText("unit")
		notFor("name", "a dataset field")
		notFor("neighborhood_definition_id", "a column of neighborhoods")
		return
	}
	notFor("unit", "values the run made")
	if field.Name, ok = f.text("name"); !ok {
		return
	}
	if !strings.HasPrefix(field.Name, "neighborhoods.") {
		notFor("neighborhood_definition_id", "a column of neighborhoods")
		return
	}
	field.NeighborhoodDefinitionID = f.id("neighborhood_definition_id")
	if f.values["neighborhood_definition_id"] == nil {
		f.p.add(f.at("neighborhood_definition_id"), "is required for a column of neighborhoods")
	}
}

// id reads a civil-os public ID, or null.
func (f jsonFields) id(key string) *uuid.UUID {
	v := f.values[key]
	if v == nil {
		return nil
	}
	s, _ := v.(string)
	id, ok := parseID([]byte(s))
	if !ok {
		f.p.add(f.at(key), "must be an ID: a lower-case UUID with hyphens")
		return nil
	}
	return &id
}

// parseID reads a lower-case UUID with hyphens. uuid.Parse alone takes other
// spellings too.
func parseID(s []byte) (uuid.UUID, bool) {
	if len(s) != 36 {
		return uuid.UUID{}, false
	}
	for _, c := range s {
		if c >= 'A' && c <= 'F' {
			return uuid.UUID{}, false
		}
	}
	id, err := uuid.ParseBytes(s)
	return id, err == nil
}

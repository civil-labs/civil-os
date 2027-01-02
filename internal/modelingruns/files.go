package modelingruns

import (
	"slices"
)

// The run's files, without their extensions.
const (
	fileManifest            = "manifest"
	fileSettings            = "settings"
	filePredictions         = "predictions"
	fileSales               = "sales"
	fileContributionsParcel = "contributions_parcels"
	fileContributionsSale   = "contributions_sales"
	fileParcelFeatures      = "parcel_features"
	fileSaleFeatures        = "sale_features"
	fileParcelWeights       = "parcel_model_weights"
	fileSaleWeights         = "sale_model_weights"
	fileAllocations         = "allocations"
)

// columnKind is what a column holds.
type columnKind int

const (
	kindID columnKind = iota
	kindText
	kindNumber
	kindInt32
	kindBoolean
)

// String is the kind as the spec and messages name it.
func (k columnKind) String() string {
	switch k {
	case kindID, kindText:
		return "string"
	case kindNumber:
		return "float, double or decimal"
	case kindInt32:
		return "int32"
	case kindBoolean:
		return "boolean"
	}
	return "unknown"
}

// columnDef is a column of a run's file.
type columnDef struct {
	name string
	kind columnKind
	// nullable columns may hold nulls.
	nullable bool
	// when, if set, says which runs the column is for. Other runs can't have it.
	when func(*Manifest) bool
	// mayOmit columns may be left out.
	mayOmit bool
}

// fileDef is one Parquet file of a run.
type fileDef struct {
	name    string
	columns []columnDef
	// variables says which of the run's variables have a column here, after
	// columns.
	variables func(*Manifest) []Variable
	// contributions columns hold money for every variable, and null where the
	// variable isn't in the group's models. Otherwise a variable's column holds
	// its values.
	contributions bool
}

func allVariables(m *Manifest) []Variable { return m.Variables }

func isAllocation(m *Manifest) bool { return m.landMethodIs(LandMethodAllocation) }

// fileDefs is every Parquet file of the format
// (docs/archive/modeling-runs/spec.md, The files).
var fileDefs = []fileDef{
	{name: filePredictions, columns: []columnDef{
		{name: "parcel_id", kind: kindID},
		{name: "model_group", kind: kindText},
		{name: "value", kind: kindNumber},
		{name: "allocation_area", kind: kindText, when: isAllocation},
	}},
	{name: fileSales, columns: []columnDef{
		{name: "sale_id", kind: kindID},
		{name: "model_group", kind: kindText},
		{name: "adjusted_price", kind: kindNumber, nullable: true},
		{name: "fold", kind: kindInt32, nullable: true},
		{name: "held_out_value", kind: kindNumber, nullable: true, mayOmit: true},
		{name: "in_ratio_study", kind: kindBoolean},
		{name: "is_vacant", kind: kindBoolean},
	}},
	{name: fileAllocations, columns: []columnDef{
		{name: "allocation_area", kind: kindText},
		{name: "land_share", kind: kindNumber},
		{name: "typical_value", kind: kindNumber},
		{name: "typical_land_area_sq_m", kind: kindNumber},
	}},
	{name: fileContributionsParcel, contributions: true, variables: allVariables, columns: []columnDef{
		{name: "parcel_id", kind: kindID},
		{name: "base_value", kind: kindNumber},
	}},
	{name: fileContributionsSale, contributions: true, variables: allVariables, columns: []columnDef{
		{name: "sale_id", kind: kindID},
		{name: "base_value", kind: kindNumber},
		{name: "prediction", kind: kindNumber},
	}},
	{name: fileParcelFeatures, variables: (*Manifest).runVariables, columns: []columnDef{
		{name: "parcel_id", kind: kindID},
	}},
	{name: fileSaleFeatures, variables: (*Manifest).runVariables, columns: []columnDef{
		{name: "sale_id", kind: kindID},
	}},
	{name: fileParcelWeights, columns: []columnDef{
		{name: "parcel_id", kind: kindID},
		{name: "model", kind: kindText},
		{name: "weight", kind: kindNumber},
	}},
	{name: fileSaleWeights, columns: []columnDef{
		{name: "sale_id", kind: kindID},
		{name: "model", kind: kindText},
		{name: "weight", kind: kindNumber},
	}},
}

// reservedColumns are the names a variable can't have.
var reservedColumns = func() map[string]bool {
	names := map[string]bool{}
	for _, f := range fileDefs {
		for _, c := range f.columns {
			names[c.name] = true
		}
	}
	return names
}()

func fileDefOf(name string) fileDef {
	return fileDefs[slices.IndexFunc(fileDefs, func(f fileDef) bool { return f.name == name })]
}

// forRun returns the columns the file has in the run.
func (f fileDef) forRun(m *Manifest) []columnDef {
	var out []columnDef
	for _, c := range f.columns {
		if c.when == nil || c.when(m) {
			out = append(out, c)
		}
	}
	if f.variables == nil {
		return out
	}
	for _, v := range f.variables(m) {
		c := columnDef{name: v.Name, kind: kindNumber, nullable: true}
		if !f.contributions {
			switch v.Type {
			case TypeString:
				c.kind = kindText
			case TypeBoolean:
				c.kind = kindBoolean
			}
		}
		out = append(out, c)
	}
	return out
}

// checkFiles reports the files the run should have and doesn't, and those it
// has and shouldn't, which it also returns.
func (p *problems) checkFiles(m *Manifest, names []string) (unexpected []string) {
	has := func(name string) bool { return slices.Contains(names, name) }
	const optional = "optional"
	// A file's value is why it's required, or optional.
	wanted := map[string]string{
		fileManifest: "every run has one", fileSettings: "every run has one",
		filePredictions: "every run has one", fileSales: "every run has one",
		fileContributionsParcel: optional, fileContributionsSale: optional,
	}
	if len(m.runVariables()) > 0 {
		wanted[fileParcelFeatures] = "a variable's source is run"
		if has(fileContributionsSale) {
			wanted[fileSaleFeatures] = "a variable's source is run, and there's a contributions_sales"
		}
	}
	if m.anyWeighted() {
		if has(fileContributionsParcel) {
			wanted[fileParcelWeights] = "a group is a median, mean or local ensemble, and there's a contributions_parcels"
		}
		if has(fileContributionsSale) {
			wanted[fileSaleWeights] = "a group is a median, mean or local ensemble, and there's a contributions_sales"
		}
	}
	if isAllocation(m) {
		wanted[fileAllocations] = "land_method is allocation"
	}
	for _, name := range append([]string{fileManifest, fileSettings}, fileNames()...) {
		if why := wanted[name]; why != "" && why != optional && !has(name) {
			p.add(name, "is missing: %s", why)
		}
	}
	for _, name := range names {
		if wanted[name] == "" {
			p.add(name, "isn't a file this run should have")
			unexpected = append(unexpected, name)
		}
	}
	if len(m.Variables) == 0 && (has(fileContributionsParcel) || has(fileContributionsSale)) {
		p.add(fileManifest+".variables", "is empty, but the run has contributions")
	}
	return unexpected
}

func fileNames() []string {
	names := make([]string, len(fileDefs))
	for i, f := range fileDefs {
		names[i] = f.name
	}
	return names
}

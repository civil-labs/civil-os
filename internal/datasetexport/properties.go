package datasetexport

import (
	"fmt"
	"slices"

	"connectrpc.com/connect"
)

// propertyKey is a top-level key of a file's free JSON, with the JSON types
// (as jsonb_typeof names them) of its values in the rows to be written.
type propertyKey struct {
	key   string
	types []string
}

// propertyType is the column type of a key: one JSON type of number, boolean
// or string keeps its own type, and anything else is JSON text
// (docs/archive/modeling-datasets/spec.md, Properties). Nulls don't count.
func propertyType(types []string) (t columnType, jsonText bool) {
	var seen []string
	for _, typ := range types {
		if typ != "null" && !slices.Contains(seen, typ) {
			seen = append(seen, typ)
		}
	}
	switch {
	case len(seen) == 0:
		return typeString, false
	case len(seen) > 1:
		return typeString, true
	}
	switch seen[0] {
	case "number":
		return typeDouble, false
	case "boolean":
		return typeBoolean, false
	case "string":
		return typeString, false
	}
	return typeString, true
}

// withProperties returns f with a column properties.<key> for each key. A key
// whose column name is taken is FailedPrecondition.
func (f fileDef) withProperties(keys []propertyKey) (fileDef, error) {
	taken := make(map[string]bool, len(f.columns)+len(keys))
	for _, c := range f.columns {
		taken[c.name] = true
	}
	f.columns = slices.Clone(f.columns)
	for _, k := range keys {
		name := "properties." + k.key
		if taken[name] {
			return fileDef{}, connect.NewError(connect.CodeFailedPrecondition,
				fmt.Errorf("properties key %q in %s collides with column %q", k.key, f.name, name))
		}
		taken[name] = true
		typ, jsonText := propertyType(k.types)
		f.columns = append(f.columns, column{
			name: name, typ: typ, nullable: true, property: k.key, isProperty: true, jsonText: jsonText,
		})
	}
	return f, nil
}

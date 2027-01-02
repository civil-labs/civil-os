package modelingruns

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"math"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/google/uuid"
)

func TestCheckProperty(t *testing.T) {
	r, found := newFixture().check(t)
	wantProblems(t, found)
	if r == nil {
		t.FailNow()
	}
	h, c := r.Groups[0], r.Groups[1]
	if h.Parcels != houses || h.Sales != sold-2 || h.NegativeValues != 0 || c.Parcels != condos || c.Sales != 2 {
		t.Errorf("groups %+v", r.Groups)
	}
	for i, g := range r.Groups {
		if g.ParcelGaps == nil || g.SaleGaps == nil || *g.ParcelGaps != (Gaps{}) || *g.SaleGaps != (Gaps{}) {
			t.Errorf("group %d gaps %+v, %+v; want none", i, g.ParcelGaps, g.SaleGaps)
		}
	}
	for name, want := range map[string]int64{
		filePredictions: houses + condos, fileSales: sold, fileContributionsParcel: houses + condos,
		fileParcelWeights: houses + houses/5, fileSaleWeights: sold - 2,
	} {
		if r.Rows[name] != want {
			t.Errorf("%s: %d rows, want %d", name, r.Rows[name], want)
		}
	}
	if len(r.Rows) != 8 {
		t.Errorf("row counts of %d files", len(r.Rows))
	}
}

func TestCheckLandMethods(t *testing.T) {
	for _, method := range []string{LandMethodVacantSales, LandMethodBuildingsZeroed, LandMethodResidual, LandMethodAllocation, LandMethodOther} {
		t.Run(method, func(t *testing.T) {
			_, found := newLandFixture(method).check(t)
			wantProblems(t, found)
		})
	}
}

// TestCheckAllows: what the spec allows, and a stricter check might not.
func TestCheckAllows(t *testing.T) {
	for name, change := range map[string]func(x *fixture){
		"no contributions": func(x *fixture) {
			for _, name := range []string{fileContributionsParcel, fileContributionsSale, fileSaleFeatures, fileParcelWeights, fileSaleWeights} {
				delete(x.run, name)
			}
		},
		"only some parcels": func(x *fixture) {
			for _, name := range []string{filePredictions, fileContributionsParcel, fileParcelFeatures} {
				x.run[name].rows = x.run[name].rows[1:]
			}
			x.run[fileParcelWeights].rows = x.run[fileParcelWeights].rows[1:]
		},
		"no sales": func(x *fixture) {
			for _, name := range []string{fileSales, fileContributionsSale, fileSaleFeatures, fileSaleWeights} {
				x.run[name].rows = nil
			}
		},
		"no held_out_value column": func(x *fixture) {
			x.run[fileSales].drop("held_out_value")
			for _, row := range x.run[fileSales].rows {
				row["in_ratio_study"] = false
			}
		},
		"rows in another order": func(x *fixture) {
			for _, f := range x.run {
				for i, j := 0, len(f.rows)-1; i < j; i, j = i+1, j-1 {
					f.rows[i], f.rows[j] = f.rows[j], f.rows[i]
				}
			}
		},
		"floats": func(x *fixture) {
			x.run[filePredictions].retype("value", arrow.PrimitiveTypes.Float32)
			x.run[fileParcelWeights].retype("weight", arrow.PrimitiveTypes.Float32)
		},
		"decimals": func(x *fixture) {
			x.run[filePredictions].retype("value", &arrow.Decimal128Type{Precision: 9, Scale: 2})
			x.run[fileContributionsParcel].retype("base_value", &arrow.Decimal128Type{Precision: 19, Scale: 4})
			x.run[fileContributionsParcel].retype("area_name", &arrow.Decimal128Type{Precision: 38, Scale: 4})
		},
		"missing feature values":  func(x *fixture) { delete(x.run[fileParcelFeatures].rows[3], "bldg_area_sq_m") },
		"one odd row in a group":  func(x *fixture) { x.run[fileContributionsParcel].rows[3]["base_value"] = 1.0 },
		"gaps of 5% in every row": func(x *fixture) { scaleBase(x, 0.0499) },
		"weights nearly 1":        func(x *fixture) { x.run[fileParcelWeights].rows[0]["weight"] = 0.999995 },
	} {
		t.Run(name, func(t *testing.T) {
			x := newFixture()
			change(x)
			_, found := x.check(t)
			wantProblems(t, found)
		})
	}
}

// scaleBase makes every parcel's contributions fall short by the share of its
// value.
func scaleBase(x *fixture, share float64) {
	for i, row := range x.run[fileContributionsParcel].rows {
		row["base_value"] = row["base_value"].(float64) - share*x.run[filePredictions].rows[i]["value"].(float64)
	}
}

func TestCheckCounts(t *testing.T) {
	x := newFixture()
	// A value of 0.5 counts as 1, so its gap ratio is 0.2. One row isn't
	// enough to refuse the file.
	p, c := x.run[filePredictions].rows[2], x.run[fileContributionsParcel].rows[2]
	p["value"] = 0.5
	c["base_value"], c["land_use"], c["area_name"], c["bldg_area_sq_m"] = 0.3, 0.0, 0.0, 0.0
	// A negative value is compared by its size.
	p, c = x.run[filePredictions].rows[3], x.run[fileContributionsParcel].rows[3]
	p["value"] = -1000.0
	c["base_value"], c["land_use"], c["area_name"], c["bldg_area_sq_m"] = -1040.0, 0.0, 0.0, 0.0
	r, found := x.check(t)
	wantProblems(t, found)
	g := r.Groups[0]
	if g.NegativeValues != 1 || math.Abs(g.ParcelGaps.LargestRatio-0.2) > 1e-9 || g.ParcelGaps.RowsOff != 1 {
		t.Errorf("group %+v, gaps %+v", g, *g.ParcelGaps)
	}
}

func TestCheckRefuses(t *testing.T) {
	type rows = []map[string]any
	// set changes one value of a run's file. nil is null.
	set := func(file string, row int, column string, v any) func(*fixture) {
		return func(x *fixture) { x.run[file].rows[row][column] = v }
	}
	edit := func(pairs ...string) func(*fixture) {
		return func(x *fixture) { x.manifest = replace(x.manifest, pairs...) }
	}
	for _, c := range []struct {
		name   string
		method string // for a land run
		change func(x *fixture)
		want   []string
	}{
		{"a missing file", "", func(x *fixture) { delete(x.run, fileSales) }, []string{"sales: is missing"}},
		{"an unexpected file", "", func(x *fixture) { x.run[fileAllocations] = newFrame(field("x", intType)) }, []string{"allocations: isn't a file this run should have"}},
		{"settings that are a list", "", func(x *fixture) { x.settings = "[]" }, []string{"settings: must be a JSON object"}},
		{"settings that aren't JSON", "", func(x *fixture) { x.settings = "{" }, []string{"settings: must be a JSON object"}},
		{"settings that are too long", "", func(x *fixture) { x.settings = "{}" + strings.Repeat(" ", MaxSettingsSize) }, []string{"settings: is over"}},

		// Dataset fields.
		{"a field the dataset lacks", "", edit("land_uses.name", "land_uses.nme"), []string{`manifest.variables[0].field.name: is "land_uses.nme", which the dataset doesn't have`}},
		{"a field of another file", "", edit("land_uses.name", "improvements.area_sq_m"), []string{`manifest.variables[0].field.name: is "improvements.area_sq_m"; it must be a column of parcels`}},
		{"a field with no file", "", edit("land_uses.name", "land_area_sq_m"), []string{`manifest.variables[0].field.name: is "land_area_sq_m"; it must be`}},
		{"a geometry", "", edit("land_uses.name", "parcel_geometry.geometry"), []string{`manifest.variables[0].field.name: is "parcel_geometry.geometry", which isn't a number`}},
		{"an unknown definition", "", edit(definitionID, parcelID(1)), []string{"manifest.variables[1].field.neighborhood_definition_id: is " + parcelID(1) + ", which the dataset"}},

		// Columns and types.
		{"a missing column", "", func(x *fixture) { x.run[filePredictions].drop("value") }, []string{"predictions.value: is missing"}},
		{"a missing optional value column", "", func(x *fixture) { x.run[fileSales].drop("adjusted_price") }, []string{"sales.adjusted_price: is missing"}},
		{"an extra column", "", func(x *fixture) {
			x.run[fileSales].columns = append(x.run[fileSales].columns, field("buyer", textType))
		}, []string{"sales.buyer: isn't a column this file should have"}},
		{"a column in another case", "", func(x *fixture) { x.run[filePredictions].columns[2].Name = "Value" },
			[]string{"predictions.Value: isn't a column", "predictions.value: is missing"}},
		{"areas in another method", LandMethodResidual, func(x *fixture) {
			x.run[filePredictions].columns = append(x.run[filePredictions].columns, field("allocation_area", textType))
		}, []string{"predictions.allocation_area: isn't a column"}},
		{"a repeated column", "", func(x *fixture) {
			x.run[fileParcelFeatures].columns = append(x.run[fileParcelFeatures].columns, field("bldg_area_sq_m", floatType))
		}, []string{"parcel_features.bldg_area_sq_m: is in the file more than once"}},
		{"whole numbers for money", "", func(x *fixture) { x.run[filePredictions].retype("value", arrow.PrimitiveTypes.Int64) },
			[]string{"predictions.value: is Int(bitWidth=64, isSigned=true); it must be float, double or decimal"}},
		{"text that isn't marked as text", "", func(x *fixture) { x.run[filePredictions].retype("model_group", arrow.BinaryTypes.Binary) },
			[]string{"predictions.model_group: is BYTE_ARRAY; it must be string"}},
		{"a list", "", func(x *fixture) { x.run[filePredictions].retype("value", arrow.ListOf(floatType)) },
			[]string{"predictions.value: is a list or other nested type; it must be"}},
		{"a fold that isn't an int32", "", func(x *fixture) {
			for _, row := range x.run[fileSales].rows {
				if f, ok := row["fold"]; ok {
					row["fold"] = float64(f.(int))
				}
			}
			x.run[fileSales].retype("fold", floatType)
		}, []string{"sales.fold: is DOUBLE; it must be int32"}},
		{"a feature of the wrong type", "", func(x *fixture) {
			f := x.run[fileSaleFeatures]
			f.retype("bldg_area_sq_m", textType)
			for _, row := range f.rows {
				row["bldg_area_sq_m"] = "90"
			}
		}, []string{"sale_features.bldg_area_sq_m: is String; it must be float, double or decimal"}},

		// Predictions.
		{"a null parcel", "", set(filePredictions, 2, "parcel_id", nil), []string{
			"predictions.parcel_id: is null (1 row: row 3)", "contributions_parcels.parcel_id: isn't in predictions (1 row: " + parcelID(3),
			"parcel_features.parcel_id: isn't in predictions", "parcel_model_weights.parcel_id: isn't in predictions"}},
		{"a parcel twice", "", func(x *fixture) {
			x.run[filePredictions].rows = append(x.run[filePredictions].rows, x.run[filePredictions].rows[0])
		}, []string{"predictions.parcel_id: is there more than once (1 row: " + parcelID(1) + ")"}},
		{"a parcel that isn't in effect", "", func(x *fixture) { x.run[filePredictions].add(parcelID(retired), "houses", 1.0) },
			[]string{"predictions.parcel_id: isn't in effect on the dataset's legal date (1 row: " + parcelID(retired) + ")",
				"contributions_parcels.parcel_id: has no row for parcels that are in predictions", "parcel_features.parcel_id: has no row"}},
		{"a parcel the dataset lacks", "", func(x *fixture) { x.run[filePredictions].add(parcelID(99), "houses", 1.0) },
			[]string{"predictions.parcel_id: isn't in the dataset (1 row: " + parcelID(99) + ")"}},
		{"an upper-case ID", "", func(x *fixture) { x.run[filePredictions].add("ABCDEF00-0000-4000-8000-000000000001", "houses", 1.0) },
			[]string{"predictions.parcel_id: isn't an ID: a lower-case UUID with hyphens (1 row: ABCDEF00"}},
		{"an unknown group", "", set(filePredictions, 0, "model_group", "Houses"), []string{"predictions.model_group: isn't one of the manifest's groups (1 row: " + parcelID(1)}},
		{"no group", "", set(filePredictions, 0, "model_group", nil), []string{"predictions.model_group: is null (1 row"}},
		{"no value", "", set(filePredictions, 0, "value", nil), []string{"predictions.value: is null (1 row"}},
		{"a value that isn't a number", "", set(filePredictions, 0, "value", math.NaN()), []string{"predictions.value: isn't a finite number (1 row"}},
		{"an infinite value", "", set(filePredictions, 0, "value", math.Inf(-1)), []string{"predictions.value: isn't a finite number (1 row"}},
		{"a group with no parcels", "", func(x *fixture) {
			for _, name := range []string{filePredictions, fileContributionsParcel, fileParcelFeatures} {
				x.run[name].rows = x.run[name].rows[:houses]
			}
		}, []string{"manifest.model_groups[1]: has no parcels in predictions"}},
		{"more rows than parcels", "", func(x *fixture) {
			for range 3 {
				x.run[filePredictions].rows = append(x.run[filePredictions].rows, x.run[filePredictions].rows[0])
			}
		}, []string{"predictions: has 27 rows; this run and its dataset allow at most 26"}},

		// Sales.
		{"a sale the dataset lacks", "", set(fileSales, 2, "sale_id", saleID(99)), []string{
			"sales.sale_id: isn't in the dataset (1 row: " + saleID(99), "contributions_sales.sale_id: isn't in sales", "sale_features.sale_id: isn't in sales", "sale_model_weights.sale_id: isn't in sales"}},
		{"a sale twice", "", func(x *fixture) { x.run[fileSales].rows = append(x.run[fileSales].rows, x.run[fileSales].rows[0]) },
			[]string{"sales.sale_id: is there more than once (1 row"}},
		{"a studied sale that wasn't held out", "", func(x *fixture) { delete(x.run[fileSales].rows[0], "held_out_value") },
			[]string{"sales.held_out_value: is missing for sales in the ratio study (1 row: " + saleID(1) + ")"}},
		{"studied sales and no column", "", func(x *fixture) { x.run[fileSales].drop("held_out_value") },
			[]string{"sales.held_out_value: is missing for sales in the ratio study (4 rows"}},
		{"a held-out sale with no fold", "", func(x *fixture) { delete(x.run[fileSales].rows[1], "fold") },
			[]string{"sales.fold: is null for sales with a held_out_value (1 row: " + saleID(2)}},
		{"a held-out value that isn't a number", "", set(fileSales, 0, "held_out_value", math.NaN()), []string{"sales.held_out_value: isn't a finite number (1 row"}},
		{"not said to be studied", "", set(fileSales, 2, "in_ratio_study", nil), []string{"sales.in_ratio_study: is null (1 row"}},
		{"not said to be vacant", "", set(fileSales, 2, "is_vacant", nil), []string{"sales.is_vacant: is null (1 row"}},
		{"an improved sale studied in a land run", LandMethodBuildingsZeroed, set(fileSales, 0, "is_vacant", false),
			[]string{"sales.in_ratio_study: is true for sales that aren't vacant, in a land run (1 row"}},
		{"an improved sale in a model of vacant ones", LandMethodVacantSales, set(fileSales, 2, "is_vacant", false),
			[]string{"sales.is_vacant: is false, but land_method is vacant_sales (1 row"}},
		{"a residual with no price", LandMethodResidual, func(x *fixture) { delete(x.run[fileSales].rows[2], "adjusted_price") },
			[]string{"sales.adjusted_price: is null for sales that aren't vacant"}},
		{"an allocation with no price", LandMethodAllocation, func(x *fixture) { delete(x.run[fileSales].rows[2], "adjusted_price") },
			[]string{"sales.adjusted_price: is null for sales that aren't vacant"}},

		// Contributions.
		{"a parcel with no contributions", "", func(x *fixture) { x.run[fileContributionsParcel].rows = x.run[fileContributionsParcel].rows[1:] },
			[]string{"contributions_parcels.parcel_id: has no row for parcels that are in predictions (1 row: " + parcelID(1) + ")"}},
		{"contributions of an unvalued parcel", "", func(x *fixture) { x.run[fileContributionsParcel].add(parcelID(unvalued), 1.0, 0.0, 0.0, 0.0) },
			[]string{"contributions_parcels.parcel_id: isn't in predictions (1 row: " + parcelID(unvalued) + ")"}},
		{"contributions twice", "", func(x *fixture) {
			x.run[fileContributionsSale].rows = append(x.run[fileContributionsSale].rows, x.run[fileContributionsSale].rows[3])
		}, []string{"contributions_sales.sale_id: is there more than once (1 row: " + saleID(4) + ")"}},
		{"no base value", "", set(fileContributionsParcel, 0, "base_value", nil), []string{"contributions_parcels.base_value: is null (1 row"}},
		{"no prediction", "", set(fileContributionsSale, 0, "prediction", nil), []string{"contributions_sales.prediction: is null (1 row"}},
		{"a contribution that isn't a number", "", set(fileContributionsParcel, 0, "land_use", math.NaN()), []string{"contributions_parcels.land_use: isn't a finite number (1 row"}},
		{"a variable with no column", "", func(x *fixture) { x.run[fileContributionsParcel].drop("land_use") }, []string{"contributions_parcels.land_use: is missing"}},
		{"a null in some rows", "", func(x *fixture) { delete(x.run[fileContributionsParcel].rows[4], "land_use") },
			[]string{`contributions_parcels.land_use: is null in some rows of group "houses" and not in others; a group uses a variable in all its rows or none (1 row: ` + parcelID(5) + ")"}},
		{"two rows that don't add up", "", func(x *fixture) {
			x.run[fileContributionsParcel].rows[3]["base_value"] = 1.0
			x.run[fileContributionsParcel].rows[4]["base_value"] = 1.0
		}, []string{`contributions_parcels: doesn't add up in group "houses": base_value and the contributions are more than 5% from the value in 2 of 20 rows, and 86.5% in the worst (2 rows: ` + parcelID(4)}},
		{"contributions just too far off", "", func(x *fixture) { scaleBase(x, 0.0501) },
			[]string{`contributions_parcels: doesn't add up in group "houses"`, `contributions_parcels: doesn't add up in group "condos"`}},
		{"contributions in log units", "", func(x *fixture) {
			for _, row := range x.run[fileContributionsSale].rows {
				row["base_value"], row["area_name"], row["bldg_area_sq_m"] = 11.5, 0.1, 0.1
			}
		}, []string{`contributions_sales: doesn't add up in group "houses"`, `contributions_sales: doesn't add up in group "condos"`}},
		{"a sum beyond a double", "", func(x *fixture) {
			for i := range 2 {
				row := x.run[fileContributionsParcel].rows[i]
				row["base_value"], row["land_use"], row["area_name"] = math.MaxFloat64, math.MaxFloat64, -math.MaxFloat64
			}
		}, []string{`contributions_parcels: doesn't add up in group "houses"`}},

		// Features.
		{"a parcel with no features", "", func(x *fixture) { x.run[fileParcelFeatures].rows = x.run[fileParcelFeatures].rows[1:] },
			[]string{"parcel_features.parcel_id: has no row for parcels that are in predictions (1 row"}},
		{"an infinite feature", "", set(fileParcelFeatures, 0, "bldg_area_sq_m", math.Inf(1)), []string{"parcel_features.bldg_area_sq_m: isn't a finite number (1 row"}},

		// Weights.
		{"a parcel with no weights", "", func(x *fixture) { x.run[fileParcelWeights].rows = x.run[fileParcelWeights].rows[1:] },
			[]string{"parcel_model_weights.parcel_id: has no weights for parcels that are in predictions (1 row: " + parcelID(1) + ")"}},
		{"weights of one model", "", func(x *fixture) { x.run[fileParcelWeights].add(parcelID(houses+1), "mra", 1.0) },
			[]string{"parcel_model_weights.parcel_id: is in a group that isn't a median, mean or local ensemble, so it has no weights here (1 row"}},
		{"weights of an unvalued parcel", "", func(x *fixture) { x.run[fileParcelWeights].add(parcelID(unvalued), "mra", 1.0) },
			[]string{"parcel_model_weights.parcel_id: isn't in predictions (1 row"}},
		{"weights of another model", "", set(fileParcelWeights, 0, "model", "knn"), []string{"parcel_model_weights.model: isn't one of the group's models (1 row"}},
		{"two weights for a model", "", func(x *fixture) {
			x.run[fileParcelWeights].rows[0]["weight"] = 0.5
			x.run[fileParcelWeights].add(parcelID(1), "multi_mra", 0.5)
		}, []string{"parcel_model_weights.model: has more than one weight for the same parcel (1 row: " + parcelID(1) + ")"}},
		{"weights short of 1", "", set(fileParcelWeights, 0, "weight", 0.9999), []string{"parcel_model_weights.weight: doesn't add up to 1 for the parcel (1 row: " + parcelID(1) + ")"}},
		{"a weight of 0", "", func(x *fixture) { x.run[fileSaleWeights].add(saleID(1), "mra", 0.0) },
			[]string{"sale_model_weights.weight: must be more than 0, and at most 1 (1 row: " + saleID(1) + ")"}},
		{"a weight over 1", "", set(fileSaleWeights, 0, "weight", 1.5), []string{"sale_model_weights.weight: must be more than 0, and at most 1 (1 row"}},

		// Allocations.
		{"a parcel with no area", LandMethodAllocation, set(filePredictions, 0, "allocation_area", nil), []string{"predictions.allocation_area: is null (1 row"}},
		{"an area with no row", LandMethodAllocation, set(filePredictions, 0, "allocation_area", "East"), []string{"allocations.allocation_area: has no row for areas that are in predictions (1 row: East)"}},
		{"an area with no parcels", LandMethodAllocation, func(x *fixture) { x.run[fileAllocations].add("West", 0.2, 1.0, 1.0) },
			[]string{"allocations.allocation_area: isn't in predictions (1 row: West)"}},
		{"an area twice", LandMethodAllocation, func(x *fixture) { x.run[fileAllocations].add("North", 0.2, 1.0, 1.0) },
			[]string{"allocations.allocation_area: is there more than once (1 row: North)"}},
		{"a share of 0", LandMethodAllocation, set(fileAllocations, 0, "land_share", 0.0), []string{"allocations.land_share: must be more than 0, and at most 1 (1 row: South)"}},
		{"a share over 1", LandMethodAllocation, set(fileAllocations, 0, "land_share", 1.01), []string{"allocations.land_share: must be more than 0, and at most 1 (1 row: South)"}},
		{"a typical value of 0", LandMethodAllocation, set(fileAllocations, 1, "typical_value", 0.0), []string{"allocations.typical_value: must be more than 0 (1 row: North)"}},
		{"a negative typical area", LandMethodAllocation, set(fileAllocations, 1, "typical_land_area_sq_m", -1.0), []string{"allocations.typical_land_area_sq_m: must be more than 0 (1 row: North)"}},

		// One bad file doesn't stop the checks of the others.
		{"an unreadable file and another problem", "", func(x *fixture) {
			x.raw[fileContributionsParcel] = []byte("parcel_id,base_value\n")
			x.run[fileSaleFeatures].rows = rows{}
		}, []string{"contributions_parcels: isn't a Parquet file", "sale_features.sale_id: has no row for sales that are in sales (12 rows"}},
		{"unreadable predictions", "", func(x *fixture) {
			x.raw[filePredictions] = []byte("PAR1")
			x.run[fileContributionsParcel].add(parcelID(99), 1.0, 0.0, 0.0, 0.0)
		}, []string{"predictions: isn't a Parquet file", "contributions_parcels.parcel_id: isn't in predictions (1 row: " + parcelID(99)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			x := newFixture()
			if c.method != "" {
				x = newLandFixture(c.method)
			}
			c.change(x)
			_, found := x.check(t)
			wantProblems(t, found, c.want...)
		})
	}
}

// failing is a file whose store stops answering after some reads.
type failing struct {
	File
	after int
	err   error
}

func (f *failing) ReadAt(p []byte, off int64) (int, error) {
	if f.after--; f.after < 0 {
		return 0, f.err
	}
	return f.File.ReadAt(p, off)
}

// TestCheckStoreFailure: a failure to read a file is an error, and never a
// problem with the run, whenever it happens.
func TestCheckStoreFailure(t *testing.T) {
	x := newFixture()
	m, d := mustParse(t, x.manifest), x.openDataset(t)
	gone := errors.New("the store is gone")
	whole := x.files(t)
	for name := range whole {
		for after := 0; ; after++ {
			files := maps.Clone(whole)
			f := &failing{File: files[name], after: after, err: gone}
			files[name] = f
			_, found, err := Check(context.Background(), m, files, d, nil)
			if f.after >= 0 { // it was never reached
				if err != nil || found != nil {
					t.Errorf("%s: %v, %v", name, describe(found), err)
				}
				break
			}
			if !errors.Is(err, gone) || found != nil {
				t.Errorf("%s, after %d reads: problems %v, error %v", name, after, describe(found), err)
			}
		}
	}
}

func TestCheckStops(t *testing.T) {
	x := newFixture()
	ctx, cancel := context.WithCancel(context.Background())
	m, d := mustParse(t, x.manifest), x.openDataset(t)
	cancel()
	if _, found, err := Check(ctx, m, x.files(t), d, nil); !errors.Is(err, context.Canceled) || found != nil {
		t.Errorf("after the context ended: %v, %v", describe(found), err)
	}
	m.DatasetID = uuid.New()
	if _, _, err := Check(context.Background(), m, x.files(t), d, nil); err == nil {
		t.Error("checked a run against another dataset")
	}
}

func TestOpenDatasetFaults(t *testing.T) {
	good := func() Files {
		x := newFixture()
		files := Files{datasetManifest: bytes.NewReader([]byte(datasetManifestJSON))}
		for name, f := range x.dataset {
			files[name] = bytes.NewReader(f.encode(t))
		}
		return files
	}
	d, err := OpenDataset(context.Background(), good())
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= retired; n++ {
		if got := d.inEffect[d.parcels.numbers[uuid.MustParse(parcelID(n))]]; got != (n != retired) {
			t.Errorf("parcel %d in effect: %v", n, got)
		}
	}
	for name, data := range map[string]string{
		datasetManifest: "{}", datasetParcels: "x", datasetSales: "x", datasetDefinitions: "x",
	} {
		files := good()
		files[name] = bytes.NewReader([]byte(data))
		if _, err := OpenDataset(context.Background(), files); err == nil {
			t.Errorf("opened a dataset with a bad %s", name)
		}
		delete(files, name)
		if _, err := OpenDataset(context.Background(), files); err == nil {
			t.Errorf("opened a dataset with no %s", name)
		}
	}
}

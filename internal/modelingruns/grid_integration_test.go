//go:build integration

package modelingruns

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/parquet"
)

// The rates in the generated county's models. They're linear, so a grid's rates
// are exactly these.
const (
	gridLandRate     = 45.0
	gridBuildingRate = 1800.0
	gridCounty       = 600 // parcels
)

var gridNeighborhoods = []struct {
	name   string
	effect float64
}{{"Harbor", 30_000}, {"Mill", 5_000}, {"Old Town", -8_000}, {"Quarry", -20_000}}

// TestBuildGrid builds grids with opengrids from a run's files and its
// dataset's: one run of property values, and one of land values.
func TestBuildGrid(t *testing.T) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		t.Fatal("uv isn't on PATH: run the tests with `mise run test:integration`, or `mise exec -- go test …`")
	}
	dataset, property, land := gridCountyFiles(t)
	datasetDir := dataset.write(t)
	d, err := OpenDataset(context.Background(), openFolder(t, datasetDir))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		run   folder
		rates map[string]float64
	}{
		"property": {property, map[string]float64{"land_area_sq_m": gridLandRate, "bldg_area_sq_m": gridBuildingRate}},
		"land":     {land, map[string]float64{"land_area_sq_m": gridLandRate}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := c.run.write(t)
			_, found, err := Check(context.Background(), mustParse(t, c.run.manifest), openFolder(t, dir), d, nil)
			if err != nil {
				t.Fatal(err)
			}
			wantProblems(t, found)

			script := filepath.Join("..", "..", "test", "modelingruns", "build_grid.py")
			cmd := exec.Command(uv, "run", "--script", script, datasetDir, dir)
			cmd.Stderr = os.Stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("build_grid.py: %v\n%s", err, out)
			}
			var groups []struct {
				Sales                  int
				WithoutValues          []string `json:"variables_without_values"`
				MissingContributions   int      `json:"missing_contributions"`
				MissingCharacteristics int      `json:"missing_characteristics"`
				Grids                  []struct {
					Comparables int
					Rates       map[string]any
				}
			}
			if err := json.Unmarshal(out, &groups); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if len(groups) != 1 {
				t.Fatalf("%d groups", len(groups))
			}
			g := groups[0]
			if g.Sales < 50 || g.MissingContributions != 0 || g.MissingCharacteristics != 0 || len(g.WithoutValues) != 0 || len(g.Grids) != 3 {
				t.Errorf("%d sales, %q without values, %d missing contributions, %d missing characteristics, %d grids",
					g.Sales, g.WithoutValues, g.MissingContributions, g.MissingCharacteristics, len(g.Grids))
			}
			for _, grid := range g.Grids {
				if grid.Comparables != 4 {
					t.Errorf("%d comparables, want 4", grid.Comparables)
				}
				for variable, want := range c.rates {
					if got, _ := grid.Rates[variable].(float64); math.Abs(got-want) > 0.01 {
						t.Errorf("%s: rate %v, want %v", variable, grid.Rates[variable], want)
					}
				}
				effects, _ := grid.Rates["neighborhood"].(map[string]any)
				for _, n := range gridNeighborhoods {
					if got, ok := effects[n.name].(float64); ok && math.Abs(got-n.effect) > 0.01 {
						t.Errorf("neighborhood %s: %v, want %v", n.name, got, n.effect)
					}
				}
				if len(effects) == 0 {
					t.Error("no rates for neighborhoods")
				}
			}
		})
	}
}

// folder is a run's or a dataset's files before they're written.
type folder struct {
	manifest string
	settings string
	files    map[string]*frame
}

func (f folder) write(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	save := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save("manifest.json", []byte(f.manifest))
	if f.settings != "" {
		save("settings.json", []byte(f.settings))
	}
	for name, rows := range f.files {
		save(name+".parquet", rows.encode(t, parquet.WithMaxRowGroupLength(250)))
	}
	return dir
}

// openFolder opens every file in a folder until the test ends.
func openFolder(t *testing.T, dir string) Files {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := Files{}
	for _, e := range entries {
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		name := e.Name()
		files[name[:len(name)-len(filepath.Ext(name))]] = io.NewSectionReader(f, 0, info.Size())
	}
	return files
}

// gridCountyFiles makes a county in the open Atlantic, in which half the
// parcels have sold and a third are vacant, and two runs of it.
func gridCountyFiles(t *testing.T) (dataset, property, land folder) {
	t.Helper()
	rng := rand.New(rand.NewPCG(1, 2))
	legal := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	record := func(kind, n int) string { return fmt.Sprintf("%08d-0000-4000-8000-%012d", kind, n) }

	parcels := newFrame(field("parcel_id", textType), field("valid_from", timeType), field("valid_to", timeType), field("land_area_sq_m", floatType))
	geometry := newFrame(field("parcel_id", textType), field("valid_from", timeType), field("valid_to", timeType),
		field("centroid_longitude", floatType), field("centroid_latitude", floatType))
	links := newFrame(field("parcel_id", textType), field("neighborhood_id", textType), field("valid_from", timeType), field("valid_to", timeType))
	neighborhoods := newFrame(field("neighborhood_id", textType), field("neighborhood_definition_id", textType), field("name", textType))
	for i, n := range gridNeighborhoods {
		neighborhoods.add(record(4, i), definitionID, n.name)
	}
	definitions := newFrame(field("neighborhood_definition_id", textType))
	definitions.add(definitionID)
	money := &arrow.Decimal128Type{Precision: 19, Scale: 4}
	transfers := newFrame(field("sale_id", textType), field("transfer_timestamp", timeType), field("transfer_amount", money))
	sold := newFrame(field("sale_id", textType), field("parcel_id", textType))

	sales := func() *frame {
		return newFrame(field("sale_id", textType), field("model_group", textType), field("adjusted_price", floatType),
			field("fold", intType), field("held_out_value", floatType), field("in_ratio_study", boolType), field("is_vacant", boolType))
	}
	predictions := func() *frame {
		return newFrame(field("parcel_id", textType), field("model_group", textType), field("value", floatType))
	}
	parts := func(id string, more ...arrow.Field) *frame {
		return newFrame(append([]arrow.Field{field(id, textType), field("base_value", floatType),
			field("neighborhood", floatType), field("land_area_sq_m", floatType)}, more...)...)
	}
	building, prediction := field("bldg_area_sq_m", floatType), field("prediction", floatType)
	property.files = map[string]*frame{
		filePredictions: predictions(), fileSales: sales(),
		fileContributionsParcel: parts("parcel_id", building), fileContributionsSale: parts("sale_id", building, prediction),
		fileParcelFeatures: newFrame(field("parcel_id", textType), building), fileSaleFeatures: newFrame(field("sale_id", textType), building),
	}
	land.files = map[string]*frame{
		filePredictions: predictions(), fileSales: sales(),
		fileContributionsParcel: parts("parcel_id"), fileContributionsSale: parts("sale_id", prediction),
	}

	for n := range gridCounty {
		id, column, row := parcelID(n), n%30, n/30
		place := min(row/10, 1)*2 + column/15
		area, size := 400+rng.Float64()*800, 0.0
		if n%3 > 0 {
			size = 80 + rng.Float64()*200
		}
		changed := legal.AddDate(-1, 0, 0)
		if n%10 == 0 { // enlarged a year ago, so its later version is the one to value
			parcels.add(id, nil, changed, area-50)
			parcels.add(id, changed, nil, area)
		} else {
			parcels.add(id, nil, nil, area)
		}
		geometry.add(id, nil, nil, -40+float64(column)*0.0005, 35+float64(row)*0.0005)
		links.add(id, record(4, place), nil, nil)

		// What each variable adds is measured from an average parcel.
		contributions := func(area float64) (neighborhood, land, building float64) {
			return gridNeighborhoods[place].effect, gridLandRate * (area - 800), gridBuildingRate * (size - 120)
		}
		const landBase, propertyBase = 60_000.0, 276_000.0
		p, l, b := contributions(area)
		property.files[filePredictions].add(id, "all", propertyBase+p+l+b)
		property.files[fileContributionsParcel].add(id, propertyBase, p, l, b)
		property.files[fileParcelFeatures].add(id, size)
		land.files[filePredictions].add(id, "all", landBase+p+l)
		land.files[fileContributionsParcel].add(id, landBase, p, l)

		if n%2 == 1 {
			continue
		}
		sale, vacant := saleID(n), size == 0
		when := legal.AddDate(0, 0, -1-rng.IntN(1400))
		if n%10 == 0 && when.Before(changed) {
			p, l, b = contributions(area - 50)
		}
		value, landValue := propertyBase+p+l+b, landBase+p+l
		price := math.Round(value * (0.95 + rng.Float64()*0.1))
		transfers.add(sale, when, price)
		sold.add(sale, id)
		if n%50 == 0 { // a sale of two parcels, which a grid leaves out
			sold.add(sale, parcelID(n+1))
		}
		property.files[fileSales].add(sale, "all", nil, n%5, value*1.01, true, vacant)
		property.files[fileContributionsSale].add(sale, propertyBase, p, l, b, value)
		property.files[fileSaleFeatures].add(sale, size)
		land.files[fileSales].add(sale, "all", nil, n%5, landValue*1.01, vacant, vacant)
		land.files[fileContributionsSale].add(sale, landBase, p, l, landValue)
	}

	dataset.files = map[string]*frame{datasetParcels: parcels, "parcel_geometry": geometry, "parcel_neighborhoods": links,
		"neighborhoods": neighborhoods, datasetDefinitions: definitions, datasetSales: transfers, "sale_parcels": sold}
	dataset.manifest = gridDatasetManifest(t, dataset.files, legal)
	variables := `"variables": [
    {"name": "neighborhood", "label": "Neighborhood", "type": "string", "field": {"source": "dataset", "name": "neighborhoods.name",
     "neighborhood_definition_id": "` + definitionID + `"}},
    {"name": "land_area_sq_m", "label": "Land area", "type": "number", "field": {"source": "dataset", "name": "parcels.land_area_sq_m"}}`
	groups := `"model_groups": [{"id": "all", "name": "All", "models": ["linear"], "ensemble": null}],`
	head := func(manifest string) string {
		before, _, _ := strings.Cut(manifest, `"model_groups"`)
		return before
	}
	property.manifest = head(propertyManifest) + groups + variables + `,
    {"name": "bldg_area_sq_m", "label": "Building area", "type": "number", "field": {"source": "run", "unit": "sq_m"}, "description": "All buildings"}]}`
	land.manifest = head(replace(landManifest, `"vacant_sales"`, `"buildings_zeroed"`)) + groups + variables + `]}`
	property.settings, land.settings = `{}`, `{}`
	return dataset, property, land
}

func gridDatasetManifest(t *testing.T, files map[string]*frame, legal time.Time) string {
	t.Helper()
	type column struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	type file struct {
		Name    string   `json:"name"`
		Columns []column `json:"columns"`
	}
	var list []file
	for name, f := range files {
		entry := file{Name: name}
		for _, c := range f.columns {
			typ := "string"
			if arrow.TypeEqual(c.Type, floatType) {
				typ = "double"
			}
			entry.Columns = append(entry.Columns, column{c.Name, typ})
		}
		list = append(list, entry)
	}
	data, err := json.Marshal(map[string]any{
		"schema_version": "1.0", "dataset_id": "3f0c7a52-5d0e-4c55-9a53-0f6f5a3f9f10", "legal_as_of": legal, "files": list,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

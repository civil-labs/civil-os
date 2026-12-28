package datasetexport

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
)

// box is the bounding box of the geometries written so far.
type box struct{ xmin, ymin, xmax, ymax float64 }

func emptyBox() box {
	return box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
}

func (b box) empty() bool { return b.xmin > b.xmax }

// add widens the box by a geometry's xmin, ymin, xmax and ymax, as float8s
// in Postgres's binary format. An empty geometry's are null.
func (b *box) add(raw [][]byte) error {
	var v [4]float64
	for i := range v {
		if raw[i] == nil {
			return nil
		}
		if len(raw[i]) != 8 {
			return errors.New("bad bounding box value")
		}
		v[i] = math.Float64frombits(binary.BigEndian.Uint64(raw[i]))
	}
	b.xmin, b.ymin = min(b.xmin, v[0]), min(b.ymin, v[1])
	b.xmax, b.ymax = max(b.xmax, v[2]), max(b.ymax, v[3])
	return nil
}

// epsg4326 is the PROJJSON of EPSG:4326. Without it GeoParquet means
// OGC:CRS84, which geopandas reports as a different CRS.
const epsg4326 = `{
  "$schema": "https://proj.org/schemas/v0.7/projjson.schema.json",
  "type": "GeographicCRS",
  "name": "WGS 84",
  "datum_ensemble": {
    "name": "World Geodetic System 1984 ensemble",
    "members": [
      {"name": "World Geodetic System 1984 (Transit)", "id": {"authority": "EPSG", "code": 1166}},
      {"name": "World Geodetic System 1984 (G730)", "id": {"authority": "EPSG", "code": 1152}},
      {"name": "World Geodetic System 1984 (G873)", "id": {"authority": "EPSG", "code": 1153}},
      {"name": "World Geodetic System 1984 (G1150)", "id": {"authority": "EPSG", "code": 1154}},
      {"name": "World Geodetic System 1984 (G1674)", "id": {"authority": "EPSG", "code": 1155}},
      {"name": "World Geodetic System 1984 (G1762)", "id": {"authority": "EPSG", "code": 1156}},
      {"name": "World Geodetic System 1984 (G2139)", "id": {"authority": "EPSG", "code": 1309}},
      {"name": "World Geodetic System 1984 (G2296)", "id": {"authority": "EPSG", "code": 1383}}
    ],
    "ellipsoid": {"name": "WGS 84", "semi_major_axis": 6378137, "inverse_flattening": 298.257223563},
    "accuracy": "2.0",
    "id": {"authority": "EPSG", "code": 6326}
  },
  "coordinate_system": {
    "subtype": "ellipsoidal",
    "axis": [
      {"name": "Geodetic latitude", "abbreviation": "Lat", "direction": "north", "unit": "degree"},
      {"name": "Geodetic longitude", "abbreviation": "Lon", "direction": "east", "unit": "degree"}
    ]
  },
  "scope": "Horizontal component of 3D system.",
  "area": "World.",
  "bbox": {"south_latitude": -90, "west_longitude": -180, "north_latitude": 90, "east_longitude": 180},
  "id": {"authority": "EPSG", "code": 4326}
}`

// geoMetadata is the file's "geo" metadata, by GeoParquet 1.1. Coordinates
// are longitude then latitude whatever the CRS's own axis order, as the
// format requires. A file with no geometry has no bounding box.
func geoMetadata(b box) (string, error) {
	type geometry struct {
		Encoding      string          `json:"encoding"`
		GeometryTypes []string        `json:"geometry_types"`
		CRS           json.RawMessage `json:"crs"`
		BBox          []float64       `json:"bbox,omitempty"`
	}
	g := geometry{Encoding: "WKB", GeometryTypes: []string{"MultiPolygon"}, CRS: json.RawMessage(epsg4326)}
	if !b.empty() {
		g.BBox = []float64{b.xmin, b.ymin, b.xmax, b.ymax}
	}
	out, err := json.Marshal(map[string]any{
		"version":        "1.1.0",
		"primary_column": geometryColumn,
		"columns":        map[string]geometry{geometryColumn: g},
	})
	return string(out), err
}

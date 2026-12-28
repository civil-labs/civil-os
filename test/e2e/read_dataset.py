# /// script
# requires-python = ">=3.12"
# dependencies = [
#   "geopandas==1.2.1",
#   "pandas==3.1.2",
#   "pyarrow==26.0.1",
# ]
#
# [tool.uv]
# # Pins what these depend on too: nothing published later is used.
# exclude-newer = "2026-12-20T00:00:00Z"
# ///
"""Reads a downloaded modeling dataset as a modeler would, with pandas and
geopandas, and checks it against its manifest.

    uv run --script test/e2e/read_dataset.py <directory>

The directory holds manifest.json and <name>.parquet for each file it lists.
"""

import json
import pathlib
import sys

import geopandas
import pandas

directory = pathlib.Path(sys.argv[1])
manifest = json.loads((directory / "manifest.json").read_text())
assert manifest["schema_version"] == "1.0", manifest["schema_version"]

tables = {}
for file in manifest["files"]:
    name = file["name"]
    path = directory / f"{name}.parquet"
    read = geopandas.read_parquet if file["format"] == "geoparquet" else pandas.read_parquet
    table = tables[name] = read(path)
    assert len(table) == file["row_count"], f"{name}: {len(table)} rows, the manifest says {file['row_count']}"
    columns = [column["name"] for column in file["columns"]]
    assert list(table.columns) == columns, f"{name}: columns {list(table.columns)}, the manifest says {columns}"

geometry = tables["parcel_geometry"]
assert geometry.crs == "EPSG:4326", geometry.crs
assert geometry.geometry.is_valid.all(), "invalid geometry"
assert set(geometry.geom_type) == {"MultiPolygon"}, set(geometry.geom_type)

# The two joins the public API README shows.
as_of = pandas.Timestamp(manifest["legal_as_of"])


def at(table, when):
    """The versions in effect at a time: one, or one per row."""
    return table[
        (table["valid_from"].isna() | (table["valid_from"] <= when))
        & (table["valid_to"].isna() | (table["valid_to"] > when))
    ]


universe = at(tables["parcels"], as_of)
assert len(universe) > 0 and universe["parcel_id"].is_unique, "the universe has no parcels, or one twice"

sold = tables["sale_parcels"].merge(tables["sales"], on="sale_id").merge(tables["parcels"], on="parcel_id")
sold = at(sold, sold["transfer_timestamp"])
assert len(sold) > 0 and not sold.duplicated(["sale_id", "parcel_id"]).any(), "no sold parcels, or one twice"

print(f"read {len(tables)} files: {len(universe)} parcels, {len(sold)} sold")

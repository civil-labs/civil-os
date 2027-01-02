# /// script
# requires-python = ">=3.12"
# dependencies = [
#   "numpy==2.4.1",
#   "opengrids-engine @ git+https://github.com/JohnKossa/opengrids_engine@1b36cce4b284a06a10b653f48d43403312c884b1",
#   "pandas==3.1.2",
#   "pyarrow==26.0.1",
#   "scikit-learn==1.8.0",
# ]
#
# [tool.uv]
# # Pins what these depend on too: nothing published later is used.
# exclude-newer = "2026-12-20T00:00:00Z"
# ///
"""Builds comparable-sales grids with opengrids from a modeling run's files and
its dataset's, as a grid application would, and nothing else.

    uv run --script test/modelingruns/build_grid.py <dataset directory> <run directory>

Each directory holds manifest.json and its Parquet files. It prints what it made
of each model group, as JSON, and fails if the files lack something grids need.
"""

import json
import pathlib
import sys

import pandas
from opengrids import CompGridEngine, Dataset, FieldMeta, SpatialLevel

SUBJECTS = 3  # for each group

dataset, run = (pathlib.Path(argument) for argument in sys.argv[1:3])
manifest = json.loads((run / "manifest.json").read_text())
assert manifest["dataset_id"] == json.loads((dataset / "manifest.json").read_text())["dataset_id"]
as_of = pandas.Timestamp(json.loads((dataset / "manifest.json").read_text())["legal_as_of"])


def read(folder, name):
    return pandas.read_parquet(folder / f"{name}.parquet")


def at(table, when):
    """The versions in effect at a time: one for all, or one for each row."""
    return table[
        (table["valid_from"].isna() | (table["valid_from"] <= when))
        & (table["valid_to"].isna() | (table["valid_to"] > when))
    ]


def joined(rows, name):
    """Adds the version of a dataset file's record that was in effect at each row's time."""
    found = rows[["row", "when", "parcel_id"]].merge(read(dataset, name), on="parcel_id")
    found = at(found, found["when"])
    return found.drop(columns=["when", "parcel_id", "valid_from", "valid_to"]).set_index("row")


def characteristics(rows, features, key):
    """Each variable's value for each row, which has a parcel_id and a time."""
    rows = rows.assign(row=range(len(rows)))
    out = rows[[key]].copy()
    features = read(run, features).set_index(key) if (run / f"{features}.parquet").exists() else None
    parcels = joined(rows, "parcels")
    for variable in manifest["variables"]:
        name, field = variable["name"], variable["field"]
        if field["source"] == "run":
            out[name] = features[name].reindex(rows[key]).to_numpy()
            continue
        file, column = field["name"].split(".", 1)
        if file == "parcels":
            values = parcels[column]
        elif file in ("land_uses", "land_use_types"):
            uses = read(dataset, "land_uses").merge(
                read(dataset, "land_use_types"), on="land_use_type_id", how="left", suffixes=("", "_of_type")
            )
            uses = uses.set_index("land_use_id")
            values = parcels["land_use_id"].map(uses[column if file == "land_uses" else f"{column}_of_type"])
        elif file == "neighborhoods":
            places = read(dataset, "neighborhoods").set_index("neighborhood_id")
            places = places[places["neighborhood_definition_id"] == field["neighborhood_definition_id"]]
            links = joined(rows, "parcel_neighborhoods")
            values = links[links["neighborhood_id"].isin(places.index)]["neighborhood_id"].map(places[column])
        else:
            values = joined(rows, file)[column]
        out[name] = values.reindex(rows["row"]).to_numpy()
    return out


# The sales a grid can use: those of one parcel, and only vacant ones for land.
sales = read(run, "sales").merge(read(dataset, "sales"), on="sale_id", validate="one_to_one")
sold = read(dataset, "sale_parcels")
sold = sold[~sold["sale_id"].duplicated(keep=False)]
sales = sales.merge(sold[["sale_id", "parcel_id"]], on="sale_id")
if manifest["value_kind"] == "land":
    sales = sales[sales["is_vacant"]]
sales["when"] = sales["transfer_timestamp"]
contributions = read(run, "contributions_sales")
values = read(run, "predictions").assign(when=as_of)
WHERE = ["grid_latitude", "grid_longitude"]  # names that no variable has
places = (
    read(dataset, "parcel_geometry")
    .pipe(at, as_of)
    .set_index("parcel_id")[["centroid_latitude", "centroid_longitude"]]
    .set_axis(WHERE, axis=1)
)

results = []
for group in manifest["model_groups"]:
    mine = sales[sales["model_group"] == group["id"]].reset_index(drop=True)
    valued = values[values["model_group"] == group["id"]].reset_index(drop=True)
    parts = contributions[contributions["sale_id"].isin(mine["sale_id"])]
    # A variable that's null for the whole group isn't in its models.
    used = [v for v in manifest["variables"] if parts[v["name"]].notna().any()]
    names = [v["name"] for v in used]
    missing_contributions = len(mine) - len(parts) + int(parts[["base_value", "prediction", *names]].isna().any(axis=1).sum())

    table = mine.merge(characteristics(mine, "sale_features", "sale_id")[["sale_id", *names]], on="sale_id")
    universe = valued.merge(characteristics(valued, "parcel_features", "parcel_id")[["parcel_id", *names]], on="parcel_id")
    table, universe = (t.join(places, on="parcel_id") for t in (table, universe))
    # A model can be given a variable that no sale in the group has, such as the
    # land area of condos. It has contributions, but there's nothing to adjust on.
    without_values = [name for name in names if table[name].isna().all()]
    parts = parts.drop(columns=[v["name"] for v in manifest["variables"] if v not in used])
    used = [v for v in used if v["name"] not in without_values]
    names = [v["name"] for v in used]
    complete = table[[*names, *WHERE]].notna().all(axis=1)
    table, parts = table[complete], parts[parts["sale_id"].isin(table[complete]["sale_id"])]
    for v in used:  # opengrids takes a yes or no as 1 or 0
        for t in (table, universe):
            if v["type"] == "boolean":
                t[v["name"]] = t[v["name"]].astype("float64")

    table["price"] = table["adjusted_price"].astype("float64").fillna(table["transfer_amount"].astype("float64"))
    places_by = [v["name"] for v in used if v["field"].get("name", "").startswith("neighborhoods.")]
    data = Dataset(
        table,
        parts.merge(table[["sale_id", "parcel_id"]], on="sale_id"),
        universe.rename(columns={"value": "prediction"}),
        fields={
            v["name"]: FieldMeta(v["label"], is_categorical=v["type"] == "string", is_boolean=v["type"] == "boolean")
            for v in used
        },
        spatial_ladder=[SpatialLevel(name) for name in places_by],
        valuation_date=manifest["valuation_date"],
        key="parcel_id",
        sale_key="sale_id",
        lat_field=WHERE[0],
        lng_field=WHERE[1],
        sale_price_field="price",
        sale_price_time_adj_field="price",
        sale_date_field="transfer_timestamp",
    )
    filters = [{"id": "radius", "kind": "geo_radius", "params": {"radius": 1.0}}]
    if places_by:
        filters.insert(0, {"id": "place", "kind": "spatial"})
    engine = CompGridEngine(data, {"filters": filters, "adj_fields": names})
    engine.check().raise_if_errors()

    subjects = universe[universe[[*names, *WHERE]].notna().all(axis=1)]["parcel_id"].sort_values()
    grids = [engine.grid(key) for key in subjects.iloc[:: max(1, len(subjects) // SUBJECTS)].head(SUBJECTS)]
    for grid in grids:
        rates = grid.rates()
        assert set(rates.index) == set(names), f"{group['id']}: rates for {list(rates.index)}, not {names}"
        assert rates["fitted_rate"].notna().all(), f"{group['id']}: no rate for some variables\n{rates}"
    results.append(
        {
            "group": group["id"],
            "sales": len(mine),
            "variables_without_values": without_values,
            "missing_contributions": missing_contributions,
            "missing_characteristics": int((~complete).sum()),
            "grids": [
                {
                    "comparables": len(grid.comps),
                    "rates": grid.rates()["rate"].to_dict(),
                    "sources": sorted(set(grid.rates()["source"])),
                }
                for grid in grids
            ],
        }
    )
print(json.dumps(results, indent=2))

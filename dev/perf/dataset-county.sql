-- A generated county for the modeling dataset memory check
-- (docs/archive/modeling-datasets/plan.md, step 2.4; internal/datasetexport/perf_test.go).
-- Everything here is invented. Loaded on top of database/fixtures/synthetic.sql
-- with the number of parcels in the setting perf.parcels.
--
-- Per parcel, as docs/archive/modeling-datasets/spec.md assumes (Size and time): 0.9
-- improvements, 1.2 versions of each record with legal time, 0.5 sales in five
-- years, each of 1.2 parcels with 1.5 codes, one address, ten properties and a
-- polygon of ten vertices.

-- No history rows or foreign key checks: the rows below are consistent.
SET session_replication_role = replica;
SET search_path = core, geo, extensions, public;

-- The exclusion constraints and the GiST and GIN indexes are built again after
-- the load, which is much faster than keeping them up to date during it.
CREATE TEMP TABLE rebuilt AS
SELECT format('ALTER TABLE %s DROP CONSTRAINT %I', conrelid::regclass, conname) AS remove,
       format('ALTER TABLE %s ADD CONSTRAINT %I %s', conrelid::regclass, conname, pg_get_constraintdef(oid)) AS restore
FROM pg_constraint WHERE contype = 'x'
UNION ALL
SELECT format('DROP INDEX %s', i.indexrelid::regclass), pg_get_indexdef(i.indexrelid)
FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_am a ON a.oid = c.relam
WHERE a.amname IN ('gist', 'gin') AND c.relnamespace IN ('core'::regnamespace, 'geo'::regnamespace)
  AND NOT EXISTS (SELECT 1 FROM pg_constraint x WHERE x.conindid = i.indexrelid);
DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT remove FROM rebuilt LOOP EXECUTE r.remove; END LOOP;
END $$;

CREATE TEMP TABLE county AS
SELECT n, 1000000 + n AS id, md5(n::text) AS h, n % 5 = 0 AS changed, n % 10 <> 0 AS improved,
       timestamptz '2020-01-01Z' AS start, timestamptz '2024-07-01Z' AS change
FROM generate_series(1, current_setting('perf.parcels')::bigint) n;

-- Each record's versions: one, or two for every fifth.
CREATE TEMP TABLE versions AS
SELECT n, id, h, improved, 1 AS v, tstzrange(start, CASE WHEN changed THEN change END) AS r FROM county
UNION ALL
SELECT n, id, h, improved, 2, tstzrange(change, NULL) FROM county WHERE changed;

INSERT INTO core.addresses (address_id, public_id, legacy_id, trace_id) OVERRIDING SYSTEM VALUE
SELECT id, gen_random_uuid(), 'A-' || n, 'perf' FROM county;
INSERT INTO core.address_attributes (address_id, country_id, administrative_area_id, locality, postal_code, formatted_address, coordinates, legal_valid_range, trace_id)
SELECT c.id, k.country_id, k.administrative_area_id, 'Perfville ' || n % 40, lpad((n % 90000)::text, 5, '0'),
       n || ' ' || initcap(translate(left(h, 8), '0123456789', 'aeioulnrst')) || ' Street, Perfville ' || n % 40,
       ST_SetSRID(ST_MakePoint(-140 + (n % 1000) * 0.0004, -45 + (n / 1000) * 0.0004), 4326),
       tstzrange(start, NULL), 'perf'
FROM county c, core.administrative_areas k;

INSERT INTO core.parcels (parcel_id, public_id, legacy_id, trace_id) OVERRIDING SYSTEM VALUE
SELECT id, gen_random_uuid(), 'P-' || n, 'perf' FROM county;
INSERT INTO core.parcel_attributes (parcel_id, address_id, land_use_id, land_area_sq_m, frontage_m, depth_m, properties, legal_valid_range, trace_id)
SELECT id, id, (SELECT min(land_use_id) FROM core.land_uses) + n % 3, 500 + (n * 7919 % 100000) / 100.0 + v, 15 + n % 300 / 10.0, 30 + n % 200 / 10.0,
       jsonb_build_object('view', (ARRAY['none', 'lake', 'hill'])[1 + n % 3], 'corner', n % 7 = 0, 'slope', (n % 300) / 10.0,
         'soil', left(h, 6), 'sewer', n % 9 <> 0, 'water', n % 11 <> 0, 'road_width', 5 + n % 20,
         'shape', (ARRAY['regular', 'irregular'])[1 + n % 2], 'flood', n % 13 = 0, 'score', n * 31 % 1000),
       r, 'perf'
FROM versions;

-- A tenth vertex-by-vertex wobble, so polygons don't compress away.
INSERT INTO geo.parcel_geometry (parcel_id, feature_id, geom_web, legal_valid_range, trace_id)
SELECT id, 10000000 + id, ST_Multi(ST_SetSRID(ST_MakePolygon(ST_MakeLine(ARRAY[
         ST_MakePoint(x, y), ST_MakePoint(x + s, y + w), ST_MakePoint(x + 2 * s, y - w), ST_MakePoint(x + 3 * s, y),
         ST_MakePoint(x + 3 * s - w, y + s), ST_MakePoint(x + 3 * s + w, y + 2 * s), ST_MakePoint(x + 3 * s, y + 3 * s),
         ST_MakePoint(x + s, y + 3 * s - w), ST_MakePoint(x, y + 3 * s), ST_MakePoint(x, y)])), 4326)), r, 'perf'
FROM (SELECT *, -140 + (n % 1000) * 0.0004 AS x, -45 + (n / 1000) * 0.0004 AS y, 0.0001 AS s,
             (('x' || left(h, 6))::bit(24)::int + v) / 16777216.0 * 0.00002 AS w FROM versions) g;

INSERT INTO core.parcel_neighborhoods (parcel_id, neighborhood_id, neighborhood_definition_id, legal_valid_range, trace_id)
SELECT v.id, n.neighborhood_id, n.neighborhood_definition_id, v.r, 'perf'
FROM versions v JOIN LATERAL (SELECT * FROM core.neighborhoods ORDER BY neighborhood_id LIMIT 1 OFFSET (v.n + v.v) % 2) n ON true;

INSERT INTO core.improvements (improvement_id, public_id, legacy_id, trace_id) OVERRIDING SYSTEM VALUE
SELECT id, gen_random_uuid(), 'I-' || n, 'perf' FROM county WHERE improved;
INSERT INTO core.improvement_attributes (improvement_id, address_id, improvement_type_id, improvement_condition_id, improvement_quality_id, area_sq_m, full_bathrooms, bedrooms, year_built, effective_year_built, units, properties, legal_valid_range, trace_id)
SELECT id, id, (SELECT min(improvement_type_id) FROM core.improvement_types) + n % 2,
       (SELECT min(improvement_condition_id) FROM core.improvement_conditions) + n % 3,
       (SELECT min(improvement_quality_id) FROM core.improvement_qualities) + n % 2,
       80 + (n * 104729 % 20000) / 100.0 + v, 1 + n % 3, 1 + n % 5, 1900 + n % 125, 1950 + n % 75, 1,
       jsonb_build_object('roof', (ARRAY['shingle', 'metal', 'tile'])[1 + n % 3], 'stories', 1 + n % 3, 'pool', n % 8 = 0, 'garage', n % 4), r, 'perf'
FROM versions WHERE improved;
INSERT INTO core.parcel_improvements (parcel_id, improvement_id, is_primary, legal_valid_range, trace_id)
SELECT id, id, true, tstzrange(start, NULL), 'perf' FROM county WHERE improved;

-- Every second parcel has a sale, and every fifth of those also its neighbor.
CREATE TEMP TABLE county_sales AS
SELECT n, id, timestamptz '2021-01-01Z' + (n * 7919 % 1800) * interval '1 day' AS at FROM county WHERE n % 2 = 0;
INSERT INTO core.real_property_transfers (real_property_transfer_id, public_id, legacy_id, transfer_timestamp, transfer_amount, deed_book, deed_page, trace_id) OVERRIDING SYSTEM VALUE
SELECT id, gen_random_uuid(), 'S-' || n, at, 50000 + n * 7919 % 900000, 'B' || n / 500, (n % 500)::text, 'perf' FROM county_sales;
INSERT INTO core.real_property_transfer_party_parcels (real_property_transfer_id, parcel_id, party_id, is_grantor, transferred_share, trace_id)
SELECT s.id, s.id - o, p.party_id, p.n = 1, 1, 'perf'
FROM county_sales s CROSS JOIN (VALUES (0), (1)) d(o)
CROSS JOIN (SELECT party_id, row_number() OVER (ORDER BY party_id) AS n FROM core.parties LIMIT 2) p
WHERE o = 0 OR s.n % 10 = 0;
INSERT INTO core.real_property_transfer_code_assignments (real_property_transfer_id, real_property_transfer_code_id, trace_id)
SELECT s.id, c.real_property_transfer_code_id, 'perf'
FROM county_sales s JOIN (SELECT real_property_transfer_code_id, row_number() OVER (ORDER BY real_property_transfer_code_id) AS n
                          FROM core.real_property_transfer_codes) c ON c.n = 1 OR (c.n = 2 AND s.n % 4 = 0);

INSERT INTO core.parcel_valuations (parcel_id, valuation_id, market_value, assessed_value, legal_valid_range, trace_id)
SELECT id, (SELECT min(valuation_id) FROM core.valuations), 50000 + n * 7919 % 500000, (50000 + n * 7919 % 500000) * 0.9, tstzrange(start, NULL), 'perf' FROM county;
INSERT INTO core.improvement_valuations (improvement_id, valuation_id, market_value, assessed_value, legal_valid_range, trace_id)
SELECT id, (SELECT min(valuation_id) FROM core.valuations), 80000 + n * 104729 % 700000, (80000 + n * 104729 % 700000) * 0.9, tstzrange(start, NULL), 'perf' FROM county WHERE improved;

DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT restore FROM rebuilt LOOP EXECUTE r.restore; END LOOP;
END $$;

DROP TABLE county, versions, county_sales, rebuilt;
RESET session_replication_role;

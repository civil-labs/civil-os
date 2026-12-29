//go:build integration

package datasetexport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/objectstore"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// The cases of docs/archive/modeling-datasets/spec.md, Testing. Each test has its own
// copy of the fixtures and adds the rows it needs.

var (
	asOf  = time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	since = time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
)

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}

// row is one row read back, by column. Nulls are left out.
type row map[string]string

// export is a dataset read back from memory.
type export struct {
	Dataset
	data map[string][]byte
}

func (e *export) store(_ context.Context, name string, _ Format, r io.Reader) error {
	data, err := io.ReadAll(r)
	e.data[name] = data
	return err
}

func (e *export) rows(t *testing.T, name string) []row {
	t.Helper()
	data, ok := e.data[name]
	if !ok {
		t.Fatalf("no file %s", name)
	}
	return rowsOf(t, data)
}

func rowsOf(t *testing.T, data []byte) []row {
	t.Helper()
	_, tbl := readBack(t, data)
	rows := make([]row, tbl.NumRows())
	for i := range rows {
		rows[i] = row{}
	}
	for i := range int(tbl.NumCols()) {
		n := 0
		for _, chunk := range tbl.Column(i).Data().Chunks() {
			for j := range chunk.Len() {
				if chunk.IsValid(j) {
					rows[n][tbl.Schema().Field(i).Name] = chunk.ValueStr(j)
				}
				n++
			}
		}
	}
	return rows
}

// where keeps the rows whose column has the value.
func where(rows []row, column, value string) []row {
	return slices.DeleteFunc(slices.Clone(rows), func(r row) bool { return r[column] != value })
}

// values returns a column's values, sorted, with <null> for null.
func values(rows []row, column string) []string {
	var out []string
	for _, r := range rows {
		v, ok := r[column]
		if !ok {
			v = "<null>"
		}
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

func wantValues(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: got %q; want %q", what, got, want)
	}
}

var bigEnough = Options{MaxFileSize: 1 << 30}

func request() Request {
	return Request{DatasetID: uuid.New(), LegalAsOf: asOf, SalesSince: since}
}

func run(t *testing.T, pool *pgxpool.Pool, req Request) *export {
	t.Helper()
	e := &export{data: map[string][]byte{}}
	var err error
	if e.Dataset, err = Export(context.Background(), pool, req, e.store, bigEnough); err != nil {
		t.Fatal(err)
	}
	return e
}

// addSale inserts a transfer of the parcels at a time, with one grantor and
// one grantee.
func addSale(t *testing.T, pool *pgxpool.Pool, n int, at time.Time, parcels ...int) string {
	t.Helper()
	id := tu.TransferID(n)
	exec(t, pool, `INSERT INTO core.real_property_transfers (public_id, transfer_timestamp, trace_id) VALUES ($1::uuid, $2, 'test')`, id, at)
	for _, p := range parcels {
		exec(t, pool, `INSERT INTO core.real_property_transfer_party_parcels
				(real_property_transfer_id, parcel_id, party_id, is_grantor, transferred_share, trace_id)
			SELECT t.real_property_transfer_id, p.parcel_id, pt.party_id, pt.public_id = $3::uuid, 1, 'test'
			FROM core.real_property_transfers t, core.parcels p, core.parties pt
			WHERE t.public_id = $1::uuid AND p.public_id = $2::uuid AND pt.public_id IN ($3::uuid, $4::uuid)`,
			id, tu.ParcelID(p), tu.PartyID(1), tu.PartyID(2))
	}
	return id
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func stamp(at time.Time) string { return at.Format("2006-01-02T15:04:05Z") }

// TestExportThroughObjectStore: every file is stored, and read back has the
// rows, size and checksum that the result and the manifest state.
func TestExportThroughObjectStore(t *testing.T) {
	ctx := context.Background()
	pool := openPool(t, tu.FixtureDatabase(t))
	store, purpose := openStore(t)

	req := request()
	valuation := uuid.MustParse(tu.FixtureID(tu.ValuationPrefix, 1))
	req.ValuationID = &valuation
	keys := map[string]string{}
	var progress []string
	started := time.Now()
	got, err := Export(ctx, pool, req, func(ctx context.Context, name string, format Format, r io.Reader) error {
		key, err := objectstore.RecordedKey(purpose, req.DatasetID.String(), uuid.New(), format.Extension())
		if err != nil {
			return err
		}
		keys[name] = key
		return store.Write(ctx, purpose, key, format.ContentType(), r)
	}, Options{MaxFileSize: purpose.MaxSize, Progress: func(done, total int) {
		progress = append(progress, fmt.Sprintf("%d/%d", done, total))
	}})
	if err != nil {
		t.Fatal(err)
	}
	if d := got.ReadAt.Sub(started); d < -time.Minute || d > time.Minute {
		t.Errorf("read at %v; started at %v", got.ReadAt, started)
	}

	names := FileNames()
	if len(progress) != len(names)+1 || progress[0] != fmt.Sprintf("0/%d", len(names)) || progress[len(names)] != fmt.Sprintf("%[1]d/%[1]d", len(names)) {
		t.Errorf("progress %v", progress)
	}
	data := map[string][]byte{}
	for i, f := range got.Files {
		if f.Name != names[i] {
			t.Errorf("file %d is %s; want %s", i, f.Name, names[i])
		}
		r, err := store.Read(ctx, purpose, keys[f.Name])
		if err != nil {
			t.Fatal(err)
		}
		if data[f.Name], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
		r.Close()
		if sum := sha256.Sum256(data[f.Name]); int64(len(data[f.Name])) != f.SizeBytes || !bytes.Equal(sum[:], f.SHA256) {
			t.Errorf("%s: stored %d bytes with checksum %x; the result says %d and %x", f.Name, len(data[f.Name]), sum, f.SizeBytes, f.SHA256)
		}
	}

	var m manifest
	if err := json.Unmarshal(data[ManifestName], &m); err != nil {
		t.Fatal(err)
	}
	if m.SchemaVersion != "1.0" || m.DatasetID != req.DatasetID || !m.ReadAt.Equal(got.ReadAt) || m.Valuation == nil || m.Valuation.ID != valuation {
		t.Errorf("manifest %+v", m)
	}
	want := map[string]int{
		"parcels": 20, "parcel_geometry": 19, "improvements": 19, "parcel_improvements": 19,
		"sales": 6, "sale_parcels": 7, "sale_improvements": 2, "sale_codes": 3,
		"land_uses": 3, "land_use_types": 3, "improvement_types": 2, "improvement_qualities": 1,
		"transfer_codes": 3, "neighborhood_definitions": 2,
	}
	for i, f := range m.Files {
		rows := rowsOf(t, data[f.Name])
		r := got.Files[i]
		if f.Name != r.Name || *f.RowCount != int64(len(rows)) || *r.RowCount != int64(len(rows)) || f.SizeBytes != r.SizeBytes || f.SHA256 != hex.EncodeToString(r.SHA256) {
			t.Errorf("manifest entry %+v; the result says %+v and the file has %d rows", f, r, len(rows))
		}
		if n, ok := want[f.Name]; ok && len(rows) != n {
			t.Errorf("%s has %d rows; want %d", f.Name, len(rows), n)
		}
		if len(rows) == 0 {
			t.Errorf("%s has no rows, so this test doesn't check it", f.Name)
		}
		_, tbl := readBack(t, data[f.Name])
		for j, c := range f.Columns {
			field := tbl.Schema().Field(j)
			if field.Name != c.Name || field.Nullable != c.Nullable {
				t.Errorf("%s column %d is %s; the manifest says %+v", f.Name, j, field, c)
			}
		}
	}
	checkKeys(t, data)
}

// checkKeys: every key resolves in the file it names, and no version is
// written twice.
func checkKeys(t *testing.T, data map[string][]byte) {
	t.Helper()
	files := map[string][]row{}
	for name, d := range data {
		if name != ManifestName {
			files[name] = rowsOf(t, d)
		}
	}
	for key, file := range map[string]string{
		"parcel_id": "parcels", "improvement_id": "improvements", "sale_id": "sales", "address_id": "addresses",
		"land_use_id": "land_uses", "land_use_type_id": "land_use_types", "improvement_type_id": "improvement_types",
		"improvement_condition_id": "improvement_conditions", "improvement_quality_id": "improvement_qualities",
		"neighborhood_id": "neighborhoods", "neighborhood_definition_id": "neighborhood_definitions",
		"transfer_code_id": "transfer_codes", "transfer_code_type_id": "transfer_code_types",
	} {
		known := map[string]bool{}
		for _, r := range files[file] {
			known[r[key]] = true
		}
		for name, rows := range files {
			for _, r := range rows {
				if v, ok := r[key]; ok && !known[v] {
					t.Errorf("%s.%s %s isn't in %s", name, key, v, file)
				}
			}
		}
	}
	for name, rows := range files {
		seen := map[string]bool{}
		for _, r := range rows {
			k := fmt.Sprint(slices.Sorted(maps.Keys(r)), r)
			if seen[k] {
				t.Errorf("%s has a row twice: %v", name, r)
			}
			seen[k] = true
		}
	}
}

// TestVersions: each version in effect at legal_as_of or at a sale's date is
// there once, and only the records that changed have more than one.
func TestVersions(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	at := day(2022, 3, 1)
	// Two sales on each version, to show neither is written twice.
	addSale(t, pool, 101, at, tu.HistoricalParcel, tu.RedrawnParcel, tu.HistoricalImprovement, tu.MovingImprovementEarlierParcel)
	addSale(t, pool, 102, at.AddDate(0, 1, 0), tu.HistoricalParcel, tu.RedrawnParcel, tu.HistoricalImprovement, tu.MovingImprovementEarlierParcel)
	e := run(t, pool, request())

	changed := where(e.rows(t, "parcels"), "parcel_id", tu.ParcelID(tu.HistoricalParcel))
	wantValues(t, "parcel 1 areas", values(changed, "land_area_sq_m"), "350", "410")
	wantValues(t, "parcel 1 valid_from", values(changed, "valid_from"), stamp(day(2020, 1, 1)), stamp(day(2024, 1, 1)))
	wantValues(t, "parcel 1 valid_to", values(changed, "valid_to"), stamp(day(2024, 1, 1)), "<null>")
	geometry := e.rows(t, "parcel_geometry")
	if n := len(where(geometry, "parcel_id", tu.ParcelID(tu.HistoricalParcel))); n != 1 {
		t.Errorf("parcel 1's unchanged geometry has %d rows; want 1", n)
	}
	if n := len(where(geometry, "parcel_id", tu.ParcelID(tu.RedrawnParcel))); n != 2 {
		t.Errorf("parcel 9's redrawn geometry has %d rows; want 2", n)
	}
	if n := len(where(e.rows(t, "parcels"), "parcel_id", tu.ParcelID(tu.RedrawnParcel))); n != 1 {
		t.Errorf("parcel 9's unchanged attributes have %d rows; want 1", n)
	}

	// A sale of a parcel reaches the improvements on it at the time.
	wantValues(t, "improvement 4 areas",
		values(where(e.rows(t, "improvements"), "improvement_id", tu.ImprovementID(tu.HistoricalImprovement)), "area_sq_m"), "100", "140")
	links := where(e.rows(t, "parcel_improvements"), "improvement_id", tu.ImprovementID(tu.MovingImprovement))
	wantValues(t, "improvement 18's parcels", values(links, "parcel_id"),
		tu.ParcelID(tu.MovingImprovementEarlierParcel), tu.ParcelID(tu.MovingImprovementParcel))
	if n := len(where(e.rows(t, "improvements"), "improvement_id", tu.ImprovementID(tu.MovingImprovement))); n != 1 {
		t.Errorf("improvement 18's unchanged attributes have %d rows; want 1", n)
	}
	checkKeys(t, e.data)
}

// TestImprovementOfItsOwnSale: a sale of an improvement alone reaches its
// version then, and the link to the parcel it was on.
func TestImprovementOfItsOwnSale(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	id := addSale(t, pool, 101, day(2022, 3, 1))
	exec(t, pool, `INSERT INTO core.real_property_transfer_party_improvements
			(real_property_transfer_id, improvement_id, party_id, is_grantor, transferred_share, trace_id)
		SELECT t.real_property_transfer_id, i.improvement_id, pt.party_id, false, 0.25, 'test'
		FROM core.real_property_transfers t, core.improvements i, core.parties pt
		WHERE t.public_id = $1::uuid AND i.public_id = ANY($2::uuid[]) AND pt.public_id = ANY($3::uuid[])`,
		id, []string{tu.ImprovementID(tu.HistoricalImprovement), tu.ImprovementID(tu.MovingImprovement)},
		[]string{tu.PartyID(1), tu.PartyID(2)})
	e := run(t, pool, request())

	wantValues(t, "shares", values(where(e.rows(t, "sale_improvements"), "sale_id", id), "transferred_share"), "0.5", "0.5")
	wantValues(t, "improvement 4 areas",
		values(where(e.rows(t, "improvements"), "improvement_id", tu.ImprovementID(tu.HistoricalImprovement)), "area_sq_m"), "100", "140")
	if n := len(where(e.rows(t, "parcel_improvements"), "improvement_id", tu.ImprovementID(tu.MovingImprovement))); n != 2 {
		t.Errorf("improvement 18 has %d links; want the one at the sale and the one now", n)
	}
	checkKeys(t, e.data)
}

// TestWhichParcels: retired parcels are there if sold in the window, voided
// ones never, and a parcel without geometry has no geometry row.
func TestWhichParcels(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	exec(t, pool, `UPDATE core.parcel_attributes SET legal_valid_range = tstzrange(lower(legal_valid_range), '2023-01-01Z')
		WHERE parcel_id IN (SELECT parcel_id FROM core.parcels WHERE public_id = ANY($1::uuid[]))`,
		[]string{tu.ParcelID(13), tu.ParcelID(14)})
	addSale(t, pool, 101, day(2022, 3, 1), 13)
	e := run(t, pool, request())

	parcels := e.rows(t, "parcels")
	for n, want := range map[int]int{13: 1, 14: 0, tu.VoidedParcel: 0, tu.NoGeometryParcel: 1} {
		if got := len(where(parcels, "parcel_id", tu.ParcelID(n))); got != want {
			t.Errorf("parcel %d has %d rows; want %d", n, got, want)
		}
	}
	if n := len(where(e.rows(t, "parcel_geometry"), "parcel_id", tu.ParcelID(tu.NoGeometryParcel))); n != 0 {
		t.Errorf("parcel 21 has %d geometry rows; want none", n)
	}
	// Voided everywhere, with the improvement only it has.
	for _, f := range []string{"parcel_geometry", "parcel_neighborhoods", "parcel_improvements", "sale_parcels"} {
		if n := len(where(e.rows(t, f), "parcel_id", tu.ParcelID(tu.VoidedParcel))); n != 0 {
			t.Errorf("voided parcel 20 has %d rows in %s", n, f)
		}
	}
	for _, f := range []string{"improvements", "parcel_improvements", "sale_improvements"} {
		if n := len(where(e.rows(t, f), "improvement_id", tu.ImprovementID(17))); n != 0 {
			t.Errorf("improvement 17, only on voided parcel 20, has %d rows in %s", n, f)
		}
	}
	checkKeys(t, e.data)
}

// TestImprovementOnTwoParcels: each link is a row, and the improvement one.
// The schema allows an improvement one parcel at a time today, which may be
// relaxed; the exporter doesn't depend on it, so this drops the constraint.
func TestImprovementOnTwoParcels(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	exec(t, pool, `ALTER TABLE core.parcel_improvements DROP CONSTRAINT no_overlapping_improvements`)
	exec(t, pool, `INSERT INTO core.parcel_improvements (parcel_id, improvement_id, is_primary, legal_valid_range, trace_id)
		SELECT p.parcel_id, i.improvement_id, false, tstzrange('2020-01-01Z', NULL), 'test'
		FROM core.parcels p, core.improvements i WHERE p.public_id = $1::uuid AND i.public_id = $2::uuid`,
		tu.ParcelID(16), tu.ImprovementID(5))
	e := run(t, pool, request())
	links := where(e.rows(t, "parcel_improvements"), "improvement_id", tu.ImprovementID(5))
	wantValues(t, "improvement 5's parcels", values(links, "parcel_id"), tu.ParcelID(5), tu.ParcelID(16))
	wantValues(t, "is_primary", values(links, "is_primary"), "true", "false")
	if n := len(where(e.rows(t, "improvements"), "improvement_id", tu.ImprovementID(5))); n != 1 {
		t.Errorf("improvement 5 has %d rows; want 1", n)
	}
}

// TestWhichSales: the window includes both its ends, and a sale whose
// property is all hidden is left out, but not one with none recorded.
func TestWhichSales(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	first := addSale(t, pool, 101, since, 1)
	last := addSale(t, pool, 102, asOf, 1)
	addSale(t, pool, 103, since.Add(-time.Microsecond), 1)
	addSale(t, pool, 104, asOf.Add(time.Microsecond), 1)
	bare := addSale(t, pool, 105, day(2022, 1, 1))
	e := run(t, pool, request())

	sales := e.rows(t, "sales")
	wantValues(t, "sales", values(sales, "sale_id"), first, last, bare,
		tu.TransferID(1), tu.TransferID(2), tu.TransferID(3), tu.TransferID(5), tu.TransferID(6), tu.TransferID(7))
	parcels := e.rows(t, "sale_parcels")
	wantValues(t, "partly voided sale", values(where(parcels, "sale_id", tu.TransferID(tu.PartlyVoidedTransfer)), "parcel_id"), tu.ParcelID(19))
	wantValues(t, "two grantees", values(where(parcels, "sale_id", tu.TransferID(tu.MultiGranteeTransfer)), "transferred_share"), "1")
	wantValues(t, "no grantee", values(where(parcels, "sale_id", tu.TransferID(tu.MissingGranteeTransfer)), "transferred_share"), "<null>")
	wantValues(t, "amounts", values(where(sales, "sale_id", tu.TransferID(1)), "transfer_amount"), "250000")
	if n := len(where(parcels, "sale_id", bare)); n != 0 {
		t.Errorf("a sale with no property has %d sale_parcels rows", n)
	}
}

// TestCodeFilter: only transfers with at least one listed code.
func TestCodeFilter(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	code := func(n int) uuid.UUID { return uuid.MustParse(tu.FixtureID(tu.TransferCodePrefix, n)) }
	req := request()
	req.TransferCodeIDs = []uuid.UUID{code(3)}
	e := run(t, pool, req)
	wantValues(t, "sales with code 3", values(e.rows(t, "sales"), "sale_id"), tu.TransferID(1))
	// The sale keeps all its codes.
	wantValues(t, "their codes", values(e.rows(t, "sale_codes"), "transfer_code_id"), code(1).String(), code(3).String())
	if !strings.Contains(string(e.data[ManifestName]), code(3).String()) {
		t.Error("the manifest doesn't name the code")
	}

	req.TransferCodeIDs = []uuid.UUID{code(3), code(2)}
	wantValues(t, "sales with code 2 or 3", values(run(t, pool, req).rows(t, "sales"), "sale_id"), tu.TransferID(1), tu.TransferID(3))
}

func TestValuation(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	e := run(t, pool, request())
	for _, f := range []string{"parcel_values", "improvement_values"} {
		if _, ok := e.data[f]; ok {
			t.Errorf("%s written with no valuation named", f)
		}
	}

	req := request()
	id := uuid.MustParse(tu.FixtureID(tu.ValuationPrefix, 1))
	req.ValuationID = &id
	e = run(t, pool, req)
	value := where(e.rows(t, "parcel_values"), "parcel_id", tu.ParcelID(4))
	wantValues(t, "parcel 4's market value", values(value, "market_value"), "120000")
	wantValues(t, "parcel 4's assessed value", values(value, "assessed_value"), "108000")
	if len(e.rows(t, "improvement_values")) == 0 {
		t.Error("improvement_values is empty")
	}

	id = uuid.MustParse(tu.MissingID)
	_, err := Export(context.Background(), pool, req, (&export{data: map[string][]byte{}}).store, bigEnough)
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown valuation: got %v; want NotFound", err)
	}
}

// TestPriorValuation: a dataset holds the named valuation's values whatever
// its legal date, here after the earlier valuation's rows ended
// (docs/archive/valuation-read-rule/spec.md, "Modeling datasets").
func TestPriorValuation(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	req := request()
	req.LegalAsOf = day(2026, 1, 1)
	named := func(n int) *export {
		id := uuid.MustParse(tu.FixtureID(tu.ValuationPrefix, n))
		req.ValuationID = &id
		return run(t, pool, req)
	}
	market := func(e *export, file, column, id string) []string {
		return values(where(e.rows(t, file), column, id), "market_value")
	}
	unchanged, building := tu.ParcelID(tu.UnchangedParcel), tu.ImprovementID(tu.UnchangedParcel)
	demolished := tu.ImprovementID(tu.DemolishedImprovement)

	e := named(tu.CurrentValuation)
	wantValues(t, "parcel 13 in 2025", market(e, "parcel_values", "parcel_id", unchanged), "165000")
	wantValues(t, "improvement 13 in 2025", market(e, "improvement_values", "improvement_id", building), "106000")

	e = named(tu.EarlierValuation)
	wantValues(t, "parcel 13 in 2023", market(e, "parcel_values", "parcel_id", unchanged), "155000")
	wantValues(t, "improvement 13 in 2023", market(e, "improvement_values", "improvement_id", building), "96000")
	wantValues(t, "the demolished improvement", market(e, "improvement_values", "improvement_id", demolished))
	wantValues(t, "its parcel", market(e, "parcel_values", "parcel_id", tu.ParcelID(tu.DemolishedParcel)), "170000")

	// Retired since, the parcel is in the dataset only through a sale, which
	// brings the building it had then.
	exec(t, pool, `UPDATE core.parcel_attributes SET legal_valid_range = '[2020-01-01Z,2024-06-01Z)'
		WHERE parcel_id = (SELECT parcel_id FROM core.parcels WHERE public_id = $1::uuid)`, tu.ParcelID(tu.DemolishedParcel))
	wantValues(t, "a retired parcel with no sale", market(named(tu.EarlierValuation), "parcel_values", "parcel_id", tu.ParcelID(tu.DemolishedParcel)))
	addSale(t, pool, 110, day(2023, 6, 1), tu.DemolishedParcel)
	e = named(tu.EarlierValuation)
	wantValues(t, "a sold parcel, retired since", market(e, "parcel_values", "parcel_id", tu.ParcelID(tu.DemolishedParcel)), "170000")
	wantValues(t, "the building sold with it", market(e, "improvement_values", "improvement_id", demolished), "108000")
}

// TestSnapshot: a correction committed during the export changes none of its
// files, and the connection is left clean for the next one.
func TestSnapshot(t *testing.T) {
	ctx := context.Background()
	db := tu.FixtureDatabase(t)
	pool, other := openPool(t, db), openPool(t, db)
	e := &export{data: map[string][]byte{}}
	corrected := false
	_, err := Export(ctx, pool, request(), func(ctx context.Context, name string, f Format, r io.Reader) error {
		if !corrected {
			corrected = true
			exec(t, other, `UPDATE core.improvement_attributes SET area_sq_m = 9999`)
			exec(t, other, `UPDATE core.parcels SET is_voided = true, voided_at = now() WHERE NOT is_voided`)
		}
		return e.store(ctx, name, f, r)
	}, bigEnough)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(where(e.rows(t, "improvements"), "area_sq_m", "9999")); n != 0 {
		t.Errorf("%d improvements have the correction", n)
	}
	if n := len(e.rows(t, "parcel_improvements")); n != 19 {
		t.Errorf("%d parcel improvements; want 19", n)
	}

	after := run(t, pool, request())
	if n := len(after.rows(t, "parcels")); n != 0 {
		t.Errorf("the next export has %d parcels; want none, now all are voided", n)
	}
	var temp int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relnamespace = pg_my_temp_schema()`).Scan(&temp); err != nil || temp != 0 {
		t.Errorf("%d temporary tables left behind, %v", temp, err)
	}
}

// TestProperties: each key is a column of its own type, over the rows
// written and no others.
func TestProperties(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	set := func(n int, properties string) {
		exec(t, pool, `UPDATE core.parcel_attributes SET properties = $2::jsonb
			WHERE parcel_id = (SELECT parcel_id FROM core.parcels WHERE public_id = $1::uuid)`, tu.ParcelID(n), properties)
	}
	set(2, `{"n": 2.5, "view": "lake", "mixed": 1, "tags": ["a"], "nothing": null}`)
	set(3, `{"n": null, "mixed": "one"}`)
	set(4, `[1, 2]`)
	set(tu.VoidedParcel, `{"hidden": 1}`)
	e := run(t, pool, request())

	types := map[string]string{}
	for _, c := range e.Files[0].columns {
		if c.isProperty {
			types[c.name] = c.typ.String()
		}
	}
	want := map[string]string{
		"properties.fixture": "boolean", "properties.n": "double", "properties.view": "string",
		"properties.mixed": "string", "properties.tags": "string", "properties.nothing": "string",
	}
	if !maps.Equal(types, want) {
		t.Errorf("property columns %v; want %v", types, want)
	}
	parcels := e.rows(t, "parcels")
	p2, p3 := where(parcels, "parcel_id", tu.ParcelID(2))[0], where(parcels, "parcel_id", tu.ParcelID(3))[0]
	if p2["properties.n"] != "2.5" || p2["properties.view"] != "lake" || p2["properties.mixed"] != "1" || p2["properties.tags"] != `["a"]` {
		t.Errorf("parcel 2: %v", p2)
	}
	if _, ok := p3["properties.n"]; ok || p3["properties.mixed"] != `"one"` {
		t.Errorf("parcel 3: %v", p3)
	}
}

// TestLookupVersions: a lookup's row is the version at legal_as_of or its
// last before, and a key to a voided one is null.
func TestLookupVersions(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	// Address 6 ended in 2023, and address 7 is voided.
	exec(t, pool, `UPDATE core.address_attributes SET legal_valid_range = tstzrange(lower(legal_valid_range), '2023-01-01Z')
		WHERE address_id = (SELECT address_id FROM core.addresses WHERE public_id = $1::uuid)`, tu.AddressID(6))
	exec(t, pool, `UPDATE core.addresses SET is_voided = true, voided_at = now() WHERE public_id = $1::uuid`, tu.AddressID(7))
	e := run(t, pool, request())

	addresses := e.rows(t, "addresses")
	current := where(addresses, "address_id", tu.AddressID(tu.HistoricalAddress))
	if len(current) != 1 || strings.Contains(current[0]["formatted_address"], "Old") || current[0]["longitude"] == "" || current[0]["country_code"] != "ZZ" {
		t.Errorf("address 5: %v; want its current version alone", current)
	}
	if n := len(where(addresses, "address_id", tu.AddressID(6))); n != 1 {
		t.Errorf("address 6, no longer in effect, has %d rows; want its last version", n)
	}
	wantValues(t, "the voided address's parcel", values(where(e.rows(t, "parcels"), "parcel_id", tu.ParcelID(7)), "address_id"), "<null>")
	checkKeys(t, e.data)

	req := request()
	req.LegalAsOf = day(2022, 1, 1)
	earlier := where(run(t, pool, req).rows(t, "addresses"), "address_id", tu.AddressID(tu.HistoricalAddress))
	if len(earlier) != 1 || !strings.Contains(earlier[0]["formatted_address"], "Old") {
		t.Errorf("address 5 as of 2022: %v; want its earlier version", earlier)
	}
}

// TestSizeLimit: the file over the limit is named.
func TestSizeLimit(t *testing.T) {
	pool := openPool(t, tu.FixtureDatabase(t))
	_, err := Export(context.Background(), pool, request(), (&export{data: map[string][]byte{}}).store, Options{MaxFileSize: 100})
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "parcels") {
		t.Errorf("got %v; want FailedPrecondition naming parcels", err)
	}
}

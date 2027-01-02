//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/envconfig"
	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	"github.com/civil-labs/civil-os/internal/objectstore"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Modeling run reads (docs/archive/modeling-runs/spec.md, Testing). The rows are
// inserted as job-runner records them, with small stand-in files.

const (
	runManifest    = modelingv1.ModelingRunFileName_MODELING_RUN_FILE_NAME_MANIFEST
	runPredictions = modelingv1.ModelingRunFileName_MODELING_RUN_FILE_NAME_PREDICTIONS
	runSales       = modelingv1.ModelingRunFileName_MODELING_RUN_FILE_NAME_SALES
	runAllocations = modelingv1.ModelingRunFileName_MODELING_RUN_FILE_NAME_ALLOCATIONS
)

func runContent(id string, n modelingv1.ModelingRunFileName) []byte {
	return []byte(id + " " + modelingruns.FileName(n))
}

// addRun records a run of the dataset, created at a time, with one model group
// and the files. A land run names property and revises, when they're set.
func addRun(t *testing.T, pool *pgxpool.Pool, store *objectstore.Store, dataset, kind string, created time.Time, property, revises *string, names ...modelingv1.ModelingRunFileName) string {
	t.Helper()
	ctx := context.Background()
	id := uuid.NewString()
	var method *string
	if kind == "land" {
		m := "vacant_sales"
		method = &m
	}
	var rowID int64
	if err := pool.QueryRow(ctx, `INSERT INTO real_property_assessment.modeling_runs
			(public_id, modeling_dataset_id, revises_id, value_kind, property_run_id, land_method, valuation_date,
			 format_version, tool_name, tool_version, operation_id, created_at, trace_id)
		VALUES ($1::uuid, (SELECT modeling_dataset_id FROM real_property_assessment.modeling_datasets WHERE public_id = $2::uuid),
			(SELECT modeling_run_id FROM real_property_assessment.modeling_runs WHERE public_id = $3::uuid), $4,
			(SELECT modeling_run_id FROM real_property_assessment.modeling_runs WHERE public_id = $5::uuid), $6,
			'2026-01-31', '1.0', 'Fixture tool', '0.2.0', gen_random_uuid(), $7, 'test')
		RETURNING modeling_run_id`, id, dataset, revises, kind, property, method, created).Scan(&rowID); err != nil {
		t.Fatal(err)
	}
	// Inserted last first: reads give them by position.
	if _, err := pool.Exec(ctx, `INSERT INTO real_property_assessment.modeling_run_model_groups
			(modeling_run_id, position, group_key, name, models, ensemble, parcel_count, negative_value_count, sale_count,
			 parcel_largest_gap_ratio, parcel_rows_off_count)
		VALUES ($1, 1, 'condos', 'Condos', '{mra}', NULL, 3, 1, 0, NULL, NULL),
			($1, 0, 'houses', 'Houses', '{gbm,mra}', 'median', 20, 0, 9, 0.25, 2)`, rowID); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		data, name := runContent(id, n), modelingruns.FileName(n)
		sum := sha256.Sum256(data)
		fileID := uuid.New()
		key, err := objectstore.RecordedKey(modelingruns.Purpose, "", fileID, modelingruns.Extension(name))
		if err != nil {
			t.Fatal(err)
		}
		if store != nil {
			if err := store.Write(ctx, modelingruns.Purpose, key, modelingruns.ContentType(name), bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
		}
		var rows *int64
		if n != runManifest {
			c := int64(n)
			rows = &c
		}
		if _, err := pool.Exec(ctx, `INSERT INTO real_property_assessment.modeling_run_files
				(public_id, modeling_run_id, name, row_count, object_key, status, size_bytes, checksum_algorithm, checksum,
				 content_type, recorded_at, trace_id)
			VALUES ($1::uuid, $2, $3, $4, $5, 'recorded', $6, 'sha256', $7, $8, now(), 'test')`,
			fileID.String(), rowID, name, rows, key, len(data), sum[:], modelingruns.ContentType(name)); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestGetModelingRun(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ctx := context.Background()
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	dataset := addDataset(t, pool, nil, created, nil, fileManifest)
	property := addRun(t, pool, nil, dataset, "property", created, nil, nil, runManifest)
	earlier := addRun(t, pool, nil, dataset, "land", created, nil, nil, runManifest)
	id := addRun(t, pool, nil, dataset, "land", created, &property, &earlier, runSales, runManifest, runPredictions)
	get := func(id string) (*modelingv1.ModelingRun, error) {
		res, err := r.runs.GetModelingRun(ctx, connect.NewRequest(&modelingv1.GetModelingRunRequest{Id: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Run, nil
	}

	run, err := get(id)
	if err != nil {
		t.Fatal(err)
	}
	d := run.GetValuationDate()
	if run.GetId() != id || run.GetDatasetId() != dataset || run.GetRevisesId() != earlier || run.GetPropertyRunId() != property ||
		run.GetValueKind() != modelingv1.ModelingRunValueKind_MODELING_RUN_VALUE_KIND_LAND ||
		run.GetLandMethod() != modelingv1.ModelingLandMethod_MODELING_LAND_METHOD_VACANT_SALES || run.LandMethodDescription != nil ||
		d.GetYear() != 2026 || d.GetMonth() != 1 || d.GetDay() != 31 || run.GetFormatVersion() != "1.0" ||
		run.GetTool().GetName() != "Fixture tool" || run.GetTool().GetVersion() != "0.2.0" || run.Notes != nil ||
		!run.GetCreateTime().AsTime().Equal(created) {
		t.Errorf("run = %+v", run)
	}
	if len(run.ModelGroups) != 2 {
		t.Fatalf("%d groups, want 2", len(run.ModelGroups))
	}
	houses, condos := run.ModelGroups[0], run.ModelGroups[1]
	if _, err := uuid.Parse(houses.GetId()); err != nil || houses.GetKey() != "houses" || houses.GetName() != "Houses" ||
		!slices.Equal(houses.GetModels(), []string{"gbm", "mra"}) ||
		houses.GetEnsemble() != modelingv1.ModelingEnsemble_MODELING_ENSEMBLE_MEDIAN || houses.GetParcelCount() != 20 ||
		houses.GetSaleCount() != 9 || houses.GetParcelLargestGapRatio() != 0.25 || houses.GetParcelRowsOffCount() != 2 ||
		houses.SaleLargestGapRatio != nil || houses.SaleRowsOffCount != nil {
		t.Errorf("first group = %+v", houses)
	}
	if condos.GetKey() != "condos" || condos.Ensemble != nil || condos.GetNegativeValueCount() != 1 || condos.ParcelLargestGapRatio != nil {
		t.Errorf("second group = %+v", condos)
	}
	var names []modelingv1.ModelingRunFileName
	for _, f := range run.GetFiles() {
		names = append(names, f.Name)
		content := runContent(id, f.Name)
		sum := sha256.Sum256(content)
		if f.SizeBytes != int64(len(content)) || f.GetChecksum().GetValue() != hex.EncodeToString(sum[:]) ||
			(f.RowCount == nil) != (f.Name == runManifest) {
			t.Errorf("file %+v", f)
		}
	}
	if want := []modelingv1.ModelingRunFileName{runManifest, runPredictions, runSales}; !slices.Equal(names, want) {
		t.Errorf("files %v; want the enum's order", names)
	}

	plain, err := get(property)
	if err != nil || plain.RevisesId != nil || plain.PropertyRunId != nil || plain.LandMethod != nil {
		t.Errorf("a property run: %+v, %v", plain, err)
	}
	for id, want := range map[string]connect.Code{tu.MissingID: connect.CodeNotFound, "nope": connect.CodeInvalidArgument} {
		if _, err := get(id); connect.CodeOf(err) != want {
			t.Errorf("GetModelingRun(%s): %v; want %v", id, err, want)
		}
	}
}

func TestListModelingRuns(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	const (
		property = modelingv1.ModelingRunValueKind_MODELING_RUN_VALUE_KIND_PROPERTY
		land     = modelingv1.ModelingRunValueKind_MODELING_RUN_VALUE_KIND_LAND
	)
	list := func(m *modelingv1.ListModelingRunsRequest) (*modelingv1.ListModelingRunsResponse, error) {
		res, err := r.runs.ListModelingRuns(context.Background(), connect.NewRequest(m))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	if empty, err := list(&modelingv1.ListModelingRunsRequest{}); err != nil || len(empty.Runs) != 0 ||
		empty.PageInfo.GetHasNextPage() || empty.PageInfo.EndCursor != nil {
		t.Errorf("no runs: %+v, %v", empty, err)
	}

	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := addDataset(t, pool, nil, at, nil, fileManifest)
	b := addDataset(t, pool, nil, at, nil, fileManifest)
	add := func(dataset, kind string, hours int) string {
		return addRun(t, pool, nil, dataset, kind, at.Add(time.Duration(hours)*time.Hour), nil, nil, runManifest, runSales)
	}
	// Two share a time, so the later insert leads.
	p0, l1, p1, p3, l2 := add(a, "property", 0), add(a, "land", 1), add(b, "property", 1), add(a, "property", 3), add(b, "land", 2)
	unknown, upper := tu.MissingID, strings.ToUpper(a)

	for name, tc := range map[string]struct {
		dataset *string
		kind    *modelingv1.ModelingRunValueKind
		want    []string
	}{
		"every run":          {nil, nil, []string{p3, l2, p1, l1, p0}},
		"one dataset":        {&a, nil, []string{p3, l1, p0}},
		"upper-case dataset": {&upper, nil, []string{p3, l1, p0}},
		"one kind":           {nil, land.Enum(), []string{l2, l1}},
		"both":               {&a, property.Enum(), []string{p3, p0}},
		"no such dataset":    {&unknown, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			var after *string
			first := int32(2)
			for page := 0; ; page++ {
				res, err := list(&modelingv1.ListModelingRunsRequest{DatasetId: tc.dataset, ValueKind: tc.kind, First: &first, After: after})
				if err != nil {
					t.Fatal(err)
				}
				for _, run := range res.Runs {
					got = append(got, run.Id)
					if len(run.Files) != 2 || len(run.ModelGroups) != 2 {
						t.Errorf("listed run has %d files and %d groups, want 2 and 2", len(run.Files), len(run.ModelGroups))
					}
				}
				if res.PageInfo.GetHasPreviousPage() != (page > 0) {
					t.Errorf("page %d: has_previous_page %v", page, res.PageInfo.GetHasPreviousPage())
				}
				if !res.PageInfo.GetHasNextPage() {
					break
				}
				after = res.PageInfo.EndCursor
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("listed %v\nwant   %v", got, tc.want)
			}
		})
	}

	// A cursor belongs to its filters.
	first := int32(1)
	page, err := list(&modelingv1.ListModelingRunsRequest{DatasetId: &a, First: &first})
	if err != nil {
		t.Fatal(err)
	}
	cursor, garbage, bad := page.PageInfo.EndCursor, "!!", "nope"
	for name, m := range map[string]*modelingv1.ListModelingRunsRequest{
		"garbage cursor":           {DatasetId: &a, After: &garbage},
		"another dataset's cursor": {DatasetId: &b, After: cursor},
		"another kind's cursor":    {DatasetId: &a, ValueKind: land.Enum(), After: cursor},
		"bad dataset":              {DatasetId: &bad},
		"unknown kind":             {ValueKind: modelingv1.ModelingRunValueKind(99).Enum()},
	} {
		if _, err := list(m); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v; want InvalidArgument", name, err)
		}
	}
	if res, err := list(&modelingv1.ListModelingRunsRequest{DatasetId: &upper, After: cursor}); err != nil || len(res.Runs) != 2 {
		t.Errorf("the same dataset, spelled in upper case: %v, %v", res, err)
	}
}

func TestGetModelingRunDownloadUrls(t *testing.T) {
	tu.SetSeaweedFSCredentials(t)
	weed := tu.StartSeaweedFS(t)
	url := weed.BucketURL(weed.NewBucket(t))
	store, err := openStore(context.Background(), envconfig.FromMap(map[string]string{
		objectstore.SettingName(service, modelingdatasets.Purpose): url,
		objectstore.SettingName(service, modelingruns.Purpose):     url,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderWithStore(t, pool, store)
	dataset := addDataset(t, pool, nil, time.Now(), nil, fileManifest)
	id := addRun(t, pool, store, dataset, "property", time.Now(), nil, nil, runSales, runManifest, runPredictions)
	urls := func(id string, names ...modelingv1.ModelingRunFileName) ([]*modelingv1.ModelingRunDownload, error) {
		res, err := r.runs.GetModelingRunDownloadUrls(context.Background(),
			connect.NewRequest(&modelingv1.GetModelingRunDownloadUrlsRequest{Id: id, Names: names}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Downloads, nil
	}

	for name, tc := range map[string]struct {
		ask, want []modelingv1.ModelingRunFileName
	}{
		"every file, in the enum's order": {nil, []modelingv1.ModelingRunFileName{runManifest, runPredictions, runSales}},
		"in the order asked": {[]modelingv1.ModelingRunFileName{runSales, runManifest},
			[]modelingv1.ModelingRunFileName{runSales, runManifest}},
	} {
		t.Run(name, func(t *testing.T) {
			downloads, err := urls(id, tc.ask...)
			if err != nil {
				t.Fatal(err)
			}
			var got []modelingv1.ModelingRunFileName
			for _, d := range downloads {
				got = append(got, d.Name)
				checkRunDownload(t, id, d)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		id    string
		names []modelingv1.ModelingRunFileName
		code  connect.Code
		want  string
	}{
		{id, []modelingv1.ModelingRunFileName{runSales, runAllocations}, connect.CodeInvalidArgument, "ALLOCATIONS"},
		{id, []modelingv1.ModelingRunFileName{0}, connect.CodeInvalidArgument, "UNSPECIFIED"},
		{"nope", nil, connect.CodeInvalidArgument, "UUID"},
		{tu.MissingID, nil, connect.CodeNotFound, tu.MissingID},
	} {
		if _, err := urls(tc.id, tc.names...); connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %v: %v; want %v naming %s", tc.id, tc.names, err, tc.code, tc.want)
		}
	}
}

// checkRunDownload fetches a signed URL and checks what comes back.
func checkRunDownload(t *testing.T, id string, d *modelingv1.ModelingRunDownload) {
	t.Helper()
	signed := d.GetTarget().GetRequest()
	req, err := http.NewRequest(signed.GetMethod(), signed.GetUrl(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range signed.GetRequiredHeaders() {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || !bytes.Equal(body, runContent(id, d.Name)) {
		t.Fatalf("%v: HTTP %d, %q", d.Name, res.StatusCode, body)
	}
	if left := time.Until(d.GetTarget().GetExpiresAt().AsTime()); left <= 14*time.Minute || left > 15*time.Minute {
		t.Errorf("%v expires in %v, want 15 minutes", d.Name, left)
	}
	want := "attachment; filename=" + modelingruns.DownloadName(modelingruns.FileName(d.Name))
	if cd := res.Header.Get("Content-Disposition"); cd != want {
		t.Errorf("%v: Content-Disposition %q, want %q", d.Name, cd, want)
	}
}

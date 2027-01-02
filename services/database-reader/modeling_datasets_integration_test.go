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

// Modeling dataset reads (docs/archive/modeling-datasets/spec.md, Testing). The rows
// are inserted as job-runner records them, with small stand-in files.

const (
	fileManifest = modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_MANIFEST
	fileParcels  = modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_PARCELS
	fileSales    = modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_SALES
	fileValues   = modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_PARCEL_VALUES
)

func fileContent(id string, n modelingv1.ModelingDatasetFileName) []byte {
	return []byte(id + " " + modelingdatasets.FileName(n))
}

// addDataset records a dataset holding the files, created at a time. store may
// be nil, when nothing is downloaded.
func addDataset(t *testing.T, pool *pgxpool.Pool, store *objectstore.Store, created time.Time, codes []string, names ...modelingv1.ModelingDatasetFileName) string {
	t.Helper()
	ctx := context.Background()
	id := uuid.NewString()
	var rowID int64
	if err := pool.QueryRow(ctx, `INSERT INTO real_property_assessment.modeling_datasets
			(public_id, legal_as_of, sales_since, transfer_code_ids, read_at, schema_version, operation_id, created_at, trace_id)
		VALUES ($1::uuid, '2025-06-01Z', '2021-01-01Z', $2::text[]::uuid[], $3, '1.0', gen_random_uuid(), $3, 'test')
		RETURNING modeling_dataset_id`, id, codes, created).Scan(&rowID); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		data := fileContent(id, n)
		sum := sha256.Sum256(data)
		fileID := uuid.New()
		key, err := objectstore.RecordedKey(modelingdatasets.Purpose, id, fileID, "parquet")
		if err != nil {
			t.Fatal(err)
		}
		if store != nil {
			if err := store.Write(ctx, modelingdatasets.Purpose, key, "application/json", bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
		}
		var rows *int64
		if n != fileManifest {
			c := int64(n)
			rows = &c
		}
		if _, err := pool.Exec(ctx, `INSERT INTO real_property_assessment.modeling_dataset_files
				(public_id, modeling_dataset_id, name, row_count, object_key, status, size_bytes, checksum_algorithm, checksum,
				 content_type, recorded_at, trace_id)
			VALUES ($1::uuid, $2, $3, $4, $5, 'recorded', $6, 'sha256', $7, 'application/json', now(), 'test')`,
			fileID.String(), rowID, modelingdatasets.FileName(n), rows, key, len(data), sum[:]); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestGetModelingDataset(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ctx := context.Background()
	codes := ids(tu.TransferCodePrefix, 2, 1)
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id := addDataset(t, pool, nil, created, codes, fileSales, fileManifest, fileParcels)
	unfiltered := addDataset(t, pool, nil, created, nil, fileManifest)

	res, err := r.datasets.GetModelingDataset(ctx, connect.NewRequest(&modelingv1.GetModelingDatasetRequest{Id: id}))
	if err != nil {
		t.Fatal(err)
	}
	d := res.Msg.Dataset
	if d.GetId() != id || !slices.Equal(d.GetTransferCodeIds(), codes) || d.ValuationId != nil || d.GetSchemaVersion() != "1.0" ||
		!d.GetCreateTime().AsTime().Equal(created) || d.GetLegalAsOf().AsTime().Year() != 2025 || d.GetSalesSince().AsTime().Year() != 2021 {
		t.Errorf("dataset = %+v", d)
	}
	var names []modelingv1.ModelingDatasetFileName
	for _, f := range d.GetFiles() {
		names = append(names, f.Name)
		content := fileContent(id, f.Name)
		sum := sha256.Sum256(content)
		if f.SizeBytes != int64(len(content)) || f.GetChecksum().GetValue() != hex.EncodeToString(sum[:]) || f.GetChecksum().GetAlgorithm() != 1 {
			t.Errorf("file %+v", f)
		}
		if (f.RowCount == nil) != (f.Name == fileManifest) || f.GetRowCount() != 0 && f.GetRowCount() != int64(f.Name) {
			t.Errorf("%v has row count %v", f.Name, f.RowCount)
		}
	}
	if want := []modelingv1.ModelingDatasetFileName{fileManifest, fileParcels, fileSales}; !slices.Equal(names, want) {
		t.Errorf("files %v; want the enum's order", names)
	}

	res, err = r.datasets.GetModelingDataset(ctx, connect.NewRequest(&modelingv1.GetModelingDatasetRequest{Id: unfiltered}))
	if err != nil || len(res.Msg.Dataset.GetTransferCodeIds()) != 0 {
		t.Errorf("a dataset with no filter: %v, %v", res, err)
	}
	for id, want := range map[string]connect.Code{tu.MissingID: connect.CodeNotFound, "nope": connect.CodeInvalidArgument} {
		if _, err := r.datasets.GetModelingDataset(ctx, connect.NewRequest(&modelingv1.GetModelingDatasetRequest{Id: id})); connect.CodeOf(err) != want {
			t.Errorf("GetModelingDataset(%s): %v; want %v", id, err, want)
		}
	}
}

func TestListModelingDatasets(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ctx := context.Background()
	list := func(first int32, after *string) (*modelingv1.ListModelingDatasetsResponse, error) {
		res, err := r.datasets.ListModelingDatasets(ctx, connect.NewRequest(&modelingv1.ListModelingDatasetsRequest{First: &first, After: after}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	if empty, err := list(2, nil); err != nil || len(empty.Datasets) != 0 || empty.PageInfo.GetHasNextPage() || empty.PageInfo.EndCursor != nil {
		t.Errorf("no datasets: %+v, %v", empty, err)
	}

	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var want []string // newest first; two share a time, so the later insert leads
	for _, created := range []time.Time{at, at.Add(time.Hour), at.Add(time.Hour), at.Add(-time.Hour), at.Add(2 * time.Hour)} {
		want = append(want, addDataset(t, pool, nil, created, nil, fileManifest, fileParcels))
	}
	want = []string{want[4], want[2], want[1], want[0], want[3]}

	var got []string
	var after *string
	for page := 0; ; page++ {
		res, err := list(2, after)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range res.Datasets {
			got = append(got, d.Id)
			if len(d.Files) != 2 {
				t.Errorf("listed dataset has %d files, want 2", len(d.Files))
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
	if !slices.Equal(got, want) {
		t.Errorf("listed %v\nwant   %v", got, want)
	}

	// Cursors that aren't this list's, or name no dataset.
	hash := newFilterHasher()
	hash.write("ListModelingDatasets")
	gone, err := encodeIDCursor(tu.MissingID, hash.sum())
	if err != nil {
		t.Fatal(err)
	}
	other, err := encodeIDCursor(want[0], []byte("another list"))
	if err != nil {
		t.Fatal(err)
	}
	for name, cursor := range map[string]string{"garbage": "!!", "another list's": other, "no such dataset": gone} {
		if _, err := list(2, &cursor); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s cursor: %v; want InvalidArgument", name, err)
		}
	}
}

func TestGetModelingDatasetDownloadUrls(t *testing.T) {
	tu.SetSeaweedFSCredentials(t)
	weed := tu.StartSeaweedFS(t)
	store, err := openStore(context.Background(), envconfig.FromMap(map[string]string{
		objectstore.SettingName(service, modelingdatasets.Purpose): weed.BucketURL(weed.NewBucket(t)),
		objectstore.SettingName(service, modelingruns.Purpose):     weed.BucketURL(weed.NewBucket(t)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderWithStore(t, pool, store)
	id := addDataset(t, pool, store, time.Now(), nil, fileSales, fileManifest, fileParcels)
	urls := func(id string, names ...modelingv1.ModelingDatasetFileName) ([]*modelingv1.ModelingDatasetDownload, error) {
		res, err := r.datasets.GetModelingDatasetDownloadUrls(context.Background(),
			connect.NewRequest(&modelingv1.GetModelingDatasetDownloadUrlsRequest{Id: id, Names: names}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Downloads, nil
	}

	for name, tc := range map[string]struct {
		ask, want []modelingv1.ModelingDatasetFileName
	}{
		"every file, in the enum's order": {nil, []modelingv1.ModelingDatasetFileName{fileManifest, fileParcels, fileSales}},
		"in the order asked":              {[]modelingv1.ModelingDatasetFileName{fileSales, fileManifest}, []modelingv1.ModelingDatasetFileName{fileSales, fileManifest}},
	} {
		t.Run(name, func(t *testing.T) {
			downloads, err := urls(id, tc.ask...)
			if err != nil {
				t.Fatal(err)
			}
			var got []modelingv1.ModelingDatasetFileName
			for _, d := range downloads {
				got = append(got, d.Name)
				if left := time.Until(d.GetTarget().GetExpiresAt().AsTime()); left <= 14*time.Minute || left > 15*time.Minute {
					t.Errorf("%v expires in %v, want 15 minutes", d.Name, left)
				}
				checkDownload(t, id, d)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		id    string
		names []modelingv1.ModelingDatasetFileName
		code  connect.Code
		want  string
	}{
		{id, []modelingv1.ModelingDatasetFileName{fileParcels, 0}, connect.CodeInvalidArgument, "UNSPECIFIED"},
		{id, []modelingv1.ModelingDatasetFileName{fileValues}, connect.CodeInvalidArgument, "PARCEL_VALUES"},
		{id, []modelingv1.ModelingDatasetFileName{9999}, connect.CodeInvalidArgument, "9999"},
		{"nope", nil, connect.CodeInvalidArgument, "UUID"},
		{tu.MissingID, nil, connect.CodeNotFound, tu.MissingID},
	} {
		if _, err := urls(tc.id, tc.names...); connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %v: %v; want %v naming %s", tc.id, tc.names, err, tc.code, tc.want)
		}
	}
}

// checkDownload fetches a signed URL and checks what comes back.
func checkDownload(t *testing.T, id string, d *modelingv1.ModelingDatasetDownload) {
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
	if res.StatusCode != http.StatusOK || !bytes.Equal(body, fileContent(id, d.Name)) {
		t.Fatalf("%v: HTTP %d, %q", d.Name, res.StatusCode, body)
	}
	sum := sha256.Sum256(body)
	if d.GetTarget().GetChecksum().GetValue() != hex.EncodeToString(sum[:]) {
		t.Errorf("%v: checksum %v", d.Name, d.GetTarget().GetChecksum())
	}
	want := "attachment; filename=" + modelingdatasets.DownloadName(d.Name)
	if cd := res.Header.Get("Content-Disposition"); cd != want {
		t.Errorf("%v: Content-Disposition %q, want %q", d.Name, cd, want)
	}
}

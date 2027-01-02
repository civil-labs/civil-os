//go:build integration

package database_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/objectstore"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the modeling run tables (docs/archive/modeling-runs/spec.md, Tables;
// docs/archive/modeling-runs/plan.md, step 1.2).

// insertRun inserts a valid property run of the dataset made by the given
// operation, and returns its modeling_run_id.
func insertRun(t *testing.T, conn *pgx.Conn, dataset int64, operation uuid.UUID) int64 {
	t.Helper()
	var id int64
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO real_property_assessment.modeling_runs
			(modeling_dataset_id, value_kind, valuation_date, format_version,
			 tool_name, tool_version, operation_id, trace_id)
		VALUES ($1, 'property', '2026-01-01', '1.0', 'Fixture tool', '1', $2, 'test')
		RETURNING modeling_run_id`, dataset, operation).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// insertGroup inserts a valid group of one model, with 10 parcels and 5
// sales, and returns its modeling_run_model_group_id.
func insertGroup(conn *pgx.Conn, run int64, position int, key string) (int64, error) {
	var id int64
	err := conn.QueryRow(context.Background(), `
		INSERT INTO real_property_assessment.modeling_run_model_groups
			(modeling_run_id, position, group_key, name, models,
			 parcel_count, negative_value_count, sale_count)
		VALUES ($1, $2, $3, 'Fixture group', '{a}', 10, 1, 5)
		RETURNING modeling_run_model_group_id`, run, position, key).Scan(&id)
	return id, err
}

// insertRunFile inserts a valid recorded file and returns its
// modeling_run_file_id.
func insertRunFile(conn *pgx.Conn, run int64, name, key string) (int64, error) {
	var id int64
	err := conn.QueryRow(context.Background(), `
		INSERT INTO real_property_assessment.modeling_run_files
			(modeling_run_id, name, row_count, object_key, status, size_bytes,
			 checksum_algorithm, checksum, content_type, recorded_at, trace_id)
		VALUES ($1, $2, 1, $3, 'recorded', 1, 'sha256', '\x00', 'application/json', now(), 'test')
		RETURNING modeling_run_file_id`, run, name, key).Scan(&id)
	return id, err
}

// refusedUpdate is an update that breaks one check.
type refusedUpdate struct {
	name, constraint, set string
}

// testChecks runs each refused update, and then each allowed one, on the row.
// An allowed update stays in place for the next.
func testChecks(t *testing.T, conn *pgx.Conn, table, key string, id int64, refused []refusedUpdate, allowed []string) {
	t.Helper()
	update := func(set string) string {
		return fmt.Sprintf(`UPDATE real_property_assessment.%s SET %s WHERE %s = $1`, table, set, key)
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(context.Background(), update(c.set), id)
			wantViolation(t, err, "23514", c.constraint)
		})
	}
	for _, set := range allowed {
		mustExec(t, conn, update(set), id)
	}
}

// TestModelingRunChecks: each check constraint refuses a row that breaks it,
// and allows the rows the spec does.
func TestModelingRunChecks(t *testing.T) {
	conn, _ := migrated(t, "")
	dataset := insertDataset(t, conn, uuid.New())
	property := insertRun(t, conn, dataset, uuid.New())
	land := insertRun(t, conn, dataset, uuid.New())
	mustExec(t, conn, `UPDATE real_property_assessment.modeling_runs
		SET value_kind = 'land', land_method = 'vacant_sales' WHERE modeling_run_id = $1`, land)

	t.Run("property", func(t *testing.T) {
		testChecks(t, conn, "modeling_runs", "modeling_run_id", property, []refusedUpdate{
			{"unknown kind", "chk_modeling_runs_value_kind", `value_kind = 'building'`},
			{"land method", "chk_modeling_runs_land_method", `land_method = 'residual'`},
			{"land method description", "chk_modeling_runs_land_method_description", `land_method_description = 'How'`},
			{"property run", "chk_modeling_runs_property_run", `property_run_id = modeling_run_id`},
			{"no minor version", "chk_modeling_runs_format_version", `format_version = '1'`},
			{"patch version", "chk_modeling_runs_format_version", `format_version = '1.0.0'`},
			{"any character for the dot", "chk_modeling_runs_format_version", `format_version = '1x0'`},
		}, []string{
			`format_version = '12.34'`,
			`notes = 'A note'`,
		})
	})
	t.Run("land", func(t *testing.T) {
		testChecks(t, conn, "modeling_runs", "modeling_run_id", land, []refusedUpdate{
			{"no method", "chk_modeling_runs_land_method", `land_method = NULL`},
			{"unknown method", "chk_modeling_runs_land_method_values", `land_method = 'guess'`},
			{"allocation with no description", "chk_modeling_runs_land_method_description", `land_method = 'allocation'`},
			{"other with no description", "chk_modeling_runs_land_method_description", `land_method = 'other'`},
		}, []string{
			`land_method = 'buildings_zeroed'`,
			`land_method = 'residual', land_method_description = 'How'`,
			`land_method = 'allocation'`,
			`land_method = 'other'`,
			fmt.Sprintf(`property_run_id = %d`, property),
			fmt.Sprintf(`revises_id = %d`, property),
		})
	})
}

// TestModelingRunModelGroupChecks: as TestModelingRunChecks, for the groups.
func TestModelingRunModelGroupChecks(t *testing.T) {
	conn, _ := migrated(t, "")
	id, err := insertGroup(conn, insertRun(t, conn, insertDataset(t, conn, uuid.New()), uuid.New()), 0, "houses")
	if err != nil {
		t.Fatal(err)
	}
	const (
		models      = "chk_modeling_run_model_groups_models"
		ensemble    = "chk_modeling_run_model_groups_ensemble"
		description = "chk_modeling_run_model_groups_ensemble_description"
		counts      = "chk_modeling_run_model_groups_counts"
		parcelGaps  = "chk_modeling_run_model_groups_parcel_gaps"
		saleGaps    = "chk_modeling_run_model_groups_sale_gaps"
	)
	testChecks(t, conn, "modeling_run_model_groups", "modeling_run_model_group_id", id, []refusedUpdate{
		{"no models", models, `models = '{}'`},
		{"null model", models, `models = '{a,NULL}', ensemble = 'mean'`},
		{"two models and no ensemble", ensemble, `models = '{a,b}'`},
		{"one model and an ensemble", ensemble, `ensemble = 'mean'`},
		{"unknown ensemble", "chk_modeling_run_model_groups_ensemble_values", `models = '{a,b}', ensemble = 'stack'`},
		{"other with no description", description, `models = '{a,b}', ensemble = 'other'`},
		{"description with no ensemble", description, `ensemble_description = 'How'`},
		{"negative position", counts, `position = -1`},
		{"no parcels", counts, `parcel_count = 0, negative_value_count = 0`},
		{"negative sales", counts, `sale_count = -1`},
		{"more negative values than parcels", counts, `negative_value_count = 11`},
		{"parcel gap with no count", parcelGaps, `parcel_largest_gap_ratio = 0`},
		{"parcel count with no gap", parcelGaps, `parcel_rows_off_count = 0`},
		{"negative parcel gap", parcelGaps, `parcel_largest_gap_ratio = -0.1, parcel_rows_off_count = 0`},
		{"more parcels off than parcels", parcelGaps, `parcel_largest_gap_ratio = 0.1, parcel_rows_off_count = 11`},
		{"sale gap with no count", saleGaps, `sale_largest_gap_ratio = 0`},
		{"sale count with no gap", saleGaps, `sale_rows_off_count = 0`},
		{"negative sale gap", saleGaps, `sale_largest_gap_ratio = -0.1, sale_rows_off_count = 0`},
		{"more sales off than sales", saleGaps, `sale_largest_gap_ratio = 0.1, sale_rows_off_count = 6`},
	}, []string{
		`models = '{a,b}', ensemble = 'median'`,
		`ensemble = 'mean'`,
		`ensemble = 'local', ensemble_description = 'How'`,
		`ensemble = 'other'`,
		`parcel_largest_gap_ratio = 0.1, parcel_rows_off_count = 10`,
		`sale_largest_gap_ratio = 0, sale_rows_off_count = 0, sale_count = 0`,
	})
}

// TestModelingRunFileChecks: as TestModelingRunChecks, for the files.
func TestModelingRunFileChecks(t *testing.T) {
	conn, _ := migrated(t, "")
	id, err := insertRunFile(conn, insertRun(t, conn, insertDataset(t, conn, uuid.New()), uuid.New()), "manifest", "a")
	if err != nil {
		t.Fatal(err)
	}
	const (
		status   = "chk_modeling_run_files_status"
		recorded = "chk_modeling_run_files_recorded"
	)
	testChecks(t, conn, "modeling_run_files", "modeling_run_file_id", id, []refusedUpdate{
		{"empty file", "chk_modeling_run_files_size", `size_bytes = 0`},
		{"unknown status", "chk_modeling_run_files_status_values", `status = 'lost', object_key = NULL, recorded_at = NULL`},
		{"recorded without a key", status, `object_key = NULL`},
		{"recorded without a time", status, `recorded_at = NULL`},
		{"pending with a key", status, `status = 'pending', recorded_at = NULL`},
		{"pending with a time", status, `status = 'pending', object_key = NULL`},
		{"recorded without a run", recorded, `modeling_run_id = NULL`},
		{"recorded without a name", recorded, `name = NULL`},
	}, []string{
		`row_count = NULL`,
		// The run is set just before the file is recorded.
		`status = 'pending', object_key = NULL, recorded_at = NULL`,
		`modeling_run_id = NULL`,
		`name = NULL`,
	})
}

// TestModelingRunKeys: one run per operation, one group at each position and
// of each key per run, one file of each name per run, one row per object, and
// no deleting what a run uses or a run that something uses.
func TestModelingRunKeys(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	dataset, operation := insertDataset(t, conn, uuid.New()), uuid.New()
	first, second := insertRun(t, conn, dataset, operation), insertRun(t, conn, dataset, uuid.New())

	_, err := conn.Exec(ctx, `UPDATE real_property_assessment.modeling_runs
		SET operation_id = $1 WHERE modeling_run_id = $2`, operation, second)
	wantViolation(t, err, "23505", "idx_modeling_runs_operation_id")

	// ON DELETE RESTRICT raises restrict_violation.
	deleteRun := func(constraint string) {
		t.Helper()
		_, err := conn.Exec(ctx, `DELETE FROM real_property_assessment.modeling_runs WHERE modeling_run_id = $1`, first)
		wantViolation(t, err, "23001", constraint)
	}
	_, err = conn.Exec(ctx, `DELETE FROM real_property_assessment.modeling_datasets WHERE modeling_dataset_id = $1`, dataset)
	wantViolation(t, err, "23001", "fk_modeling_dataset_id")

	mustExec(t, conn, `UPDATE real_property_assessment.modeling_runs SET revises_id = $1 WHERE modeling_run_id = $2`, first, second)
	deleteRun("fk_revises_id")
	mustExec(t, conn, `UPDATE real_property_assessment.modeling_runs
		SET revises_id = NULL, value_kind = 'land', land_method = 'residual', property_run_id = $1
		WHERE modeling_run_id = $2`, first, second)
	deleteRun("fk_property_run_id")
	mustExec(t, conn, `UPDATE real_property_assessment.modeling_runs SET property_run_id = NULL WHERE modeling_run_id = $1`, second)

	if _, err := insertGroup(conn, first, 0, "houses"); err != nil {
		t.Fatal(err)
	}
	deleteRun("fk_modeling_run_id")
	_, err = insertGroup(conn, first, 0, "condos")
	wantViolation(t, err, "23505", "idx_modeling_run_model_groups_run_position")
	_, err = insertGroup(conn, first, 1, "houses")
	wantViolation(t, err, "23505", "idx_modeling_run_model_groups_run_key")
	if _, err := insertGroup(conn, second, 0, "houses"); err != nil {
		t.Fatalf("the same group in another run: %v", err)
	}

	mustExec(t, conn, `DELETE FROM real_property_assessment.modeling_run_model_groups WHERE modeling_run_id = $1`, first)
	if _, err := insertRunFile(conn, first, "manifest", "a"); err != nil {
		t.Fatal(err)
	}
	deleteRun("fk_modeling_run_id")
	_, err = insertRunFile(conn, first, "manifest", "b")
	wantViolation(t, err, "23505", "idx_modeling_run_files_run_name")
	_, err = insertRunFile(conn, second, "manifest", "a")
	wantViolation(t, err, "23505", "idx_modeling_run_files_object_key")
	if _, err := insertRunFile(conn, second, "manifest", "b"); err != nil {
		t.Fatalf("the same file name in another run: %v", err)
	}
}

// TestModelingRunSystemUpdatedAt: an update moves system_updated_at on both
// tables that have it.
func TestModelingRunSystemUpdatedAt(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	run := insertRun(t, conn, insertDataset(t, conn, uuid.New()), uuid.New())
	file, err := insertRunFile(conn, run, "manifest", "a")
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		table, key string
		id         int64
	}{
		{"modeling_runs", "modeling_run_id", run},
		{"modeling_run_files", "modeling_run_file_id", file},
	} {
		t.Run(c.table, func(t *testing.T) {
			table := "real_property_assessment." + c.table
			var before, after time.Time
			if err := conn.QueryRow(ctx, `SELECT system_updated_at FROM `+table+` WHERE `+c.key+` = $1`, c.id).
				Scan(&before); err != nil {
				t.Fatal(err)
			}
			// now() is the transaction's start, so the update runs in a later one.
			time.Sleep(10 * time.Millisecond)
			if err := conn.QueryRow(ctx, `UPDATE `+table+` SET trace_id = 'later' WHERE `+c.key+` = $1
				RETURNING system_updated_at`, c.id).Scan(&after); err != nil {
				t.Fatal(err)
			}
			if !after.After(before) {
				t.Errorf("system_updated_at %v after an update; want later than %v", after, before)
			}
		})
	}
}

// TestModelingRunFileStorage: the storage package can issue an upload and
// record it against modeling_run_files. It knows nothing of the run or the
// name, so the feature sets those itself, in the same transactions.
func TestModelingRunFileStorage(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	testutil.SetSeaweedFSCredentials(t)
	weed := testutil.StartSeaweedFS(t)
	purpose := objectstore.Purpose{
		Module: "real_property_assessment", Name: "modeling-runs", MaxSize: 1 << 20,
		ContentTypes: []string{"application/json"},
		Checksums:    []objectstore.Algorithm{objectstore.SHA256},
		CatalogTable: "real_property_assessment.modeling_run_files", CatalogID: "modeling_run_file_id",
	}
	var registry objectstore.Registry
	if err := registry.Register(purpose); err != nil {
		t.Fatal(err)
	}
	store, err := objectstore.OpenAll(ctx, envconfig.FromMap(map[string]string{
		objectstore.SettingName(envconfig.JobRunner, purpose): weed.BucketURL(weed.NewBucket(t)),
	}), envconfig.JobRunner, &registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	body := []byte(`{"format": "fixture"}`)
	sum := sha256.Sum256(body)
	var target objectstore.UploadTarget
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		target, err = store.IssueUpload(ctx, tx, purpose, objectstore.UploadRequest{
			Size: int64(len(body)), ContentType: "application/json",
			Checksums: []objectstore.DeclaredChecksum{{Algorithm: objectstore.SHA256, Hex: hex.EncodeToString(sum[:])}},
			TraceID:   "test",
		})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE real_property_assessment.modeling_run_files
			SET name = 'manifest' WHERE public_id = $1`, target.UploadID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(ctx, target.Single.Method, target.Single.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range target.Single.Headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		t.Fatalf("upload: status %d", res.StatusCode)
	}

	key, err := store.VerifyAndCopy(ctx, conn, purpose, target.UploadID, "runs/fixture", "json")
	if err != nil {
		t.Fatal(err)
	}
	// Without a run, the file can't be recorded.
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return store.MarkRecorded(ctx, tx, purpose, target.UploadID, key, "test")
	}); err == nil {
		t.Fatal("recorded a file with no run")
	}

	run := insertRun(t, conn, insertDataset(t, conn, uuid.New()), uuid.New())
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE real_property_assessment.modeling_run_files
			SET modeling_run_id = $1 WHERE public_id = $2`, run, target.UploadID); err != nil {
			return err
		}
		return store.MarkRecorded(ctx, tx, purpose, target.UploadID, key, "test")
	}); err != nil {
		t.Fatal(err)
	}
	var status, name, objectKey string
	if err := conn.QueryRow(ctx, `SELECT status, name, object_key FROM real_property_assessment.modeling_run_files
		WHERE modeling_run_id = $1`, run).Scan(&status, &name, &objectKey); err != nil {
		t.Fatal(err)
	}
	if status != "recorded" || name != "manifest" || objectKey != key {
		t.Errorf("recorded row = %s, %s, %s; want recorded, manifest, %s", status, name, objectKey, key)
	}
}

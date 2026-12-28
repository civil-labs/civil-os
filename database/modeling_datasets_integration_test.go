//go:build integration

package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Tests for the real_property_assessment tables
// (docs/archive/modeling-datasets/spec.md, Tables; docs/archive/modeling-datasets/plan.md,
// step 1.2).

// insertDataset inserts a valid dataset made by the given operation, and
// returns its modeling_dataset_id.
func insertDataset(t *testing.T, conn *pgx.Conn, operation uuid.UUID) int64 {
	t.Helper()
	var id int64
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO real_property_assessment.modeling_datasets
			(legal_as_of, sales_since, read_at, schema_version, operation_id, trace_id)
		VALUES ('2026-01-01Z', '2021-01-01Z', now(), '1.0', $1, 'test')
		RETURNING modeling_dataset_id`, operation).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// insertFile inserts a valid recorded file and returns its
// modeling_dataset_file_id.
func insertFile(conn *pgx.Conn, dataset int64, name, key string) (int64, error) {
	var id int64
	err := conn.QueryRow(context.Background(), `
		INSERT INTO real_property_assessment.modeling_dataset_files
			(modeling_dataset_id, name, row_count, object_key, status, size_bytes,
			 checksum_algorithm, checksum, content_type, recorded_at, trace_id)
		VALUES ($1, $2, 1, $3, 'recorded', 1, 'sha256', '\x00', 'application/json', now(), 'test')
		RETURNING modeling_dataset_file_id`, dataset, name, key).Scan(&id)
	return id, err
}

// wantViolation fails the test unless err has the SQLSTATE and names the
// constraint or unique index.
func wantViolation(t *testing.T, err error, code, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("got %v; want SQLSTATE %s from %s", err, code, constraint)
	}
}

// TestModelingDatasetChecks: each check constraint refuses a row that
// breaks it, and allows the rows the spec does.
func TestModelingDatasetChecks(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	id := insertDataset(t, conn, uuid.New())
	const update = `UPDATE real_property_assessment.modeling_datasets SET `

	refused := []struct {
		name, constraint, set string
	}{
		{"sales after the legal date", "chk_modeling_datasets_sales_since", `sales_since = legal_as_of + interval '1 second'`},
		{"empty code filter", "chk_modeling_datasets_transfer_code_ids", `transfer_code_ids = '{}'`},
		{"null code", "chk_modeling_datasets_transfer_code_ids", `transfer_code_ids = ARRAY[gen_random_uuid(), NULL]`},
		{"no minor version", "chk_modeling_datasets_schema_version", `schema_version = '1'`},
		{"patch version", "chk_modeling_datasets_schema_version", `schema_version = '1.0.0'`},
		{"any character for the dot", "chk_modeling_datasets_schema_version", `schema_version = '1x0'`},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(ctx, update+c.set+` WHERE modeling_dataset_id = $1`, id)
			wantViolation(t, err, "23514", c.constraint)
		})
	}

	for _, set := range []string{
		`sales_since = legal_as_of`,
		`transfer_code_ids = ARRAY[gen_random_uuid(), gen_random_uuid()]`,
		`transfer_code_ids = NULL`,
		`schema_version = '12.34'`,
	} {
		mustExec(t, conn, update+set+` WHERE modeling_dataset_id = $1`, id)
	}
}

// TestModelingDatasetFileChecks: as TestModelingDatasetChecks, for the files.
func TestModelingDatasetFileChecks(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	id, err := insertFile(conn, insertDataset(t, conn, uuid.New()), "parcels", "a")
	if err != nil {
		t.Fatal(err)
	}
	const update = `UPDATE real_property_assessment.modeling_dataset_files SET `

	refused := []struct {
		name, constraint, set string
	}{
		{"empty file", "chk_modeling_dataset_files_size", `size_bytes = 0`},
		{"unknown status", "chk_modeling_dataset_files_status_values", `status = 'lost', object_key = NULL, recorded_at = NULL`},
		{"recorded without a key", "chk_modeling_dataset_files_status", `object_key = NULL`},
		{"recorded without a time", "chk_modeling_dataset_files_status", `recorded_at = NULL`},
		{"pending with a key", "chk_modeling_dataset_files_status", `status = 'pending', recorded_at = NULL`},
		{"pending with a time", "chk_modeling_dataset_files_status", `status = 'pending', object_key = NULL`},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(ctx, update+c.set+` WHERE modeling_dataset_file_id = $1`, id)
			wantViolation(t, err, "23514", c.constraint)
		})
	}

	for _, set := range []string{
		`row_count = NULL`,
		`status = 'pending', object_key = NULL, recorded_at = NULL`,
	} {
		mustExec(t, conn, update+set+` WHERE modeling_dataset_file_id = $1`, id)
	}
}

// TestModelingDatasetKeys: one dataset per operation, one file of each name
// per dataset, one row per object, and no deleting a dataset that has files.
func TestModelingDatasetKeys(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	operation := uuid.New()
	first, second := insertDataset(t, conn, operation), insertDataset(t, conn, uuid.New())

	_, err := conn.Exec(ctx, `UPDATE real_property_assessment.modeling_datasets
		SET operation_id = $1 WHERE modeling_dataset_id = $2`, operation, second)
	wantViolation(t, err, "23505", "idx_modeling_datasets_operation_id")

	if _, err := insertFile(conn, first, "parcels", "a"); err != nil {
		t.Fatal(err)
	}
	_, err = insertFile(conn, first, "parcels", "b")
	wantViolation(t, err, "23505", "idx_modeling_dataset_files_dataset_name")
	_, err = insertFile(conn, second, "parcels", "a")
	wantViolation(t, err, "23505", "idx_modeling_dataset_files_object_key")
	if _, err := insertFile(conn, second, "parcels", "b"); err != nil {
		t.Fatalf("the same file name in another dataset: %v", err)
	}

	_, err = conn.Exec(ctx, `DELETE FROM real_property_assessment.modeling_datasets
		WHERE modeling_dataset_id = $1`, first)
	// ON DELETE RESTRICT raises restrict_violation.
	wantViolation(t, err, "23001", "fk_modeling_dataset_id")
}

// TestModelingDatasetSystemUpdatedAt: an update moves system_updated_at on
// both tables.
func TestModelingDatasetSystemUpdatedAt(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")
	dataset := insertDataset(t, conn, uuid.New())
	file, err := insertFile(conn, dataset, "parcels", "a")
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		table, key string
		id         int64
	}{
		{"modeling_datasets", "modeling_dataset_id", dataset},
		{"modeling_dataset_files", "modeling_dataset_file_id", file},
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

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

// Tests for the jobs.operations table (docs/archive/batch-jobs/spec.md, The
// operations table; docs/archive/batch-jobs/plan.md, step 1.2).

// insertOperation inserts a queued operation of the given kind, in module
// test, and returns its operation_id.
func insertOperation(t *testing.T, conn *pgx.Conn, kind string) int64 {
	t.Helper()
	var id int64
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id)
		VALUES ('test', $1, 'queued', 5, 'test') RETURNING operation_id`, kind).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// sqlState returns err's SQLSTATE, or "" when it has none.
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// TestOperationChecks: each check constraint refuses a row that breaks it.
func TestOperationChecks(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")

	// Each case is one UPDATE of a fresh queued row.
	cases := []struct {
		name, constraint, set string
	}{
		{"unknown state", "chk_operations_state", `state = 'paused'`},
		{"final without ended_at", "chk_operations_ended", `state = 'succeeded'`},
		{"ended_at while queued", "chk_operations_ended", `ended_at = now()`},
		{"running without a lease", "chk_operations_lease", `state = 'running'`},
		{"running without an expiry", "chk_operations_lease", `state = 'running', lease_owner = 'w'`},
		{"lease while queued", "chk_operations_lease", `lease_owner = 'w', lease_expires_at = now()`},
		{"response unless succeeded", "chk_operations_response", `state = 'failed', ended_at = now(), response = '\x00'`},
		{"error unless failed or cancelled", "chk_operations_error", `state = 'succeeded', ended_at = now(), error = '\x00'`},
		{"error while queued", "chk_operations_error", `error = '\x00'`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := insertOperation(t, conn, "test.job")
			_, err := conn.Exec(ctx, `UPDATE jobs.operations SET `+c.set+` WHERE operation_id = $1`, id)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != c.constraint {
				t.Fatalf("got %v; want SQLSTATE 23514 from %s", err, c.constraint)
			}
		})
	}

	// And the rows the states allow.
	allowed := []string{
		`state = 'running', lease_owner = 'w', lease_expires_at = now()`,
		`state = 'succeeded', ended_at = now(), response = '\x00'`,
		`state = 'succeeded', ended_at = now()`,
		`state = 'failed', ended_at = now(), error = '\x00'`,
		`state = 'cancelled', ended_at = now(), error = '\x00'`,
	}
	for _, set := range allowed {
		id := insertOperation(t, conn, "test.job")
		mustExec(t, conn, `UPDATE jobs.operations SET `+set+` WHERE operation_id = $1`, id)
	}
}

// TestOperationUniqueIndexes: one running job per concurrency key, and one
// live job per periodic kind. Finished ones don't count.
func TestOperationUniqueIndexes(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")

	run := func(id int64) error {
		_, err := conn.Exec(ctx, `UPDATE jobs.operations
			SET state = 'running', lease_owner = 'w', lease_expires_at = now(), concurrency_key = 'k'
			WHERE operation_id = $1`, id)
		return err
	}
	first, second := insertOperation(t, conn, "test.job"), insertOperation(t, conn, "test.job")
	if err := run(first); err != nil {
		t.Fatal(err)
	}
	if err := run(second); sqlState(err) != "23505" {
		t.Fatalf("a second running job with key k: got %v; want SQLSTATE 23505", err)
	}
	mustExec(t, conn, `UPDATE jobs.operations
		SET state = 'succeeded', lease_owner = NULL, lease_expires_at = NULL, ended_at = now()
		WHERE operation_id = $1`, first)
	if err := run(second); err != nil {
		t.Fatalf("running key k once the first finished: %v", err)
	}

	periodic := func() error {
		_, err := conn.Exec(ctx, `INSERT INTO jobs.operations (module, kind, state, periodic, max_attempts, trace_id)
			VALUES ('test', 'test.periodic', 'queued', true, 5, 'test')`)
		return err
	}
	if err := periodic(); err != nil {
		t.Fatal(err)
	}
	if err := periodic(); sqlState(err) != "23505" {
		t.Fatalf("a second queued periodic job: got %v; want SQLSTATE 23505", err)
	}
	mustExec(t, conn, `UPDATE jobs.operations SET state = 'cancelled', ended_at = now(), error = '\x00'
		WHERE kind = 'test.periodic'`)
	if err := periodic(); err != nil {
		t.Fatalf("queueing the periodic kind once the last ended: %v", err)
	}
	// Non-periodic jobs of one kind may queue together.
	insertOperation(t, conn, "test.job")
}

// TestOperationDefaults: a v4 public ID, and system_updated_at moved by
// an update.
func TestOperationDefaults(t *testing.T) {
	ctx := context.Background()
	conn, _ := migrated(t, "")

	id := insertOperation(t, conn, "test.job")
	var publicID uuid.UUID
	var updated time.Time
	if err := conn.QueryRow(ctx, `SELECT public_id, system_updated_at FROM jobs.operations WHERE operation_id = $1`, id).
		Scan(&publicID, &updated); err != nil {
		t.Fatal(err)
	}
	if publicID.Version() != 4 {
		t.Errorf("public_id %s is version %d; want 4", publicID, publicID.Version())
	}

	// now() is the transaction's start, so the update runs in a later one.
	time.Sleep(10 * time.Millisecond)
	var after time.Time
	if err := conn.QueryRow(ctx, `UPDATE jobs.operations SET attempt = 1 WHERE operation_id = $1
		RETURNING system_updated_at`, id).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !after.After(updated) {
		t.Errorf("system_updated_at %v after an update; want later than %v", after, updated)
	}
}

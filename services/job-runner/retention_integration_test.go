//go:build integration

package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/civil-labs/civil-os/internal/jobs"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// Integration test 8 of docs/archive/batch-jobs/spec.md: retention deletes only
// final operations older than the retention, in batches, and leaves running
// and recent ones.
func TestOperationRetention(t *testing.T) {
	ctx := context.Background()
	db := tu.FixtureDatabase(t).Pool(t)

	// Five old final operations, one recent, one old but still running, and
	// one queued.
	if _, err := db.Exec(ctx, `
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, created_at, ended_at, error)
		SELECT 'testmod', 'testmod.old', s, 5, 'test', now() - interval '41 days', now() - interval '40 days',
		       CASE WHEN s = 'succeeded' THEN NULL ELSE '\x00'::bytea END
		FROM unnest(ARRAY['succeeded', 'succeeded', 'failed', 'cancelled', 'succeeded']) s;
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, ended_at)
		VALUES ('testmod', 'testmod.recent', 'succeeded', 5, 'test', now() - interval '1 day');
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, created_at, lease_owner, lease_expires_at)
		VALUES ('testmod', 'testmod.running', 'running', 5, 'test', now() - interval '60 days', 'w', now() + interval '1 minute');
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id)
		VALUES ('testmod', 'testmod.queued', 'queued', 5, 'test')`); err != nil {
		t.Fatal(err)
	}

	// Batches of 2: three deletes, the last short.
	kind := retentionKind(30*24*time.Hour, time.Hour, 2)
	if _, err := kind.Run(ctx, &jobs.Job{DB: db}); err != nil {
		t.Fatal(err)
	}

	rows, err := db.Query(ctx, `SELECT kind FROM jobs.operations ORDER BY kind`)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		left = append(left, k)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"testmod.queued", "testmod.recent", "testmod.running"}
	if len(left) != len(want) || left[0] != want[0] || left[1] != want[1] || left[2] != want[2] {
		t.Errorf("left %v; want %v", left, want)
	}
}

// Retention through a Runner: it runs as a periodic job, reports its
// progress, and succeeds.
func TestOperationRetentionRuns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	db := tu.FixtureDatabase(t).Pool(t)
	if _, err := db.Exec(ctx, `
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, ended_at)
		SELECT 'testmod', 'testmod.old', 'succeeded', 5, 'test', now() - interval '40 days'
		FROM generate_series(1, 3)`); err != nil {
		t.Fatal(err)
	}
	r := jobs.NewRegistry()
	if err := r.Register(retentionKind(30*24*time.Hour, time.Hour, retentionBatch)); err != nil {
		t.Fatal(err)
	}
	timings := jobs.DefaultTimings()
	timings.Schedule, timings.Poll = 50*time.Millisecond, 20*time.Millisecond
	done := make(chan struct{})
	go func() {
		defer close(done)
		jobs.NewRunner(jobs.Config{DB: db, Registry: r, ShutdownGrace: time.Second, Timings: timings,
			Logger: discard}).Run(ctx)
	}()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		var state string
		var progressDone, progressTotal *int64
		err := db.QueryRow(ctx, `SELECT state, progress_done, progress_total FROM jobs.operations
			WHERE kind = 'core.operation_retention'`).Scan(&state, &progressDone, &progressTotal)
		if err == nil && state == "succeeded" {
			if progressDone == nil || *progressDone != 3 || progressTotal == nil || *progressTotal != 3 {
				t.Errorf("progress %v of %v; want 3 of 3", progressDone, progressTotal)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retention didn't succeed: state %q, %v", state, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM jobs.operations WHERE kind = 'testmod.old'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d old operations left, %v; want 0", n, err)
	}
}

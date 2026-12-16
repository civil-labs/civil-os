//go:build integration

package jobs

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Integration tests 4-7 and 9 of docs/archive/batch-jobs/spec.md.

// start runs a Runner until the test ends, and returns a function that
// stops it and waits for it.
func start(t *testing.T, db *pgxpool.Pool, r *Registry, owner string, workers map[string]int, grace time.Duration) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	runner := NewRunner(Config{DB: db, Registry: r, Workers: workers, ShutdownGrace: grace,
		Timings: fast, Logger: quiet, Owner: owner})
	go func() { defer close(done); runner.Run(ctx) }()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	return stop
}

// waitState waits for the operation to reach state.
func waitState(t *testing.T, db *pgxpool.Pool, id string, state State) *Operation {
	t.Helper()
	var op *Operation
	waitFor(t, "operation "+id+" "+string(state), func() bool {
		op = read(t, db, id)
		return op.State == state
	})
	return op
}

// Test 4: jobs with the same concurrency key never run at once; jobs with
// different keys do.
func TestConcurrencyKeys(t *testing.T) {
	var mu sync.Mutex
	running := map[string]int{}
	maxPerKey, maxTotal, total := 0, 0, 0
	db, r := setup(t, Kind{
		Module: "testmod", Name: "keyed", Request: &wrapperspb.StringValue{},
		ConcurrencyKey: func(req proto.Message) string { return req.(*wrapperspb.StringValue).GetValue() },
		Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			key := job.Request.(*wrapperspb.StringValue).GetValue()
			mu.Lock()
			running[key]++
			total++
			maxPerKey, maxTotal = max(maxPerKey, running[key]), max(maxTotal, total)
			mu.Unlock()
			time.Sleep(150 * time.Millisecond)
			mu.Lock()
			running[key]--
			total--
			mu.Unlock()
			return nil, nil
		},
	})
	var ops []*Operation
	for _, key := range []string{"a", "a", "a", "b"} {
		ops = append(ops, enqueue(t, db, r, "testmod.keyed", wrapperspb.String(key)))
	}
	start(t, db, r, "test/1", map[string]int{"testmod": 3}, time.Second)
	for _, op := range ops {
		waitState(t, db, op.ID, StateSucceeded)
	}
	if maxPerKey != 1 {
		t.Errorf("%d jobs with one key ran at once; want 1", maxPerKey)
	}
	if maxTotal < 2 {
		t.Errorf("at most %d jobs ran at once; want keys a and b together", maxTotal)
	}
}

// Test 5: one module's busy workers don't delay another module's jobs.
func TestModulePools(t *testing.T) {
	release := make(chan struct{})
	db, r := setup(t,
		Kind{Module: "testmod", Name: "slow", Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			<-release
			return nil, nil
		}},
		Kind{Module: "othermod", Name: "quick", Run: noop},
	)
	defer close(release)
	slow := enqueue(t, db, r, "testmod.slow", nil)
	waiting := enqueue(t, db, r, "testmod.slow", nil)
	quick := enqueue(t, db, r, "othermod.quick", nil)
	start(t, db, r, "test/1", map[string]int{"testmod": 1, "othermod": 1}, time.Second)

	// testmod's only worker is busy before othermod's job is looked at:
	// the two modules' workers start independently, so the quick job may
	// otherwise finish before the slow one is claimed.
	waitState(t, db, slow.ID, StateRunning)
	waitState(t, db, quick.ID, StateSucceeded)
	if got := read(t, db, slow.ID).State; got != StateRunning {
		t.Errorf("testmod's first job is %s; want still running", got)
	}
	if got := read(t, db, waiting.ID).State; got != StateQueued {
		t.Errorf("testmod's second job is %s; want queued behind its only worker", got)
	}
}

// Test 6: a queued job is cancelled at once; a running one stops at its
// next renewal and ends cancelled, unless it succeeds first; cancelling a
// final one changes nothing.
func TestCancel(t *testing.T) {
	ctx := context.Background()
	finishAnyway := make(chan struct{})
	db, r := setup(t,
		Kind{Module: "testmod", Name: "wait", Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			<-ctx.Done()
			return nil, context.Cause(ctx)
		}},
		Kind{Module: "testmod", Name: "stubborn", Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			<-ctx.Done()
			<-finishAnyway
			return nil, nil
		}},
	)

	queued := enqueue(t, db, r, "testmod.wait", nil)
	got, err := Cancel(ctx, db, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateCancelled || !got.CancelRequested || got.EndTime == nil ||
		connect.Code(got.Error.GetCode()) != connect.CodeCanceled {
		t.Fatalf("cancelling a queued job: %+v", got)
	}

	start(t, db, r, "test/1", map[string]int{"testmod": 2}, time.Second)
	running := enqueue(t, db, r, "testmod.wait", nil)
	stubborn := enqueue(t, db, r, "testmod.stubborn", nil)
	waitState(t, db, running.ID, StateRunning)
	waitState(t, db, stubborn.ID, StateRunning)
	for _, op := range []*Operation{running, stubborn} {
		got, err := Cancel(ctx, db, op.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != StateRunning || !got.CancelRequested {
			t.Fatalf("cancelling a running job: %+v", got)
		}
	}
	got = waitState(t, db, running.ID, StateCancelled)
	if connect.Code(got.Error.GetCode()) != connect.CodeCanceled || got.EndTime == nil {
		t.Errorf("cancelled while running: %+v", got)
	}
	close(finishAnyway)
	waitState(t, db, stubborn.ID, StateSucceeded)

	// A final operation: returned as it is, and not written.
	var before time.Time
	if err := db.QueryRow(ctx, `SELECT system_updated_at FROM jobs.operations WHERE public_id = $1`, stubborn.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	got, err = Cancel(ctx, db, stubborn.ID)
	if err != nil || got.State != StateSucceeded || got.Error != nil {
		t.Fatalf("cancelling a final job: %+v, %v", got, err)
	}
	var after time.Time
	if err := db.QueryRow(ctx, `SELECT system_updated_at FROM jobs.operations WHERE public_id = $1`, stubborn.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(before) {
		t.Errorf("cancelling a final job wrote it: system_updated_at %v, was %v", after, before)
	}

	if _, err := Cancel(ctx, db, "0b5e1c4e-3f6a-4c1d-9a63-5d2f1b7c8e90"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown ID: %v; want NotFound", err)
	}
	if _, err := Cancel(ctx, db, "not-a-uuid"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("bad ID: %v; want InvalidArgument", err)
	}
}

// Test 7: two schedulers at once queue one job per interval, and never two
// live at once.
func TestPeriodic(t *testing.T) {
	const interval = 300 * time.Millisecond
	db, r := setup(t, Kind{Module: "testmod", Name: "tick", Interval: interval, Run: noop})
	began := time.Now()
	stopA := start(t, db, r, "test/a", nil, time.Second)
	stopB := start(t, db, r, "test/b", nil, time.Second)
	time.Sleep(1500 * time.Millisecond)
	stopA()
	stopB()
	elapsed := time.Since(began)

	rows, err := db.Query(context.Background(), `
		SELECT created_at, ended_at FROM jobs.operations WHERE kind = 'testmod.tick' ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var prevEnd *time.Time
	n := 0
	for rows.Next() {
		var created time.Time
		var ended *time.Time
		if err := rows.Scan(&created, &ended); err != nil {
			t.Fatal(err)
		}
		if prevEnd == nil && n > 0 {
			t.Fatalf("job %d was queued while job %d hadn't ended", n+1, n)
		}
		if prevEnd != nil && created.Sub(*prevEnd) < interval {
			t.Errorf("job %d was queued %v after the last ended; want at least %v", n+1, created.Sub(*prevEnd), interval)
		}
		prevEnd = ended
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// With every job queued at least an interval after the last ended, at
	// most one per interval fits in the time the schedulers ran.
	if most := int(elapsed/interval) + 1; n < 2 || n > most {
		t.Errorf("%d periodic jobs in %v at a %v interval; want 2 to %d", n, elapsed, interval, most)
	}
}

// Test 9: on shutdown, running jobs get the grace; those still running then
// are stopped and left for their leases to expire, never marked failed.
func TestShutdown(t *testing.T) {
	db, r := setup(t,
		Kind{Module: "testmod", Name: "brief", Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			time.Sleep(100 * time.Millisecond)
			return nil, nil
		}},
		Kind{Module: "testmod", Name: "endless", Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			<-ctx.Done()
			return nil, context.Cause(ctx)
		}},
	)
	stop := start(t, db, r, "test/1", map[string]int{"testmod": 2}, 300*time.Millisecond)
	endless := enqueue(t, db, r, "testmod.endless", nil)
	waitState(t, db, endless.ID, StateRunning)
	brief := enqueue(t, db, r, "testmod.brief", nil)
	waitState(t, db, brief.ID, StateRunning)

	began := time.Now()
	stop()
	if took := time.Since(began); took < 300*time.Millisecond || took > 2*time.Second {
		t.Errorf("shutdown took %v; want the 300ms grace, and not much more", took)
	}
	if got := read(t, db, brief.ID).State; got != StateSucceeded {
		t.Errorf("the brief job is %s; want it finished within the grace", got)
	}
	if got := read(t, db, endless.ID); got.State != StateRunning || got.Error != nil {
		t.Fatalf("the endless job after shutdown: %+v; want it left running", got)
	}

	// Another replica's reaper returns it once the lease runs out.
	waitFor(t, "the lease to expire and the job to be reaped", func() bool {
		n, err := reap(context.Background(), db, fast)
		if err != nil {
			t.Fatal(err)
		}
		return n == 1
	})
	if got := read(t, db, endless.ID).State; got != StateQueued {
		t.Errorf("after the reaper: %s; want queued", got)
	}
}

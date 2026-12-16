//go:build integration

package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Integration tests 1-3 of docs/archive/batch-jobs/spec.md, with test-only kinds
// in module testmod.

// fast are timings short enough for tests. The lease is 20 renewals long,
// so a busy CI runner doesn't lose a live worker's lease to the reaper.
var fast = Timings{
	Lease:       time.Second,
	Renew:       50 * time.Millisecond,
	Reap:        50 * time.Millisecond,
	Poll:        20 * time.Millisecond,
	Schedule:    50 * time.Millisecond,
	KeyRetry:    100 * time.Millisecond,
	BackoffBase: 100 * time.Millisecond,
	BackoffMax:  400 * time.Millisecond,
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// setup returns a migrated database and a registry with the kinds.
func setup(t *testing.T, kinds ...Kind) (*pgxpool.Pool, *Registry) {
	t.Helper()
	db := tu.FixtureDatabase(t).Pool(t)
	r := NewRegistry()
	for _, k := range kinds {
		if err := r.Register(k); err != nil {
			t.Fatal(err)
		}
	}
	return db, r
}

func newWorker(db *pgxpool.Pool, r *Registry, name string) *worker {
	var kinds []string
	for _, k := range r.Kinds() {
		kinds = append(kinds, k.FullName())
	}
	return &worker{name: name, module: "testmod", kinds: kinds, db: db, registry: r, timings: fast, logger: quiet}
}

func enqueue(t *testing.T, db *pgxpool.Pool, r *Registry, kind string, req proto.Message) *Operation {
	t.Helper()
	k, ok := r.Kind(kind)
	if !ok {
		t.Fatalf("kind %s isn't registered", kind)
	}
	op, err := Enqueue(context.Background(), db, k, req, "4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	return op
}

// read returns the operation as stored.
func read(t *testing.T, db *pgxpool.Pool, id string) *Operation {
	t.Helper()
	op, err := scanOperation(db.QueryRow(context.Background(),
		`SELECT `+operationColumns+` FROM jobs.operations WHERE public_id = $1`, id))
	if err != nil {
		t.Fatal(err)
	}
	return op
}

// unmarshalResponse decodes a stored response: an Any holding m's type.
func unmarshalResponse(b []byte, m proto.Message) error {
	var a anypb.Any
	if err := proto.Unmarshal(b, &a); err != nil {
		return err
	}
	return a.UnmarshalTo(m)
}

// step runs one worker step, and fails the test if it found no job when
// want is true, or one when it's false.
func step(t *testing.T, w *worker, want bool) {
	t.Helper()
	found, err := w.step(context.Background(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if found != want {
		t.Fatalf("worker %s found a job: %v; want %v", w.name, found, want)
	}
}

// waitFor polls cond until it holds, or fails after 5 seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Test 1: a queued job is claimed, runs, reports progress (written by lease
// renewal while it runs), and succeeds with its response.
func TestJobSucceeds(t *testing.T) {
	release := make(chan struct{})
	db, r := setup(t, Kind{
		Module: "testmod", Name: "upper",
		Request: &wrapperspb.StringValue{}, Response: &wrapperspb.StringValue{},
		Run: func(ctx context.Context, job *Job) (proto.Message, error) {
			job.Progress(2, 4)
			<-release
			job.Progress(4, 4)
			return wrapperspb.String(strings.ToUpper(job.Request.(*wrapperspb.StringValue).GetValue())), nil
		},
	})
	op := enqueue(t, db, r, "testmod.upper", wrapperspb.String("parcel"))
	if op.State != StateQueued || op.Attempt != 0 || op.StartTime != nil {
		t.Fatalf("queued: %+v", op)
	}

	w := newWorker(db, r, "test/1/0")
	done := make(chan struct{})
	go func() { defer close(done); step(t, w, true) }()
	waitFor(t, "progress 2 of 4 while running", func() bool {
		got := read(t, db, op.ID)
		return got.State == StateRunning && got.ProgressDone != nil && *got.ProgressDone == 2
	})
	close(release)
	<-done

	got := read(t, db, op.ID)
	if got.State != StateSucceeded || got.Attempt != 1 || got.StartTime == nil || got.EndTime == nil || got.Error != nil {
		t.Fatalf("finished: %+v", got)
	}
	if *got.ProgressDone != 4 || *got.ProgressTotal != 4 {
		t.Errorf("progress %d of %d; want 4 of 4", *got.ProgressDone, *got.ProgressTotal)
	}
	var resp wrapperspb.StringValue
	if err := unmarshalResponse(got.Response, &resp); err != nil || resp.GetValue() != "PARCEL" {
		t.Errorf("response %q, %v; want PARCEL", resp.GetValue(), err)
	}
	step(t, w, false)
}

// Test 2: a permanent error fails at once, with its code and details; a
// retryable one is retried after the backoff and fails after max_attempts,
// storing a non-Connect error as Internal "job failed".
func TestJobFailures(t *testing.T) {
	attempts := 0
	db, r := setup(t,
		Kind{Module: "testmod", Name: "reject", Run: func(context.Context, *Job) (proto.Message, error) {
			err := connect.NewError(connect.CodeInvalidArgument, errors.New("row 3 is invalid"))
			d, _ := connect.NewErrorDetail(&errdetails.BadRequest{
				FieldViolations: []*errdetails.BadRequest_FieldViolation{{Field: "rows[3]", Description: "invalid"}}})
			err.AddDetail(d)
			return nil, err
		}},
		Kind{Module: "testmod", Name: "flaky", MaxAttempts: 3, Run: func(context.Context, *Job) (proto.Message, error) {
			attempts++
			return nil, errors.New(`relation "core.secret" does not exist`)
		}},
	)
	w := newWorker(db, r, "test/1/0")

	rejected := enqueue(t, db, r, "testmod.reject", nil)
	step(t, w, true)
	got := read(t, db, rejected.ID)
	if got.State != StateFailed || got.Attempt != 1 || connect.Code(got.Error.GetCode()) != connect.CodeInvalidArgument ||
		got.Error.GetMessage() != "row 3 is invalid" || len(got.Error.GetDetails()) != 1 {
		t.Fatalf("permanent: %+v", got)
	}

	flaky := enqueue(t, db, r, "testmod.flaky", nil)
	step(t, w, true)
	for attempt := 1; attempt <= 3; attempt++ {
		got := read(t, db, flaky.ID)
		if attempt < 3 {
			if got.State != StateQueued || got.Error != nil || got.EndTime != nil {
				t.Fatalf("after attempt %d: %+v", attempt, got)
			}
			// Due the backoff after the failure was written: run_after and
			// system_updated_at are set in one transaction, so the check
			// doesn't depend on how fast the test runs.
			var due time.Duration
			if err := db.QueryRow(context.Background(), `SELECT extract(epoch FROM run_after - system_updated_at)::float8 * 1e9
				FROM jobs.operations WHERE public_id = $1`, flaky.ID).Scan(&due); err != nil {
				t.Fatal(err)
			}
			if want := backoff(attempt, fast.BackoffBase, fast.BackoffMax); due.Round(time.Millisecond) != want {
				t.Fatalf("after attempt %d: due %v after the failure; want %v", attempt, due, want)
			}
			waitFor(t, "the retry to be claimed", func() bool {
				found, err := w.step(context.Background(), context.Background())
				if err != nil {
					t.Fatal(err)
				}
				return found
			})
			continue
		}
		if got.State != StateFailed || got.Attempt != 3 || connect.Code(got.Error.GetCode()) != connect.CodeInternal ||
			got.Error.GetMessage() != "job failed" {
			t.Fatalf("after the last attempt: %+v, error %v", got, got.Error)
		}
	}
	if attempts != 3 {
		t.Errorf("%d attempts; want 3", attempts)
	}
}

// Test 3: a worker that dies mid-job (claims it, never renews) loses it
// when the lease runs out; another worker claims it again, and the first
// can't finish it afterwards. A running worker whose lease is taken stops
// its job and writes nothing.
func TestLostLease(t *testing.T) {
	db, r := setup(t,
		Kind{Module: "testmod", Name: "second_time", Response: &wrapperspb.Int64Value{},
			Run: func(ctx context.Context, job *Job) (proto.Message, error) {
				return wrapperspb.Int64(int64(job.Attempt)), nil
			}},
		Kind{Module: "testmod", Name: "block", MaxAttempts: 1,
			Run: func(ctx context.Context, job *Job) (proto.Message, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
	)
	ctx := context.Background()
	a, b := newWorker(db, r, "test/1/a"), newWorker(db, r, "test/1/b")

	op := enqueue(t, db, r, "testmod.second_time", nil)
	dead, err := claim(ctx, db, "testmod", a.kinds, a.name, fast)
	if err != nil || dead == nil {
		t.Fatalf("claim: %v, %v", dead, err)
	}
	step(t, b, false) // still leased to a
	waitFor(t, "the reaper to return the job", func() bool {
		n, err := reap(ctx, db, fast)
		if err != nil {
			t.Fatal(err)
		}
		return n == 1
	})
	if got := read(t, db, op.ID); got.State != StateQueued || got.Attempt != 1 {
		t.Fatalf("reaped: %+v", got)
	}
	waitFor(t, "b to claim it after the backoff", func() bool {
		found, err := b.step(ctx, ctx)
		if err != nil {
			t.Fatal(err)
		}
		return found
	})
	got := read(t, db, op.ID)
	var resp wrapperspb.Int64Value
	if err := unmarshalResponse(got.Response, &resp); got.State != StateSucceeded || err != nil || resp.GetValue() != 2 {
		t.Fatalf("b's attempt: %+v, response %d", got, resp.GetValue())
	}
	if err := finish(ctx, db, dead, a.name, progress{}, StateFailed, nil, workerStopped, 0); !errors.Is(err, errLeaseLost) {
		t.Fatalf("a finishing afterwards: %v; want errLeaseLost", err)
	}
	if got := read(t, db, op.ID); got.State != StateSucceeded {
		t.Fatalf("after a's late finish: %+v", got)
	}

	// A live worker whose lease is taken from it.
	blocked := enqueue(t, db, r, "testmod.block", nil)
	done := make(chan struct{})
	go func() { defer close(done); step(t, a, true) }()
	waitFor(t, "a to run the blocking job", func() bool { return read(t, db, blocked.ID).State == StateRunning })
	if _, err := db.Exec(ctx, `UPDATE jobs.operations SET lease_owner = 'test/1/other' WHERE public_id = $1`, blocked.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a's job didn't stop after its lease was taken")
	}
	if got := read(t, db, blocked.ID); got.State != StateRunning {
		t.Fatalf("a wrote %s after losing the lease; want the row left running", got.State)
	}

	// Its lease expires with every attempt used: the reaper fails it.
	waitFor(t, "the reaper to fail the job", func() bool {
		n, err := reap(ctx, db, fast)
		if err != nil {
			t.Fatal(err)
		}
		return n == 1
	})
	got = read(t, db, blocked.ID)
	if got.State != StateFailed || connect.Code(got.Error.GetCode()) != connect.CodeUnavailable || got.EndTime == nil {
		t.Fatalf("reaped on its last attempt: %+v", got)
	}
}

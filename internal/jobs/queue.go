package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
)

// Timings are the queue's fixed intervals (spec, Claiming and leases). The
// service always uses DefaultTimings; tests shorten them.
type Timings struct {
	Lease       time.Duration // how long a claim holds a job without renewal
	Renew       time.Duration // how often a running job's lease is renewed
	Reap        time.Duration // how often expired leases are returned
	Poll        time.Duration // how long an idle worker waits before claiming again
	Schedule    time.Duration // how often periodic kinds are checked
	KeyRetry    time.Duration // how long a job whose key is busy waits
	BackoffBase time.Duration // the first retry's wait
	BackoffMax  time.Duration // the longest retry wait
}

// DefaultTimings returns the spec's values.
func DefaultTimings() Timings {
	return Timings{
		Lease:       60 * time.Second,
		Renew:       20 * time.Second,
		Reap:        15 * time.Second,
		Poll:        2 * time.Second,
		Schedule:    10 * time.Second,
		KeyRetry:    5 * time.Second,
		BackoffBase: 10 * time.Second,
		BackoffMax:  10 * time.Minute,
	}
}

// State is an operation's state, as stored.
type State string

const (
	StateQueued    State = "queued"
	StateRunning   State = "running"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateCancelled State = "cancelled"
)

// Final reports whether nothing but retention changes an operation in s.
func (s State) Final() bool {
	return s == StateSucceeded || s == StateFailed || s == StateCancelled
}

// Operation is a jobs.operations row, as the API shows it.
type Operation struct {
	ID              string // public_id
	Kind            string
	State           State
	CreateTime      time.Time
	StartTime       *time.Time
	EndTime         *time.Time
	ProgressDone    *int64
	ProgressTotal   *int64
	Attempt         int
	Response        []byte // a google.protobuf.Any holding the mesh response, binary protobuf
	Error           *statuspb.Status
	CancelRequested bool
}

// operationColumns are scanned by scanOperation, in order.
const operationColumns = `public_id::text, kind, state, created_at, started_at, ended_at,
	progress_done, progress_total, attempt, response, error, cancel_requested_at IS NOT NULL`

func scanOperation(row pgx.Row) (*Operation, error) {
	var op Operation
	var errBytes []byte
	if err := row.Scan(&op.ID, &op.Kind, &op.State, &op.CreateTime, &op.StartTime, &op.EndTime,
		&op.ProgressDone, &op.ProgressTotal, &op.Attempt, &op.Response, &errBytes, &op.CancelRequested); err != nil {
		return nil, err
	}
	if errBytes != nil {
		op.Error = &statuspb.Status{}
		if err := proto.Unmarshal(errBytes, op.Error); err != nil {
			return nil, fmt.Errorf("operation %s: stored error: %w", op.ID, err)
		}
	}
	return &op, nil
}

// Enqueue queues a job of the kind, and returns its operation. A starting
// RPC calls it; it never runs the job. request must be of the kind's
// request type, or nil when the kind has none.
func Enqueue(ctx context.Context, db *pgxpool.Pool, kind *Kind, request proto.Message, traceID string) (*Operation, error) {
	var reqBytes []byte
	switch {
	case kind.Request == nil && request != nil, kind.Request != nil && request == nil:
		return nil, fmt.Errorf("job kind %s: request %T doesn't match the kind's", kind.FullName(), request)
	case request != nil:
		if got, want := request.ProtoReflect().Descriptor().FullName(), kind.Request.ProtoReflect().Descriptor().FullName(); got != want {
			return nil, fmt.Errorf("job kind %s: request is %s; want %s", kind.FullName(), got, want)
		}
		var err error
		if reqBytes, err = proto.Marshal(request); err != nil {
			return nil, err
		}
	}
	var key *string
	if kind.ConcurrencyKey != nil && request != nil {
		if k := kind.ConcurrencyKey(request); k != "" {
			key = &k
		}
	}
	return scanOperation(db.QueryRow(ctx, `
		INSERT INTO jobs.operations (module, kind, state, request, max_attempts, concurrency_key, trace_id)
		VALUES ($1, $2, 'queued', $3, $4, $5, $6)
		RETURNING `+operationColumns,
		kind.Module, kind.FullName(), reqBytes, kind.MaxAttempts, key, traceID))
}

// claimed is a job a worker holds the lease on.
type claimed struct {
	operationID int64
	publicID    string
	kind        string
	request     []byte
	attempt     int
	maxAttempts int
	traceID     string
}

// claim leases the earliest due queued job of the module, among the kinds
// given, to worker. It returns nil when there's none. A job whose
// concurrency key is already running waits KeyRetry, and the next is tried.
func claim(ctx context.Context, db *pgxpool.Pool, module string, kinds []string, worker string, t Timings) (*claimed, error) {
	for {
		c, busy, err := claimOne(ctx, db, module, kinds, worker, t)
		if err != nil || !busy {
			return c, err
		}
	}
}

// claimOne makes one claim. busy reports that the row it chose had a
// running key, and was put back.
//
// The spec's single UPDATE becomes a SELECT and an UPDATE in one
// transaction, so that when the update breaks idx_operations_running_key
// the worker knows which row to put back.
func claimOne(ctx context.Context, db *pgxpool.Pool, module string, kinds []string, worker string, t Timings) (c *claimed, busy bool, err error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit

	var id int64
	err = tx.QueryRow(ctx, `
		SELECT operation_id FROM jobs.operations
		WHERE module = $1 AND state = 'queued' AND run_after <= now() AND kind = ANY($2)
		ORDER BY run_after, operation_id
		FOR UPDATE SKIP LOCKED LIMIT 1`, module, kinds).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, tx.Commit(ctx)
	}
	if err != nil {
		return nil, false, err
	}

	sp, err := tx.Begin(ctx) // a savepoint, so a key clash leaves the transaction usable
	if err != nil {
		return nil, false, err
	}
	c = &claimed{operationID: id}
	err = sp.QueryRow(ctx, `
		UPDATE jobs.operations
		SET state = 'running', attempt = attempt + 1,
		    started_at = coalesce(started_at, now()),
		    lease_owner = $2, lease_expires_at = now() + $3::interval
		WHERE operation_id = $1
		RETURNING public_id::text, kind, request, attempt, max_attempts, trace_id`,
		id, worker, t.Lease).Scan(&c.publicID, &c.kind, &c.request, &c.attempt, &c.maxAttempts, &c.traceID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "idx_operations_running_key" {
		if err := sp.Rollback(ctx); err != nil {
			return nil, false, err
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs.operations SET run_after = now() + $2::interval WHERE operation_id = $1`,
			id, t.KeyRetry); err != nil {
			return nil, false, err
		}
		return nil, true, tx.Commit(ctx)
	}
	if err != nil {
		return nil, false, err
	}
	if err := sp.Commit(ctx); err != nil {
		return nil, false, err
	}
	return c, false, tx.Commit(ctx)
}

// progress is what a job last reported; set is false until it reports.
type progress struct {
	set         bool
	done, total int64
}

// progressArgs returns the progress columns' new values: nulls leave the
// stored ones (see the coalesce in renew and finish).
func (p progress) args() (done, total any, set bool) {
	if !p.set {
		return nil, nil, false
	}
	if p.total < 0 {
		return p.done, nil, true
	}
	return p.done, p.total, true
}

// leaseLost reports that the row is no longer leased to the worker.
var errLeaseLost = errors.New("the job's lease was lost")

// renew extends the lease and writes progress. It reports whether a cancel
// has been requested, or errLeaseLost.
func renew(ctx context.Context, db *pgxpool.Pool, c *claimed, worker string, p progress, t Timings) (cancelRequested bool, err error) {
	done, total, set := p.args()
	err = db.QueryRow(ctx, `
		UPDATE jobs.operations
		SET lease_expires_at = now() + $3::interval,
		    progress_done = CASE WHEN $4 THEN $5::bigint ELSE progress_done END,
		    progress_total = CASE WHEN $4 THEN $6::bigint ELSE progress_total END
		WHERE operation_id = $1 AND state = 'running' AND lease_owner = $2
		RETURNING cancel_requested_at IS NOT NULL`,
		c.operationID, worker, t.Lease, set, done, total).Scan(&cancelRequested)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errLeaseLost
	}
	return cancelRequested, err
}

// finish writes an attempt's end: to, with the response or error, or back
// to queued after runAfter. It returns errLeaseLost when the row is no
// longer the worker's, and writes nothing then.
func finish(ctx context.Context, db *pgxpool.Pool, c *claimed, worker string, p progress,
	to State, response []byte, status *statuspb.Status, runAfter time.Duration) error {
	var errBytes []byte
	if status != nil && to != StateQueued {
		var err error
		if errBytes, err = proto.Marshal(status); err != nil {
			return err
		}
	}
	done, total, set := p.args()
	tag, err := db.Exec(ctx, `
		UPDATE jobs.operations
		SET state = $3,
		    response = $4, error = $5,
		    ended_at = CASE WHEN $3 = 'queued' THEN NULL ELSE now() END,
		    run_after = CASE WHEN $3 = 'queued' THEN now() + $6::interval ELSE run_after END,
		    lease_owner = NULL, lease_expires_at = NULL,
		    progress_done = CASE WHEN $7 THEN $8::bigint ELSE progress_done END,
		    progress_total = CASE WHEN $7 THEN $9::bigint ELSE progress_total END
		WHERE operation_id = $1 AND state = 'running' AND lease_owner = $2`,
		c.operationID, worker, string(to), response, errBytes, runAfter, set, done, total)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errLeaseLost
	}
	return nil
}

// workerStopped is stored on an operation whose last attempt's lease ran
// out: its worker stopped or lost the database.
var workerStopped = &statuspb.Status{
	Code:    int32(connect.CodeUnavailable),
	Message: "the job's worker stopped before it finished",
}

// reap returns running jobs whose lease has expired: to queued after the
// backoff, to failed when they've used every attempt, or to cancelled when
// a cancel was requested. It returns how many it changed.
func reap(ctx context.Context, db *pgxpool.Pool, t Timings) (int64, error) {
	stopped, err := proto.Marshal(workerStopped)
	if err != nil {
		return 0, err
	}
	cancelled, err := proto.Marshal(cancelledStatus)
	if err != nil {
		return 0, err
	}
	tag, err := db.Exec(ctx, `
		WITH expired AS (
		  SELECT operation_id,
		         CASE WHEN cancel_requested_at IS NOT NULL THEN 'cancelled'
		              WHEN attempt >= max_attempts THEN 'failed'
		              ELSE 'queued' END AS next
		  FROM jobs.operations
		  WHERE state = 'running' AND lease_expires_at < now()
		  FOR UPDATE SKIP LOCKED)
		UPDATE jobs.operations o
		SET state = e.next,
		    error = CASE e.next WHEN 'failed' THEN $1::bytea WHEN 'cancelled' THEN $2::bytea END,
		    ended_at = CASE WHEN e.next = 'queued' THEN NULL ELSE now() END,
		    run_after = CASE WHEN e.next = 'queued'
		      THEN now() + least($3::interval * power(2, o.attempt - 1), $4::interval)
		      ELSE o.run_after END,
		    lease_owner = NULL, lease_expires_at = NULL
		FROM expired e
		WHERE o.operation_id = e.operation_id AND o.state = 'running' AND o.lease_expires_at < now()`,
		stopped, cancelled, t.BackoffBase, t.BackoffMax)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// cancelledStatus is stored on a cancelled operation.
var cancelledStatus = &statuspb.Status{
	Code:    int32(connect.CodeCanceled),
	Message: "the operation was cancelled",
}

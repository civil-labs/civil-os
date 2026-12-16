package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	"github.com/civil-labs/civil-os/internal/tracectx"
)

// DefaultWorkers is a module's worker count when Config.Workers doesn't
// name it.
const DefaultWorkers = 2

// Config is a Runner's.
type Config struct {
	DB       *pgxpool.Pool
	Registry *Registry
	// Workers is each module's worker count; DefaultWorkers when absent.
	Workers map[string]int
	// ShutdownGrace is how long running jobs get once Run's context ends.
	ShutdownGrace time.Duration
	Timings       Timings
	Logger        *slog.Logger
	// Owner prefixes the lease owner of each worker, <Owner>/<n>.
	// <host>/<pid> when empty.
	Owner string
}

// Runner runs every registered module's workers, the reaper and the
// periodic scheduler.
type Runner struct{ cfg Config }

// NewRunner returns a runner for cfg.
func NewRunner(cfg Config) *Runner {
	if cfg.Owner == "" {
		host, _ := os.Hostname()
		cfg.Owner = fmt.Sprintf("%s/%d", host, os.Getpid())
	}
	return &Runner{cfg: cfg}
}

// Run works until ctx ends. Then it stops claiming, gives running jobs the
// shutdown grace, and cancels any still running with ErrShutdown, leaving
// their leases to run out. It returns once every worker has stopped.
func (r *Runner) Run(ctx context.Context) {
	logger := r.cfg.Logger
	stop, cancelStop := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancelStop(nil)

	var workers sync.WaitGroup
	n := 0
	for _, module := range r.cfg.Registry.Modules() {
		var kinds []string
		for _, k := range r.cfg.Registry.Kinds() {
			if k.Module == module {
				kinds = append(kinds, k.FullName())
			}
		}
		count, ok := r.cfg.Workers[module]
		if !ok {
			count = DefaultWorkers
		}
		logger.Info("starting job workers", slog.String("module", module), slog.Int("workers", count))
		for range count {
			w := &worker{name: fmt.Sprintf("%s/%d", r.cfg.Owner, n), module: module, kinds: kinds,
				db: r.cfg.DB, registry: r.cfg.Registry, timings: r.cfg.Timings, logger: logger.With(slog.String("module", module))}
			n++
			workers.Go(func() { r.work(ctx, stop, w) })
		}
	}

	var loops sync.WaitGroup
	loops.Go(func() { r.every(ctx, r.cfg.Timings.Reap, "reaping expired leases", r.reap) })
	loops.Go(func() { r.every(ctx, r.cfg.Timings.Schedule, "scheduling periodic jobs", r.schedule) })

	<-ctx.Done()
	logger.Info("stopping job workers", slog.String("grace", r.cfg.ShutdownGrace.String()))
	loops.Wait()
	done := make(chan struct{})
	go func() { workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(r.cfg.ShutdownGrace):
		logger.Warn("shutdown grace over; stopping running jobs")
		cancelStop(ErrShutdown)
		<-done
	}
}

// work runs w until ctx ends: claim, run, and wait Poll when idle.
func (r *Runner) work(ctx, stop context.Context, w *worker) {
	for ctx.Err() == nil {
		found, err := w.step(ctx, stop)
		if err != nil && ctx.Err() == nil {
			w.logger.Error("claiming a job", slog.Any("error", err))
		}
		if found {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(r.cfg.Timings.Poll):
		}
	}
}

// every calls fn each interval until ctx ends.
func (r *Runner) every(ctx context.Context, interval time.Duration, what string, fn func(context.Context) error) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			r.cfg.Logger.Error(what, slog.Any("error", err))
		}
	}
}

func (r *Runner) reap(ctx context.Context) error {
	n, err := reap(ctx, r.cfg.DB, r.cfg.Timings)
	if n > 0 {
		r.cfg.Logger.Warn("returned jobs whose lease expired", slog.Int64("operations", n))
	}
	return err
}

// schedule queues each periodic kind's next job, when none is queued or
// running and the last ended at least its interval ago. The unique
// periodic index makes concurrent replicas safe.
func (r *Runner) schedule(ctx context.Context) error {
	var errs []error
	for _, k := range r.cfg.Registry.Kinds() {
		if !k.Periodic() {
			continue
		}
		tag, err := r.cfg.DB.Exec(ctx, `
			INSERT INTO jobs.operations (module, kind, state, periodic, max_attempts, trace_id)
			SELECT $1, $2, 'queued', true, $3, $4
			WHERE NOT EXISTS (
			  SELECT 1 FROM jobs.operations
			  WHERE kind = $2 AND (state IN ('queued', 'running') OR ended_at > now() - $5::interval))
			ON CONFLICT DO NOTHING`,
			k.Module, k.FullName(), k.MaxAttempts, tracectx.New(), k.Interval)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.FullName(), err))
			continue
		}
		if tag.RowsAffected() > 0 {
			r.cfg.Logger.Debug("queued a periodic job", slog.String("kind", k.FullName()))
		}
	}
	return errors.Join(errs...)
}

// Cancel cancels an operation (spec, Cancellation): a queued one at once;
// a running one is asked to stop at its next lease renewal; a final one is
// left as it is. It returns the operation as it now is. An ID that isn't a
// UUID is InvalidArgument, and an unknown one NotFound.
func Cancel(ctx context.Context, db *pgxpool.Pool, id string) (*Operation, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("the operation ID must be a UUID"))
	}
	cancelled, err := proto.Marshal(cancelledStatus)
	if err != nil {
		return nil, err
	}
	// A final operation isn't written at all: the update skips it, and it's
	// read as it is.
	op, err := scanOperation(db.QueryRow(ctx, `
		WITH cancelled AS (
		  UPDATE jobs.operations
		  SET state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE state END,
		      error = CASE WHEN state = 'queued' THEN $2 ELSE error END,
		      ended_at = CASE WHEN state = 'queued' THEN now() ELSE ended_at END,
		      cancel_requested_at = coalesce(cancel_requested_at, now())
		  WHERE public_id = $1 AND state IN ('queued', 'running')
		  RETURNING `+operationColumns+`)
		SELECT * FROM cancelled
		UNION ALL
		SELECT `+operationColumns+` FROM jobs.operations
		WHERE public_id = $1 AND NOT EXISTS (SELECT 1 FROM cancelled)`, id, cancelled))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("operation %s not found", id))
	}
	return op, err
}

package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// Causes a running job's context is cancelled with.
var (
	errCancelRequested = errors.New("the operation was cancelled")
	errAttemptTimeout  = errors.New("the attempt ran past its kind's timeout")
	// ErrShutdown is the cause a Runner cancels running jobs with once the
	// shutdown grace is over. Nothing is written for them: their leases run
	// out and they're claimed again.
	ErrShutdown = errors.New("job-runner is shutting down")
)

// worker claims and runs one module's jobs, one at a time.
type worker struct {
	name     string // lease owner, <host>/<pid>/<n>
	module   string
	kinds    []string // the module's kinds' full names
	db       *pgxpool.Pool
	registry *Registry
	timings  Timings
	logger   *slog.Logger
}

// step claims one due job and runs it to the end of its attempt. It
// reports whether it found one. stop is cancelled, with ErrShutdown as its
// cause, when running jobs must stop at once.
func (w *worker) step(ctx, stop context.Context) (bool, error) {
	c, err := claim(ctx, w.db, w.module, w.kinds, w.name, w.timings)
	if err != nil || c == nil {
		return false, err
	}
	w.run(stop, c)
	return true, nil
}

// run runs one claimed attempt, renewing its lease, and writes its end.
func (w *worker) run(stop context.Context, c *claimed) {
	logger := w.logger.With(slog.String("operation_id", c.publicID), slog.String("kind", c.kind),
		slog.Int("attempt", c.attempt), slog.String("trace_id", c.traceID))
	kind, ok := w.registry.Kind(c.kind)
	if !ok { // claim only takes registered kinds
		logger.Error("claimed a kind that isn't registered")
		return
	}

	ctx, cancel := context.WithCancelCause(stop)
	defer cancel(nil)
	ctx, cancelTimeout := context.WithTimeoutCause(ctx, kind.Timeout, errAttemptTimeout)
	defer cancelTimeout()

	var mu sync.Mutex
	var p progress
	job := &Job{ID: c.publicID, Attempt: c.attempt, TraceID: c.traceID, DB: w.db,
		progress: func(done, total int64) {
			mu.Lock()
			p = progress{set: true, done: done, total: total}
			mu.Unlock()
		}}
	current := func() progress { mu.Lock(); defer mu.Unlock(); return p }

	// Renew the lease until the attempt ends. A lost lease or a cancel
	// request cancels the job's context.
	renewDone := make(chan struct{})
	attemptDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		tick := time.NewTicker(w.timings.Renew)
		defer tick.Stop()
		for {
			select {
			case <-attemptDone:
				return
			case <-tick.C:
			}
			cancelRequested, err := renew(stop, w.db, c, w.name, current(), w.timings)
			switch {
			case errors.Is(err, errLeaseLost):
				cancel(errLeaseLost)
				return
			case err != nil:
				// The lease may still be good; the next renewal tries again.
				logger.Warn("renewing the job's lease", slog.Any("error", err))
			case cancelRequested:
				cancel(errCancelRequested)
			}
		}
	}()

	var response proto.Message
	var runErr error
	if kind.Request != nil {
		req := kind.Request.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(c.request, req); err != nil {
			runErr = Permanent(fmt.Errorf("decoding the request: %w", err))
		}
		job.Request = req
	}
	if runErr == nil {
		logger.Info("job started")
		response, runErr = safeRun(ctx, kind, job)
	}
	close(attemptDone)
	<-renewDone

	cause := context.Cause(ctx)
	if errors.Is(cause, ErrShutdown) || errors.Is(cause, errLeaseLost) {
		// Not ours to write: the lease runs out, or already has.
		logger.Warn("job stopped without finishing", slog.Any("cause", cause))
		return
	}

	// Writes use a context of their own, so a shutdown that comes now
	// doesn't lose a finished job's result.
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(stop), 10*time.Second)
	defer wcancel()
	write := func(to State, resp []byte, status *statuspb.Status, after time.Duration) {
		err := finish(wctx, w.db, c, w.name, current(), to, resp, status, after)
		if errors.Is(err, errLeaseLost) {
			logger.Warn("job finished after its lease was lost; its result is dropped", slog.String("state", string(to)))
			return
		}
		if err != nil {
			logger.Error("writing the job's end", slog.Any("error", err))
			return
		}
		if status != nil {
			logger.Info("job "+string(to), slog.String("error_code", connect.Code(status.GetCode()).String()))
			return
		}
		logger.Info("job " + string(to))
	}

	switch {
	case runErr == nil:
		var respBytes []byte
		if kind.Response != nil && response != nil {
			// Stored as an Any, so readers that don't know the kind can
			// return it with its type.
			a, err := anypb.New(response)
			if err == nil {
				respBytes, err = proto.Marshal(a)
			}
			if err != nil {
				logger.Error("encoding the job's response", slog.Any("error", err))
				write(StateFailed, nil, hiddenStatus(), 0)
				return
			}
		}
		write(StateSucceeded, respBytes, nil, 0)
	case errors.Is(cause, errCancelRequested):
		write(StateCancelled, nil, cancelledStatus, 0)
	default:
		o := classify(runErr)
		if errors.Is(cause, errAttemptTimeout) {
			o = outcome{status: &statuspb.Status{Code: int32(connect.CodeDeadlineExceeded), Message: errAttemptTimeout.Error()}}
		}
		if o.hidden {
			logger.Error("job attempt failed", slog.Any("error", runErr))
		}
		if o.permanent || c.attempt >= c.maxAttempts {
			write(StateFailed, nil, o.status, 0)
			return
		}
		write(StateQueued, nil, nil, backoff(c.attempt, w.timings.BackoffBase, w.timings.BackoffMax))
	}
}

// safeRun runs the kind, turning a panic into an error.
func safeRun(ctx context.Context, kind *Kind, job *Job) (resp proto.Message, err error) {
	defer func() {
		if r := recover(); r != nil {
			resp, err = nil, fmt.Errorf("job panicked: %v", r)
		}
	}()
	return kind.Run(ctx, job)
}

func hiddenStatus() *statuspb.Status {
	return &statuspb.Status{Code: int32(connect.CodeInternal), Message: hiddenMessage}
}

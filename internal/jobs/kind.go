// Package jobs is the batch job machinery job-runner runs: job kinds, the
// queue in jobs.operations, worker pools and periodic scheduling
// (docs/archive/batch-jobs/spec.md).
package jobs

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

// Defaults for a kind that leaves them unset.
const (
	DefaultMaxAttempts = 5
	DefaultTimeout     = time.Hour
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Kind is one kind of job. A module declares it and registers it at startup.
type Kind struct {
	// Module and Name are lower-case, [a-z][a-z0-9_]*. The kind's full name
	// is <module>.<name>.
	Module, Name string

	// Request is the mesh message a starting RPC queues, as an empty value
	// of its type. Nil for a kind with no request, such as a periodic one.
	Request proto.Message

	// Response is the mesh message a successful job returns, as an empty
	// value of its type. Nil for a kind with no response.
	Response proto.Message

	// Run does the work. It returns the response (nil when the kind has
	// none), or an error: see Permanent for how errors are treated.
	Run func(ctx context.Context, job *Job) (proto.Message, error)

	// MaxAttempts is how many claims a job gets before it fails.
	// DefaultMaxAttempts when zero.
	MaxAttempts int

	// Timeout is the longest one attempt may run. An attempt past it is
	// cancelled and counts as a failed attempt. DefaultTimeout when zero.
	Timeout time.Duration

	// ConcurrencyKey, when set, names a key per job. Two jobs with the same
	// non-empty key never run at once.
	ConcurrencyKey func(request proto.Message) string

	// Interval, when set, makes the kind periodic: job-runner queues one
	// when the last finished this long ago.
	Interval time.Duration
}

// FullName returns <module>.<name>.
func (k *Kind) FullName() string { return k.Module + "." + k.Name }

// Periodic reports whether job-runner schedules the kind itself.
func (k *Kind) Periodic() bool { return k.Interval > 0 }

func (k *Kind) validate() error {
	var errs []string
	for _, n := range []struct{ what, v string }{{"module", k.Module}, {"name", k.Name}} {
		if !namePattern.MatchString(n.v) {
			errs = append(errs, fmt.Sprintf("%s %q must match %s", n.what, n.v, namePattern))
		}
	}
	if k.Run == nil {
		errs = append(errs, "Run is nil")
	}
	if k.MaxAttempts < 0 {
		errs = append(errs, "MaxAttempts is negative")
	}
	if k.Timeout < 0 {
		errs = append(errs, "Timeout is negative")
	}
	if k.Interval < 0 {
		errs = append(errs, "Interval is negative")
	}
	if k.Interval > 0 && k.Request != nil {
		errs = append(errs, "a periodic kind has no request")
	}
	if len(errs) > 0 {
		return fmt.Errorf("job kind %s.%s: %s", k.Module, k.Name, strings.Join(errs, "; "))
	}
	return nil
}

// Registry holds an instance's job kinds.
type Registry struct {
	mu    sync.RWMutex
	kinds map[string]*Kind
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{kinds: map[string]*Kind{}} }

// Register adds a kind, filling in its defaults. It refuses an invalid kind
// and a full name already registered.
func (r *Registry) Register(k Kind) error {
	if err := k.validate(); err != nil {
		return err
	}
	if k.MaxAttempts == 0 {
		k.MaxAttempts = DefaultMaxAttempts
	}
	if k.Timeout == 0 {
		k.Timeout = DefaultTimeout
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.kinds[k.FullName()]; ok {
		return fmt.Errorf("job kind %s is already registered", k.FullName())
	}
	r.kinds[k.FullName()] = &k
	return nil
}

// Kind returns the registered kind with the full name.
func (r *Registry) Kind(fullName string) (*Kind, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	k, ok := r.kinds[fullName]
	return k, ok
}

// Kinds returns every registered kind, by full name.
func (r *Registry) Kinds() []*Kind {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Kind, 0, len(r.kinds))
	for _, k := range r.kinds {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b *Kind) int { return strings.Compare(a.FullName(), b.FullName()) })
	return out
}

// Modules returns the modules of the registered kinds, sorted.
func (r *Registry) Modules() []string {
	var out []string
	for _, k := range r.Kinds() {
		if !slices.Contains(out, k.Module) {
			out = append(out, k.Module)
		}
	}
	slices.Sort(out)
	return out
}

// Job is what a running job's Run is given.
type Job struct {
	// ID is the operation's public ID.
	ID string
	// Request is the queued request, decoded; nil when the kind has none.
	Request proto.Message
	// Attempt counts from 1.
	Attempt int
	// TraceID is the starting request's, or a new one for a periodic job.
	TraceID string
	// DB is job-runner's pool.
	DB *pgxpool.Pool

	progress func(done, total int64)
}

// Progress reports work done out of a total. A negative total means the
// total isn't known. It's written at the next lease renewal.
func (j *Job) Progress(done, total int64) {
	if j.progress != nil {
		j.progress(done, total)
	}
}

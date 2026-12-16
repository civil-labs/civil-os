package jobs

import (
	"errors"
	"time"

	"connectrpc.com/connect"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/types/known/anypb"
)

// Permanent marks err as permanent: the operation fails at once, with no
// more attempts. A *connect.Error inside is stored with its code, message
// and details; any other error is stored as Internal "job failed".
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err}
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// permanentCodes are the Connect codes that fail an operation at once:
// another attempt would get the same answer.
var permanentCodes = map[connect.Code]bool{
	connect.CodeInvalidArgument:    true,
	connect.CodeFailedPrecondition: true,
	connect.CodeNotFound:           true,
	connect.CodeAlreadyExists:      true,
	connect.CodePermissionDenied:   true,
	connect.CodeOutOfRange:         true,
}

// hiddenMessage is what an operation stores for an error that isn't a
// *connect.Error. Its own text may hold database detail, so it's only
// logged.
const hiddenMessage = "job failed"

// outcome is what a failed attempt means for its operation.
type outcome struct {
	// status is the error to store if the operation fails.
	status *statuspb.Status
	// permanent fails the operation now, whatever attempts are left.
	permanent bool
	// hidden is true when status isn't err's own: the caller logs err.
	hidden bool
}

// classify decides what a Run error means (spec, Retries and failures).
func classify(err error) outcome {
	var o outcome
	var perm *permanentError
	if errors.As(err, &perm) {
		o.permanent = true
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		o.status = statusOf(ce)
		if permanentCodes[ce.Code()] {
			o.permanent = true
		}
		return o
	}
	o.status = &statuspb.Status{Code: int32(connect.CodeInternal), Message: hiddenMessage}
	o.hidden = true
	return o
}

// statusOf converts a Connect error to the google.rpc.Status stored on the
// operation, details included.
func statusOf(ce *connect.Error) *statuspb.Status {
	s := &statuspb.Status{Code: int32(ce.Code()), Message: ce.Message()}
	for _, d := range ce.Details() {
		s.Details = append(s.Details, &anypb.Any{
			TypeUrl: "type.googleapis.com/" + d.Type(),
			Value:   d.Bytes(),
		})
	}
	return s
}

// Backoff before a retry: 10 s, doubled for each attempt after the first,
// at most 10 minutes.
const (
	backoffBase = 10 * time.Second
	backoffMax  = 10 * time.Minute
)

// backoff returns how long after a failed attempt (counting from 1) the
// job may be claimed again.
func backoff(attempt int) time.Duration {
	d := backoffBase
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= backoffMax {
			return backoffMax
		}
	}
	return d
}

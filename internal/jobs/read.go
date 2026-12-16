package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	operationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
)

// Get returns the operation. An ID that isn't a UUID is InvalidArgument,
// and an unknown one NotFound.
func Get(ctx context.Context, db *pgxpool.Pool, id string) (*Operation, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("the operation ID must be a UUID"))
	}
	op, err := scanOperation(db.QueryRow(ctx,
		`SELECT `+operationColumns+` FROM jobs.operations WHERE public_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("operation %s not found", id))
	}
	return op, err
}

// ErrCursorGone is returned by List when the operation a page continues
// after no longer exists: retention deleted it.
var ErrCursorGone = errors.New("the cursor's operation no longer exists")

// Filter narrows List.
type Filter struct {
	Kind  *string
	State *State
}

// List returns up to limit operations matching f, newest first (by
// created_at, then operation_id), after the operation with public ID
// afterID when it's set. That operation is looked up for its position, so
// the internal ID never leaves the database (plan, step 3.1).
func List(ctx context.Context, db *pgxpool.Pool, f Filter, afterID *string, limit int) ([]*Operation, error) {
	var afterCreated *time.Time
	var afterOp *int64
	if afterID != nil {
		var created time.Time
		var op int64
		err := db.QueryRow(ctx, `SELECT created_at, operation_id FROM jobs.operations WHERE public_id = $1`,
			*afterID).Scan(&created, &op)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCursorGone
		}
		if err != nil {
			return nil, err
		}
		afterCreated, afterOp = &created, &op
	}
	// Only the conditions in use, so the cursor is an index condition on
	// the list indexes rather than a filter.
	var where []string
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.Kind != nil {
		where = append(where, "kind = "+arg(*f.Kind))
	}
	if f.State != nil {
		where = append(where, "state = "+arg(string(*f.State)))
	}
	if afterCreated != nil {
		where = append(where, fmt.Sprintf("(created_at, operation_id) < (%s, %s)", arg(*afterCreated), arg(*afterOp)))
	}
	query := `SELECT ` + operationColumns + ` FROM jobs.operations`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC, operation_id DESC LIMIT " + arg(limit)
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Operation
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

var meshStates = map[State]operationsv1.State{
	StateQueued:    operationsv1.State_STATE_QUEUED,
	StateRunning:   operationsv1.State_STATE_RUNNING,
	StateSucceeded: operationsv1.State_STATE_SUCCEEDED,
	StateFailed:    operationsv1.State_STATE_FAILED,
	StateCancelled: operationsv1.State_STATE_CANCELLED,
}

// StateFromMesh returns the stored state for a mesh state, and false for
// STATE_UNSPECIFIED or an unknown value.
func StateFromMesh(s operationsv1.State) (State, bool) {
	for k, v := range meshStates {
		if v == s {
			return k, true
		}
	}
	return "", false
}

// Mesh returns the operation as the mesh message.
func (op *Operation) Mesh() (*operationsv1.Operation, error) {
	m := &operationsv1.Operation{
		Id:              op.ID,
		Kind:            op.Kind,
		State:           meshStates[op.State],
		Done:            op.State.Final(),
		CreateTime:      timestamppb.New(op.CreateTime),
		Attempt:         int32(op.Attempt),
		CancelRequested: op.CancelRequested,
	}
	if op.StartTime != nil {
		m.StartTime = timestamppb.New(*op.StartTime)
	}
	if op.EndTime != nil {
		m.EndTime = timestamppb.New(*op.EndTime)
	}
	if op.ProgressDone != nil {
		m.Progress = &operationsv1.Progress{Done: *op.ProgressDone, Total: op.ProgressTotal}
	}
	switch {
	case op.Error != nil:
		m.Result = &operationsv1.Operation_Error{Error: op.Error}
	case op.Response != nil:
		var a anypb.Any
		if err := proto.Unmarshal(op.Response, &a); err != nil {
			return nil, fmt.Errorf("operation %s: stored response: %w", op.ID, err)
		}
		m.Result = &operationsv1.Operation_Response{Response: &a}
	}
	return m, nil
}

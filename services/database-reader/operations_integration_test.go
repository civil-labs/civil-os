//go:build integration

package main

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	operationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Integration test 10 of docs/archive/batch-jobs/spec.md: GetOperation and
// ListOperations, with filters, ordering, pagination and NotFound.

// seedOperations inserts five operations and returns their public IDs by
// name. Newest first: e (running), then d and c (queued, inserted by one
// statement with the same created_at, so only operation_id orders them),
// b (failed, with an error) and a (succeeded, with a response and
// progress).
func seedOperations(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	ctx := context.Background()
	resp, err := anypb.New(wrapperspb.String("result"))
	if err != nil {
		t.Fatal(err)
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	errBytes, err := proto.Marshal(&statuspb.Status{Code: int32(connect.CodeInvalidArgument), Message: "row 3 is invalid"})
	if err != nil {
		t.Fatal(err)
	}

	ids := map[string]string{}
	one := func(name, sql string, args ...any) {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ids[name] = id
	}
	one("a", `INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, attempt, created_at,
			started_at, ended_at, response, progress_done, progress_total)
		VALUES ('testmod', 'testmod.one', 'succeeded', 5, 't', 1, now() - interval '5 minutes',
			now() - interval '5 minutes', now() - interval '4 minutes', $1, 3, 3)
		RETURNING public_id::text`, respBytes)
	one("b", `INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, attempt, created_at, ended_at, error)
		VALUES ('testmod', 'testmod.two', 'failed', 5, 't', 2, now() - interval '4 minutes', now() - interval '3 minutes', $1)
		RETURNING public_id::text`, errBytes)

	rows, err := pool.Query(ctx, `WITH pair AS (
		  INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, created_at)
		  VALUES ('testmod', 'testmod.one', 'queued', 5, 't', now() - interval '2 minutes'),
		         ('testmod', 'testmod.one', 'queued', 5, 't', now() - interval '2 minutes')
		  RETURNING operation_id, public_id)
		SELECT public_id::text FROM pair ORDER BY operation_id`)
	if err != nil {
		t.Fatal(err)
	}
	var pair []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		pair = append(pair, id)
	}
	if err := rows.Err(); err != nil || len(pair) != 2 {
		t.Fatalf("the same-time pair: %v, %v", pair, err)
	}
	ids["c"], ids["d"] = pair[0], pair[1]

	one("e", `INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id, attempt, created_at,
			started_at, lease_owner, lease_expires_at, cancel_requested_at)
		VALUES ('testmod', 'testmod.one', 'running', 5, 't', 1, now() - interval '1 minute',
			now() - interval '1 minute', 'w', now() + interval '1 minute', now())
		RETURNING public_id::text`)
	return ids
}

func TestGetOperation(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ids := seedOperations(t, pool)

	get := func(id string) (*operationsv1.Operation, error) {
		res, err := r.operations.GetOperation(ctx, connect.NewRequest(&operationsv1.GetOperationRequest{Id: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Operation, nil
	}

	a, err := get(ids["a"])
	if err != nil {
		t.Fatal(err)
	}
	var out wrapperspb.StringValue
	if a.GetState() != operationsv1.State_STATE_SUCCEEDED || !a.GetDone() || a.GetKind() != "testmod.one" ||
		a.StartTime == nil || a.EndTime == nil || a.GetAttempt() != 1 ||
		a.GetProgress().GetDone() != 3 || a.GetProgress().GetTotal() != 3 || a.GetResponse().UnmarshalTo(&out) != nil ||
		out.GetValue() != "result" {
		t.Errorf("a: %+v", a)
	}

	b, err := get(ids["b"])
	if err != nil {
		t.Fatal(err)
	}
	if b.GetState() != operationsv1.State_STATE_FAILED || !b.GetDone() || b.StartTime != nil ||
		connect.Code(b.GetError().GetCode()) != connect.CodeInvalidArgument || b.GetError().GetMessage() != "row 3 is invalid" ||
		b.Progress != nil {
		t.Errorf("b: %+v", b)
	}

	e, err := get(ids["e"])
	if err != nil {
		t.Fatal(err)
	}
	if e.GetState() != operationsv1.State_STATE_RUNNING || e.GetDone() || e.EndTime != nil || e.Result != nil || !e.GetCancelRequested() {
		t.Errorf("e: %+v", e)
	}

	if _, err := get("0b5e1c4e-3f6a-4c1d-9a63-5d2f1b7c8e90"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown ID: %v; want NotFound", err)
	}
	if _, err := get("not-a-uuid"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("bad ID: %v; want InvalidArgument", err)
	}
}

func TestListOperations(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ids := seedOperations(t, pool)
	name := map[string]string{}
	for n, id := range ids {
		name[id] = n
	}

	list := func(req *operationsv1.ListOperationsRequest) (*operationsv1.ListOperationsResponse, error) {
		res, err := r.operations.ListOperations(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	// all reads every page, returning the names in order and the pages' sizes.
	all := func(req *operationsv1.ListOperationsRequest) ([]string, []int) {
		t.Helper()
		var names []string
		var sizes []int
		for page := 0; ; page++ {
			res, err := list(req)
			if err != nil {
				t.Fatal(err)
			}
			if res.PageInfo.GetHasPreviousPage() != (page > 0) {
				t.Errorf("page %d: has_previous_page %v", page, res.PageInfo.GetHasPreviousPage())
			}
			for _, op := range res.Operations {
				names = append(names, name[op.GetId()])
			}
			sizes = append(sizes, len(res.Operations))
			if !res.PageInfo.GetHasNextPage() {
				return names, sizes
			}
			req = proto.Clone(req).(*operationsv1.ListOperationsRequest)
			req.After = res.PageInfo.EndCursor
		}
	}
	two := int32(2)

	// Newest first, d before c, and the page boundary between d and c.
	names, sizes := all(&operationsv1.ListOperationsRequest{First: &two})
	if !slices.Equal(names, []string{"e", "d", "c", "b", "a"}) || !slices.Equal(sizes, []int{2, 2, 1}) {
		t.Errorf("every operation in pages of 2: %v in pages %v; want [e d c b a] in [2 2 1]", names, sizes)
	}
	one := int32(1)
	if names, _ := all(&operationsv1.ListOperationsRequest{First: &one}); !slices.Equal(names, []string{"e", "d", "c", "b", "a"}) {
		t.Errorf("pages of 1: %v", names)
	}

	kind := "testmod.one"
	if names, _ := all(&operationsv1.ListOperationsRequest{Kind: &kind, First: &two}); !slices.Equal(names, []string{"e", "d", "c", "a"}) {
		t.Errorf("kind testmod.one: %v; want [e d c a]", names)
	}
	queued := operationsv1.State_STATE_QUEUED
	if names, _ := all(&operationsv1.ListOperationsRequest{State: &queued}); !slices.Equal(names, []string{"d", "c"}) {
		t.Errorf("queued: %v; want [d c]", names)
	}
	failed := operationsv1.State_STATE_FAILED
	if names, _ := all(&operationsv1.ListOperationsRequest{Kind: &kind, State: &failed}); len(names) != 0 {
		t.Errorf("testmod.one and failed: %v; want none", names)
	}

	// A cursor is only good for its own filter.
	first, err := list(&operationsv1.ListOperationsRequest{First: &two})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := list(&operationsv1.ListOperationsRequest{Kind: &kind, First: &two, After: first.PageInfo.EndCursor}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a cursor with another filter: %v; want InvalidArgument", err)
	}
	garbage := "not-a-cursor"
	if _, err := list(&operationsv1.ListOperationsRequest{After: &garbage}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a garbage cursor: %v; want InvalidArgument", err)
	}

	// A cursor whose operation retention has deleted.
	if _, err := pool.Exec(ctx, `DELETE FROM jobs.operations WHERE public_id = $1`, ids["d"]); err != nil {
		t.Fatal(err)
	}
	if _, err := list(&operationsv1.ListOperationsRequest{First: &two, After: first.PageInfo.EndCursor}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a deleted cursor: %v; want InvalidArgument", err)
	}
	empty, err := list(&operationsv1.ListOperationsRequest{State: &failed, Kind: &kind})
	if err != nil || empty.PageInfo.StartCursor != nil || empty.PageInfo.EndCursor != nil || empty.PageInfo.GetHasNextPage() {
		t.Errorf("an empty page: %+v, %v", empty.GetPageInfo(), err)
	}
}

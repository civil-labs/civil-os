//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	operationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1/operationsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// CancelOperation over the mesh: a queued operation is cancelled and
// returned; an unknown one is NotFound; a bad ID is InvalidArgument.
func TestCancelOperationRPC(t *testing.T) {
	ctx := context.Background()
	db := tu.FixtureDatabase(t).Pool(t)
	mux := http.NewServeMux()
	mux.Handle(operationsv1connect.NewOperationsJobServiceHandler(&OperationServer{db: db, logger: discard}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := operationsv1connect.NewOperationsJobServiceClient(http.DefaultClient, srv.URL)

	var id string
	if err := db.QueryRow(ctx, `INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id)
		VALUES ('testmod', 'testmod.wait', 'queued', 5, 't') RETURNING public_id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	cancel := func(id string) (*operationsv1.Operation, error) {
		res, err := client.CancelOperation(ctx, connect.NewRequest(&operationsv1.CancelOperationRequest{Id: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Operation, nil
	}

	op, err := cancel(id)
	if err != nil {
		t.Fatal(err)
	}
	if op.GetId() != id || op.GetState() != operationsv1.State_STATE_CANCELLED || !op.GetDone() || !op.GetCancelRequested() ||
		connect.Code(op.GetError().GetCode()) != connect.CodeCanceled || op.EndTime == nil {
		t.Errorf("cancelled: %+v", op)
	}
	if again, err := cancel(id); err != nil || again.GetState() != operationsv1.State_STATE_CANCELLED {
		t.Errorf("cancelling again: %+v, %v", again, err)
	}
	if _, err := cancel("0b5e1c4e-3f6a-4c1d-9a63-5d2f1b7c8e90"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown ID: %v; want NotFound", err)
	}
	if _, err := cancel("nope"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("bad ID: %v; want InvalidArgument", err)
	}
}

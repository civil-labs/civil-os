package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	publicoperationsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1/operationsv1connect"
	meshoperationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
)

func operationMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, operationsv1connect.OperationsServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("no OperationsService method %s", name)
	return nil
}

// CancelOperation goes to job-runner's OperationsJobService, with the
// traceparent; the reads go to the reader.
func TestOperationsRouting(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	want := map[string]string{
		"GetOperation":    "/civil.mesh.operations.v1.OperationsReadService/GetOperation",
		"ListOperations":  "/civil.mesh.operations.v1.OperationsReadService/ListOperations",
		"CancelOperation": "/civil.mesh.operations.v1.OperationsJobService/CancelOperation",
	}
	for name, procedure := range want {
		t.Run(name, func(t *testing.T) {
			md := operationMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != procedure {
				t.Fatalf("expected one %s call, got %+v", procedure, calls)
			}
			if name == "CancelOperation" && calls[0].header.Get("Traceparent") != tp {
				t.Errorf("traceparent = %q, want %q", calls[0].header.Get("Traceparent"), tp)
			}
		})
	}
}

// Without a job-runner host, CancelOperation is Unavailable and reaches no
// one; reads still work.
func TestOperationsWithoutJobRunner(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.JobRunnerHost = "" })
	md := operationMethod(t, "CancelOperation")
	req := dynamicpb.NewMessage(md.Input())
	fillValid(req, 3)
	_, err := g.call(t, md, req, nil)
	if code := connect.CodeOf(err); code != connect.CodeUnavailable {
		t.Errorf("CancelOperation: got %v (%v), want Unavailable", code, err)
	}
	if calls := g.mesh.reset(0); len(calls) != 0 {
		t.Errorf("mesh was called %d times", len(calls))
	}

	md = operationMethod(t, "GetOperation")
	req = dynamicpb.NewMessage(md.Input())
	fillValid(req, 3)
	if _, err := g.call(t, md, req, nil); err != nil {
		t.Errorf("GetOperation without job-runner: %v", err)
	}
}

// GetOperation and ListOperations accept Connect GET, so clients can poll
// cheaply; CancelOperation doesn't.
func TestOperationReadsOverGET(t *testing.T) {
	g := startGateway(t, nil)
	reads := 0
	for _, md := range methods(t, operationsv1connect.OperationsServiceName) {
		if !isRead(md) {
			if md.Name() != "CancelOperation" {
				t.Errorf("%s isn't marked NO_SIDE_EFFECTS", md.Name())
			}
			continue
		}
		reads++
		t.Run(string(md.Name()), func(t *testing.T) {
			rec := &methodRecorder{}
			procedure := fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
			client := connect.NewClient[dynamicpb.Message, dynamicpb.Message](&http.Client{Transport: rec}, g.url+procedure,
				connect.WithHTTPGet(),
				connect.WithIdempotency(connect.IdempotencyNoSideEffects),
				connect.WithResponseInitializer(func(_ connect.Spec, msg any) error {
					*msg.(*dynamicpb.Message) = *dynamicpb.NewMessage(md.Output())
					return nil
				}))
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			r := connect.NewRequest(req)
			r.Header().Set("Authorization", "Bearer "+g.token)
			g.mesh.reset(0)
			if _, err := client.CallUnary(context.Background(), r); err != nil {
				t.Fatalf("GET call: %v", err)
			}
			if calls := g.mesh.reset(0); len(calls) != 1 {
				t.Errorf("expected one mesh call, got %d", len(calls))
			}
			if len(rec.methods) != 1 || rec.methods[0] != http.MethodGet {
				t.Errorf("sent %v, want one GET", rec.methods)
			}
		})
	}
	if reads != 2 {
		t.Errorf("%d reads; want GetOperation and ListOperations", reads)
	}
}

// A response whose mesh type has a mapping is mapped; one with none is
// left out, not passed through. Errors pass through with their details.
func TestMapOperationResult(t *testing.T) {
	s := &OperationServer{logger: discardLogger()}
	mesh, err := anypb.New(wrapperspb.String("mesh"))
	if err != nil {
		t.Fatal(err)
	}

	got := s.mapOperation(&meshoperationsv1.Operation{
		Id: "op", State: meshoperationsv1.State_STATE_SUCCEEDED, Done: true,
		Result: &meshoperationsv1.Operation_Response{Response: mesh},
	})
	if got.Result != nil || got.GetState() != publicoperationsv1.State_STATE_SUCCEEDED || !got.GetDone() {
		t.Errorf("unmapped response: %+v; want no result, succeeded and done", got)
	}

	operationResponses[mesh.MessageName()] = func(a *anypb.Any) (*anypb.Any, error) {
		return anypb.New(wrapperspb.String("public"))
	}
	defer delete(operationResponses, mesh.MessageName())
	got = s.mapOperation(&meshoperationsv1.Operation{Result: &meshoperationsv1.Operation_Response{Response: mesh}})
	var out wrapperspb.StringValue
	if err := got.GetResponse().UnmarshalTo(&out); err != nil || out.GetValue() != "public" {
		t.Errorf("mapped response: %v, %v; want public", &out, err)
	}

	detail, err := anypb.New(wrapperspb.String("row 3"))
	if err != nil {
		t.Fatal(err)
	}
	got = s.mapOperation(&meshoperationsv1.Operation{Result: &meshoperationsv1.Operation_Error{
		Error: &status.Status{Code: int32(connect.CodeInvalidArgument), Message: "bad", Details: []*anypb.Any{detail}}}})
	if got.GetError().GetCode() != int32(connect.CodeInvalidArgument) || len(got.GetError().GetDetails()) != 1 {
		t.Errorf("error: %+v", got.GetError())
	}
}

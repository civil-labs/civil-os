package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	publicmodelingv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1/modelingv1connect"
	meshmodelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	meshoperationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	"github.com/civil-labs/civil-os/internal/testutil"
)

func modelingDatasetMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, modelingv1connect.ModelingDatasetsServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("no ModelingDatasetsService method %s", name)
	return nil
}

// Creating goes to job-runner, with the traceparent; the reads go to the
// reader.
func TestModelingDatasetsRouting(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	want := map[string]string{
		"CreateModelingDataset":          "/civil.mesh.modeling.v1.ModelingDatasetsJobService/CreateModelingDataset",
		"GetModelingDataset":             "/civil.mesh.modeling.v1.ModelingDatasetsReadService/GetModelingDataset",
		"ListModelingDatasets":           "/civil.mesh.modeling.v1.ModelingDatasetsReadService/ListModelingDatasets",
		"GetModelingDatasetDownloadUrls": "/civil.mesh.modeling.v1.ModelingDatasetsReadService/GetModelingDatasetDownloadUrls",
	}
	if got := len(methods(t, modelingv1connect.ModelingDatasetsServiceName)); got != len(want) {
		t.Errorf("%d RPCs; want %d", got, len(want))
	}
	for name, procedure := range want {
		t.Run(name, func(t *testing.T) {
			md := modelingDatasetMethod(t, name)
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
			if name == "CreateModelingDataset" && calls[0].header.Get("Traceparent") != tp {
				t.Errorf("traceparent = %q, want %q", calls[0].header.Get("Traceparent"), tp)
			}
		})
	}
}

// Without a job-runner host, creating is Unavailable and reaches no one;
// reads still work.
func TestModelingDatasetsWithoutJobRunner(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.JobRunnerHost = "" })
	for name, want := range map[string]connect.Code{"CreateModelingDataset": connect.CodeUnavailable, "GetModelingDataset": 0} {
		md := modelingDatasetMethod(t, name)
		req := dynamicpb.NewMessage(md.Input())
		fillValid(req, 3)
		g.mesh.reset(0)
		_, err := g.call(t, md, req, nil)
		calls := g.mesh.reset(0)
		if want == 0 {
			if err != nil || len(calls) != 1 {
				t.Errorf("%s: %v, %d mesh calls; want success and 1", name, err, len(calls))
			}
		} else if connect.CodeOf(err) != want || len(calls) != 0 {
			t.Errorf("%s: %v, %d mesh calls; want %v and none", name, err, len(calls), want)
		}
	}
}

// The three reads accept Connect GET; creating doesn't.
func TestModelingDatasetReadsOverGET(t *testing.T) {
	g := startGateway(t, nil)
	for _, md := range methods(t, modelingv1connect.ModelingDatasetsServiceName) {
		if md.Name() == "CreateModelingDataset" {
			if isRead(md) {
				t.Error("CreateModelingDataset is marked NO_SIDE_EFFECTS")
			}
			continue
		}
		t.Run(string(md.Name()), func(t *testing.T) {
			rec := &methodRecorder{}
			client := connect.NewClient[dynamicpb.Message, dynamicpb.Message](&http.Client{Transport: rec},
				g.url+fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name()),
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
			if _, err := client.CallUnary(context.Background(), r); err != nil {
				t.Fatalf("GET call: %v", err)
			}
			if len(rec.methods) != 1 || rec.methods[0] != http.MethodGet {
				t.Errorf("sent %v, want one GET", rec.methods)
			}
		})
	}
}

// Requests the public rules refuse never reach the mesh.
func TestModelingDatasetValidation(t *testing.T) {
	g := startGateway(t, nil)
	client := modelingv1connect.NewModelingDatasetsServiceClient(http.DefaultClient, g.url)
	id := testutil.FixtureID(testutil.ValuationPrefix, 1)
	since := timestamppb.New(testutil.HistoryChange)
	create := func(m *publicmodelingv1.CreateModelingDatasetRequest) error {
		req := connect.NewRequest(m)
		req.Header().Set("Authorization", "Bearer "+g.token)
		_, err := client.CreateModelingDataset(context.Background(), req)
		return err
	}
	urls := func(names ...publicmodelingv1.ModelingDatasetFileName) error {
		req := connect.NewRequest(&publicmodelingv1.GetModelingDatasetDownloadUrlsRequest{Id: id, Names: names})
		req.Header().Set("Authorization", "Bearer "+g.token)
		_, err := client.GetModelingDatasetDownloadUrls(context.Background(), req)
		return err
	}
	bad := "not-a-uuid"
	parcels := publicmodelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_PARCELS
	for name, call := range map[string]func() error{
		"no sales_since": func() error { return create(&publicmodelingv1.CreateModelingDatasetRequest{}) },
		"bad code": func() error {
			return create(&publicmodelingv1.CreateModelingDatasetRequest{SalesSince: since, TransferCodeIds: []string{id, bad}})
		},
		"bad valuation": func() error {
			return create(&publicmodelingv1.CreateModelingDatasetRequest{SalesSince: since, ValuationId: &bad})
		},
		"unspecified file": func() error { return urls(0) },
		"unknown file":     func() error { return urls(9999) },
		"file twice":       func() error { return urls(parcels, parcels) },
	} {
		t.Run(name, func(t *testing.T) {
			g.mesh.reset(0)
			if err := call(); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("got %v, want InvalidArgument", err)
			}
			if calls := g.mesh.reset(0); len(calls) != 0 {
				t.Error("the request reached the mesh")
			}
		})
	}
	// A repeated code is allowed: job-runner counts it once.
	if err := create(&publicmodelingv1.CreateModelingDatasetRequest{SalesSince: since, TransferCodeIds: []string{id, id}}); err != nil {
		t.Errorf("a repeated code: %v", err)
	}
}

// The mesh and public file names are the same enum, so mapping one to the
// other by number is right.
func TestModelingDatasetFileNamesMatch(t *testing.T) {
	if !maps.Equal(meshmodelingv1.ModelingDatasetFileName_name, publicmodelingv1.ModelingDatasetFileName_name) {
		t.Error("the mesh and public ModelingDatasetFileName values differ")
	}
}

// A finished dataset operation carries the public ModelingDataset, with every
// field of the mesh one.
func TestModelingDatasetOperationResponse(t *testing.T) {
	mesh := &meshmodelingv1.ModelingDataset{}
	fillValid(mesh.ProtoReflect(), 3)
	a, err := anypb.New(mesh)
	if err != nil {
		t.Fatal(err)
	}
	s := &OperationServer{logger: discardLogger()}
	got := s.mapOperation(&meshoperationsv1.Operation{Result: &meshoperationsv1.Operation_Response{Response: a}})
	var public publicmodelingv1.ModelingDataset
	if err := got.GetResponse().UnmarshalTo(&public); err != nil {
		t.Fatal(err)
	}
	if proto.Size(&public) == 0 || !reflect.DeepEqual(asJSON(t, &public), asJSON(t, mesh)) {
		t.Errorf("public %v\nmesh %v", asJSON(t, &public), asJSON(t, mesh))
	}
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"

	publicmodelingv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1/modelingv1connect"
	publicstoragev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
	meshmodelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	meshoperationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// modelingRunRoutes are where each ModelingRunsService RPC goes.
var modelingRunRoutes = map[string]string{
	"CreateModelingRunUploadUrls": "/civil.mesh.modeling.v1.ModelingRunsJobService/",
	"CreateModelingRun":           "/civil.mesh.modeling.v1.ModelingRunsJobService/",
	"GetModelingRun":              "/civil.mesh.modeling.v1.ModelingRunsReadService/",
	"ListModelingRuns":            "/civil.mesh.modeling.v1.ModelingRunsReadService/",
	"GetModelingRunDownloadUrls":  "/civil.mesh.modeling.v1.ModelingRunsReadService/",
}

// Uploading and registering go to job-runner, with the traceparent, and need
// it. The reads go to the reader, and work without job-runner. Only reads are
// marked as having no side effects.
func TestModelingRunsRouting(t *testing.T) {
	g := startGateway(t, nil)
	alone := startGateway(t, func(c *Config) { c.JobRunnerHost = "" })
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	mds := methods(t, modelingv1connect.ModelingRunsServiceName)
	if len(mds) != len(modelingRunRoutes) {
		t.Errorf("%d RPCs; want %d", len(mds), len(modelingRunRoutes))
	}
	for _, md := range mds {
		name := string(md.Name())
		t.Run(name, func(t *testing.T) {
			toJobs := strings.Contains(modelingRunRoutes[name], "JobService")
			if isRead(md) == toJobs {
				t.Errorf("marked NO_SIDE_EFFECTS: %v", isRead(md))
			}
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != modelingRunRoutes[name]+name {
				t.Fatalf("expected one %s call, got %+v", modelingRunRoutes[name]+name, calls)
			}
			if toJobs && calls[0].header.Get("Traceparent") != tp {
				t.Errorf("traceparent = %q, want %q", calls[0].header.Get("Traceparent"), tp)
			}

			alone.mesh.reset(0)
			_, err := alone.call(t, md, req, nil)
			reached := len(alone.mesh.reset(0))
			if toJobs && (connect.CodeOf(err) != connect.CodeUnavailable || reached != 0) {
				t.Errorf("without job-runner: %v, %d mesh calls; want Unavailable and none", err, reached)
			}
			if !toJobs && (err != nil || reached != 1) {
				t.Errorf("without job-runner: %v, %d mesh calls; want success and 1", err, reached)
			}
		})
	}
}

// Requests the public rules refuse never reach the mesh.
func TestModelingRunValidation(t *testing.T) {
	g := startGateway(t, nil)
	client := modelingv1connect.NewModelingRunsServiceClient(http.DefaultClient, g.url)
	ctx := context.Background()
	id, bad := testutil.FixtureID(testutil.ValuationPrefix, 1), "not-a-uuid"
	const sales = publicmodelingv1.ModelingRunFileName_MODELING_RUN_FILE_NAME_SALES
	file := func(n publicmodelingv1.ModelingRunFileName) *publicmodelingv1.ModelingRunUploadFile {
		return &publicmodelingv1.ModelingRunUploadFile{Name: n, File: &publicstoragev1.UploadRequestFields{
			SizeBytes: 1, ContentType: "application/json",
			Checksums: []*publicstoragev1.Checksum{{Algorithm: 1, Value: strings.Repeat("0", 64)}},
		}}
	}
	upload := func(files ...*publicmodelingv1.ModelingRunUploadFile) error {
		_, err := client.CreateModelingRunUploadUrls(ctx, withToken(g, &publicmodelingv1.CreateModelingRunUploadUrlsRequest{Files: files}))
		return err
	}
	create := func(ids ...string) error {
		_, err := client.CreateModelingRun(ctx, withToken(g, &publicmodelingv1.CreateModelingRunRequest{UploadIds: ids}))
		return err
	}
	list := func(m *publicmodelingv1.ListModelingRunsRequest) error {
		_, err := client.ListModelingRuns(ctx, withToken(g, m))
		return err
	}
	urls := func(names ...publicmodelingv1.ModelingRunFileName) error {
		_, err := client.GetModelingRunDownloadUrls(ctx, withToken(g, &publicmodelingv1.GetModelingRunDownloadUrlsRequest{Id: id, Names: names}))
		return err
	}
	for name, call := range map[string]func() error{
		"no files":         func() error { return upload() },
		"unspecified file": func() error { return upload(file(0)) },
		"unknown file":     func() error { return upload(file(9999)) },
		"file twice":       func() error { return upload(file(sales), file(sales)) },
		"nothing declared": func() error { return upload(&publicmodelingv1.ModelingRunUploadFile{Name: sales}) },
		"no uploads":       func() error { return create() },
		"bad upload":       func() error { return create(id, bad) },
		"upload twice":     func() error { return create(id, id) },
		"bad dataset":      func() error { return list(&publicmodelingv1.ListModelingRunsRequest{DatasetId: &bad}) },
		"unspecified kind": func() error {
			return list(&publicmodelingv1.ListModelingRunsRequest{ValueKind: new(publicmodelingv1.ModelingRunValueKind)})
		},
		"page too large":        func() error { n := int32(101); return list(&publicmodelingv1.ListModelingRunsRequest{First: &n}) },
		"unspecified download":  func() error { return urls(0) },
		"unknown download":      func() error { return urls(9999) },
		"the same one download": func() error { return urls(sales, sales) },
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
}

func withToken[T any](g *gateway, m *T) *connect.Request[T] {
	req := connect.NewRequest(m)
	req.Header().Set("Authorization", "Bearer "+g.token)
	return req
}

// The mesh and public enums have the same values, so mapping one to the other
// by number is right.
func TestModelingRunEnumsMatch(t *testing.T) {
	for name, pair := range map[string][2]map[int32]string{
		"ModelingRunFileName":  {meshmodelingv1.ModelingRunFileName_name, publicmodelingv1.ModelingRunFileName_name},
		"ModelingRunValueKind": {meshmodelingv1.ModelingRunValueKind_name, publicmodelingv1.ModelingRunValueKind_name},
		"ModelingLandMethod":   {meshmodelingv1.ModelingLandMethod_name, publicmodelingv1.ModelingLandMethod_name},
		"ModelingEnsemble":     {meshmodelingv1.ModelingEnsemble_name, publicmodelingv1.ModelingEnsemble_name},
	} {
		if !maps.Equal(pair[0], pair[1]) {
			t.Errorf("the mesh and public %s values differ", name)
		}
	}
}

// A finished run operation carries the public ModelingRun, with every field of
// the mesh one.
func TestModelingRunOperationResponse(t *testing.T) {
	mesh := &meshmodelingv1.ModelingRun{}
	fillValid(mesh.ProtoReflect(), 3)
	a, err := anypb.New(mesh)
	if err != nil {
		t.Fatal(err)
	}
	s := &OperationServer{logger: discardLogger()}
	got := s.mapOperation(&meshoperationsv1.Operation{Result: &meshoperationsv1.Operation_Response{Response: a}})
	var public publicmodelingv1.ModelingRun
	if err := got.GetResponse().UnmarshalTo(&public); err != nil {
		t.Fatal(err)
	}
	if proto.Size(&public) == 0 || !reflect.DeepEqual(asJSON(t, &public), asJSON(t, mesh)) {
		t.Errorf("public %v\nmesh %v", asJSON(t, &public), asJSON(t, mesh))
	}
}

// A run that breaks the rules fails with a BadRequest in the operation's error.
// Writing that as JSON needs the detail's type, which the gateway must link. So
// this test builds the detail by hand: importing its package would link it here.
func TestOperationErrorDetailsAsJSON(t *testing.T) {
	g := startGateway(t, nil)
	field := func(n protowire.Number, v []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), v)
	}
	violation := append(field(1, []byte("sales.fold")), field(2, []byte("is null"))...)
	detail := &anypb.Any{TypeUrl: "type.googleapis.com/google.rpc.BadRequest", Value: field(1, violation)}
	answer, err := proto.Marshal(&meshoperationsv1.GetOperationResponse{Operation: &meshoperationsv1.Operation{
		Id: testutil.ParcelID(1), Done: true,
		Result: &meshoperationsv1.Operation_Error{Error: &statuspb.Status{Code: 3, Message: "no", Details: []*anypb.Any{detail}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(answer, g.mesh.resps["/civil.mesh.operations.v1.OperationsReadService/GetOperation"]); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, g.url+"/civil.public.operations.v1.OperationsService/GetOperation",
		strings.NewReader(`{"id":"`+testutil.ParcelID(1)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Operation struct {
			Error struct {
				Details []struct {
					FieldViolations []struct{ Field, Description string }
				}
			}
		}
	}
	if err := json.Unmarshal(data, &got); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d, %s", res.StatusCode, data)
	}
	if d := got.Operation.Error.Details; len(d) != 1 || len(d[0].FieldViolations) != 1 || d[0].FieldViolations[0].Field != "sales.fold" {
		t.Errorf("error details: %s", data)
	}
}

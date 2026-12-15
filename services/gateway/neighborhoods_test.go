package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	publicneighborhoodsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1/neighborhoodsv1connect"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// neighborhoodWrites are the NeighborhoodsService RPCs served by the
// database writer (docs/neighborhood-writes/spec.md).
var neighborhoodWrites = []string{
	"CreateNeighborhood", "CorrectNeighborhood", "DeleteNeighborhood",
	"CreateNeighborhoodDefinition", "CorrectNeighborhoodDefinition", "DeleteNeighborhoodDefinition",
}

func neighborhoodsClient(g *gateway) neighborhoodsv1connect.NeighborhoodsServiceClient {
	return neighborhoodsv1connect.NewNeighborhoodsServiceClient(http.DefaultClient, g.url,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+g.token)
				return next(ctx, req)
			}
		})))
}

func neighborhoodMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, neighborhoodsv1connect.NeighborhoodsServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("NeighborhoodsService.%s not found", name)
	return nil
}

func isRead(md protoreflect.MethodDescriptor) bool {
	opts, ok := md.Options().(*descriptorpb.MethodOptions)
	return ok && opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}

// Every NeighborhoodsService RPC that isn't a read is in neighborhoodWrites.
func TestNeighborhoodWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, neighborhoodsv1connect.NeighborhoodsServiceName) {
		if !isRead(md) {
			writes = append(writes, string(md.Name()))
		}
	}
	if !slices.Equal(writes, neighborhoodWrites) {
		t.Errorf("NeighborhoodsService writes = %v, neighborhoodWrites = %v", writes, neighborhoodWrites)
	}
}

func TestNeighborhoodWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range neighborhoodWrites {
		t.Run(name, func(t *testing.T) {
			md := neighborhoodMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.neighborhoods.v1.NeighborhoodsWriteService/"+name {
				t.Fatalf("expected one NeighborhoodsWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestNeighborhoodWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range neighborhoodWrites {
		t.Run(name, func(t *testing.T) {
			md := neighborhoodMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			_, err := g.call(t, md, req, nil)
			if code := connect.CodeOf(err); code != connect.CodeUnavailable {
				t.Errorf("got %v (%v), want Unavailable", code, err)
			}
			if calls := g.mesh.reset(0); len(calls) != 0 {
				t.Errorf("mesh was called %d times", len(calls))
			}
		})
	}
	// The reads still work without a writer.
	md := neighborhoodMethod(t, "GetNeighborhoods")
	if _, err := g.call(t, md, dynamicpb.NewMessage(md.Input()), nil); err != nil {
		t.Errorf("GetNeighborhoods without a writer: %v", err)
	}
}

// TestNeighborhoodWriteValidation checks the protovalidate rules on the
// writes (docs/neighborhood-writes/spec.md, Validation): each invalid
// request is InvalidArgument and never reaches the mesh, and the limits
// themselves pass.
func TestNeighborhoodWriteValidation(t *testing.T) {
	g := startGateway(t, nil)
	c := neighborhoodsClient(g)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	defID := testutil.NeighborhoodDefinitionID(1)
	id := testutil.NeighborhoodID(1)
	mask := &fieldmaskpb.FieldMask{Paths: []string{"name"}}
	name := func(n string) *publicneighborhoodsv1.NeighborhoodFields {
		return &publicneighborhoodsv1.NeighborhoodFields{Name: &n}
	}
	defName := func(n string) *publicneighborhoodsv1.NeighborhoodDefinitionFields {
		return &publicneighborhoodsv1.NeighborhoodDefinitionFields{Name: &n}
	}

	check := func(what string, err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v, want InvalidArgument", what, err)
		}
		if calls := g.mesh.reset(0); len(calls) != 0 {
			t.Errorf("%s: invalid request reached the mesh", what)
		}
	}
	for what, req := range map[string]*publicneighborhoodsv1.CreateNeighborhoodRequest{
		"no fields":                {NeighborhoodDefinitionId: defID},
		"no definition":            {Fields: name("East")},
		"non-UUID definition":      {NeighborhoodDefinitionId: "wards", Fields: name("East")},
		"empty name":               {NeighborhoodDefinitionId: defID, Fields: name("")},
		"201-character name":       {NeighborhoodDefinitionId: defID, Fields: name(strings.Repeat("a", 201))},
		"1001-character legacy_id": {NeighborhoodDefinitionId: defID, Fields: name("East"), LegacyId: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CreateNeighborhood(ctx, connect.NewRequest(req))
		check("create, "+what, err)
	}
	for what, req := range map[string]*publicneighborhoodsv1.CorrectNeighborhoodRequest{
		"non-UUID id": {NeighborhoodId: "north", UpdateMask: mask},
		"no mask":     {NeighborhoodId: id},
		"long etag":   {NeighborhoodId: id, UpdateMask: mask, Etag: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CorrectNeighborhood(ctx, connect.NewRequest(req))
		check("correct, "+what, err)
	}
	g.mesh.reset(0)
	_, err := c.DeleteNeighborhood(ctx, connect.NewRequest(&publicneighborhoodsv1.DeleteNeighborhoodRequest{NeighborhoodId: "nope"}))
	check("delete, non-UUID id", err)

	for what, req := range map[string]*publicneighborhoodsv1.CreateNeighborhoodDefinitionRequest{
		"no fields":          {},
		"201-character name": {Fields: defName(strings.Repeat("a", 201))},
	} {
		g.mesh.reset(0)
		_, err := c.CreateNeighborhoodDefinition(ctx, connect.NewRequest(req))
		check("create definition, "+what, err)
	}
	for what, req := range map[string]*publicneighborhoodsv1.CorrectNeighborhoodDefinitionRequest{
		"non-UUID id": {NeighborhoodDefinitionId: "wards", UpdateMask: mask},
		"no mask":     {NeighborhoodDefinitionId: defID},
	} {
		g.mesh.reset(0)
		_, err := c.CorrectNeighborhoodDefinition(ctx, connect.NewRequest(req))
		check("correct definition, "+what, err)
	}
	g.mesh.reset(0)
	_, err = c.DeleteNeighborhoodDefinition(ctx, connect.NewRequest(&publicneighborhoodsv1.DeleteNeighborhoodDefinitionRequest{NeighborhoodDefinitionId: "nope"}))
	check("delete definition, non-UUID id", err)

	// The limits themselves are allowed.
	g.mesh.reset(0)
	if _, err := c.CreateNeighborhood(ctx, connect.NewRequest(&publicneighborhoodsv1.CreateNeighborhoodRequest{
		NeighborhoodDefinitionId: defID,
		Fields:                   name(strings.Repeat("é", 200)),
		LegacyId:                 str(strings.Repeat("a", 1000)),
	})); err != nil {
		t.Errorf("create at the limits: %v", err)
	}
	if calls := g.mesh.reset(0); len(calls) != 1 {
		t.Errorf("create at the limits: %d mesh calls, want 1", len(calls))
	}
}

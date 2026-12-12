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

	publicaffordancesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1/affordancesv1connect"
	meshaffordancesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// affordanceWrites are the AffordancesService RPCs served by the database
// writer (docs/archive/affordance-type-writes/spec.md).
var affordanceWrites = []string{"CreateAffordanceType", "CorrectAffordanceType", "DeleteAffordanceType"}

func affordancesClient(g *gateway) affordancesv1connect.AffordancesServiceClient {
	return affordancesv1connect.NewAffordancesServiceClient(http.DefaultClient, g.url,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+g.token)
				return next(ctx, req)
			}
		})))
}

func affordanceMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, affordancesv1connect.AffordancesServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("AffordancesService.%s not found", name)
	return nil
}

func TestMapAffordanceTypes(t *testing.T) {
	checkMapMapper(t, mapAffordanceTypes, func() *meshaffordancesv1.AffordanceType { return &meshaffordancesv1.AffordanceType{} })
}

// Every AffordancesService RPC that isn't a read is in affordanceWrites.
func TestAffordanceWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, affordancesv1connect.AffordancesServiceName) {
		if opts, ok := md.Options().(*descriptorpb.MethodOptions); !ok || opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			writes = append(writes, string(md.Name()))
		}
	}
	if !slices.Equal(writes, affordanceWrites) {
		t.Errorf("AffordancesService writes = %v, affordanceWrites = %v", writes, affordanceWrites)
	}
}

func TestAffordanceWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range affordanceWrites {
		t.Run(name, func(t *testing.T) {
			md := affordanceMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.affordances.v1.AffordancesWriteService/"+name {
				t.Fatalf("expected one AffordancesWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestAffordanceWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range affordanceWrites {
		t.Run(name, func(t *testing.T) {
			md := affordanceMethod(t, name)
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
	// The read still works without a writer.
	md := affordanceMethod(t, "GetAffordanceTypes")
	if _, err := g.call(t, md, dynamicpb.NewMessage(md.Input()), nil); err != nil {
		t.Errorf("GetAffordanceTypes without a writer: %v", err)
	}
}

// TestAffordanceTypeWriteValidation checks the protovalidate rules on the
// affordance type writes (docs/archive/affordance-type-writes/spec.md, Messages):
// each invalid request is InvalidArgument and never reaches the mesh, and
// the limits themselves pass.
func TestAffordanceTypeWriteValidation(t *testing.T) {
	g := startGateway(t, nil)
	c := affordancesClient(g)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	yes := true
	id := testutil.FixtureID(testutil.AffordanceTypePrefix, 1)
	mask := &fieldmaskpb.FieldMask{Paths: []string{"name"}}
	fields := func(name, code, description *string) *publicaffordancesv1.AffordanceTypeFields {
		return &publicaffordancesv1.AffordanceTypeFields{Name: name, Code: code, Description: description}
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
	for what, req := range map[string]*publicaffordancesv1.CreateAffordanceTypeRequest{
		"no fields":                  {},
		"empty name":                 {Fields: fields(str(""), nil, nil)},
		"201-character name":         {Fields: fields(str(strings.Repeat("a", 201)), nil, nil)},
		"empty code":                 {Fields: fields(str("Variance"), str(""), nil)},
		"51-character code":          {Fields: fields(str("Variance"), str(strings.Repeat("a", 51)), nil)},
		"2001-character description": {Fields: fields(str("Variance"), nil, str(strings.Repeat("a", 2001)))},
		"1001-character legacy_id":   {Fields: fields(str("Variance"), nil, nil), LegacyId: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CreateAffordanceType(ctx, connect.NewRequest(req))
		check("create, "+what, err)
	}
	for what, req := range map[string]*publicaffordancesv1.CorrectAffordanceTypeRequest{
		"non-UUID id": {AffordanceTypeId: "BASE", UpdateMask: mask},
		"no mask":     {AffordanceTypeId: id},
		"long etag":   {AffordanceTypeId: id, UpdateMask: mask, Etag: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CorrectAffordanceType(ctx, connect.NewRequest(req))
		check("correct, "+what, err)
	}
	g.mesh.reset(0)
	_, err := c.DeleteAffordanceType(ctx, connect.NewRequest(&publicaffordancesv1.DeleteAffordanceTypeRequest{AffordanceTypeId: "nope"}))
	check("delete, non-UUID id", err)

	// The limits themselves are allowed, and requires_zoning reaches the mesh.
	g.mesh.reset(0)
	f := fields(str(strings.Repeat("é", 200)), str(strings.Repeat("a", 50)), str(strings.Repeat("a", 2000)))
	f.RequiresZoning = &yes
	if _, err := c.CreateAffordanceType(ctx, connect.NewRequest(&publicaffordancesv1.CreateAffordanceTypeRequest{
		Fields:   f,
		LegacyId: str(strings.Repeat("a", 1000)),
	})); err != nil {
		t.Errorf("create at the limits: %v", err)
	}
	if calls := g.mesh.reset(0); len(calls) != 1 {
		t.Errorf("create at the limits: %d mesh calls, want 1", len(calls))
	}
	if _, err := c.CorrectAffordanceType(ctx, connect.NewRequest(&publicaffordancesv1.CorrectAffordanceTypeRequest{
		AffordanceTypeId: id, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"code"}},
	})); err != nil {
		t.Errorf("correct, clearing code: %v", err)
	}
}

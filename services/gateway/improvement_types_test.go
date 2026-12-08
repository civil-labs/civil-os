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

	publicimprovementsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/improvements/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/improvements/v1/improvementsv1connect"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// improvementWrites are the ImprovementsService RPCs served by the database
// writer (docs/archive/improvement-type-writes/spec.md).
var improvementWrites = []string{"CreateImprovementType", "CorrectImprovementType", "DeleteImprovementType"}

func improvementMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, improvementsv1connect.ImprovementsServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("ImprovementsService.%s not found", name)
	return nil
}

// Every ImprovementsService RPC that isn't a read is in improvementWrites.
func TestImprovementWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, improvementsv1connect.ImprovementsServiceName) {
		if opts, ok := md.Options().(*descriptorpb.MethodOptions); !ok || opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			writes = append(writes, string(md.Name()))
		}
	}
	if !slices.Equal(writes, improvementWrites) {
		t.Errorf("ImprovementsService writes = %v, improvementWrites = %v", writes, improvementWrites)
	}
}

func TestImprovementWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range improvementWrites {
		t.Run(name, func(t *testing.T) {
			md := improvementMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.improvements.v1.ImprovementsWriteService/"+name {
				t.Fatalf("expected one ImprovementsWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestImprovementWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range improvementWrites {
		t.Run(name, func(t *testing.T) {
			md := improvementMethod(t, name)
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
}

// TestImprovementTypeWriteValidation checks the protovalidate rules on the
// improvement type writes (docs/archive/improvement-type-writes/spec.md, Messages):
// each invalid request is InvalidArgument and never reaches the mesh, and
// the limits themselves pass.
func TestImprovementTypeWriteValidation(t *testing.T) {
	g := startGateway(t, nil)
	c := improvementsClient(g)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	id := testutil.FixtureID(testutil.ImprovementTypePrefix, 1)
	mask := &fieldmaskpb.FieldMask{Paths: []string{"name"}}
	fields := func(name, code, description *string) *publicimprovementsv1.ImprovementTypeFields {
		return &publicimprovementsv1.ImprovementTypeFields{Name: name, Code: code, Description: description}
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
	for what, req := range map[string]*publicimprovementsv1.CreateImprovementTypeRequest{
		"no fields":                  {},
		"empty name":                 {Fields: fields(str(""), nil, nil)},
		"201-character name":         {Fields: fields(str(strings.Repeat("a", 201)), nil, nil)},
		"empty code":                 {Fields: fields(str("Barn"), str(""), nil)},
		"51-character code":          {Fields: fields(str("Barn"), str(strings.Repeat("a", 51)), nil)},
		"2001-character description": {Fields: fields(str("Barn"), nil, str(strings.Repeat("a", 2001)))},
		"1001-character legacy_id":   {Fields: fields(str("Barn"), nil, nil), LegacyId: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CreateImprovementType(ctx, connect.NewRequest(req))
		check("create, "+what, err)
	}
	for what, req := range map[string]*publicimprovementsv1.CorrectImprovementTypeRequest{
		"non-UUID id": {ImprovementTypeId: "SFD", UpdateMask: mask},
		"no mask":     {ImprovementTypeId: id},
		"long etag":   {ImprovementTypeId: id, UpdateMask: mask, Etag: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CorrectImprovementType(ctx, connect.NewRequest(req))
		check("correct, "+what, err)
	}
	g.mesh.reset(0)
	_, err := c.DeleteImprovementType(ctx, connect.NewRequest(&publicimprovementsv1.DeleteImprovementTypeRequest{ImprovementTypeId: "nope"}))
	check("delete, non-UUID id", err)

	// The limits themselves are allowed.
	if _, err := c.CreateImprovementType(ctx, connect.NewRequest(&publicimprovementsv1.CreateImprovementTypeRequest{
		Fields:   fields(str(strings.Repeat("é", 200)), str(strings.Repeat("a", 50)), str(strings.Repeat("a", 2000))),
		LegacyId: str(strings.Repeat("a", 1000)),
	})); err != nil {
		t.Errorf("create at the limits: %v", err)
	}
	if _, err := c.CorrectImprovementType(ctx, connect.NewRequest(&publicimprovementsv1.CorrectImprovementTypeRequest{
		ImprovementTypeId: id, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"code"}},
	})); err != nil {
		t.Errorf("correct, clearing code: %v", err)
	}
}

package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	publicpartiesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1/partiesv1connect"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// partyWrites are the PartiesService RPCs served by the database writer
// (docs/archive/party-writes/spec.md).
var partyWrites = []string{"CreateParty", "CorrectParty", "ChangeParty", "RetireParty", "VoidParty", "MovePartyBoundary", "RemovePartyBoundary"}

func partiesClient(g *gateway) partiesv1connect.PartiesServiceClient {
	return partiesv1connect.NewPartiesServiceClient(http.DefaultClient, g.url,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+g.token)
				return next(ctx, req)
			}
		})))
}

func partyMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, partiesv1connect.PartiesServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("PartiesService.%s not found", name)
	return nil
}

func TestMapPartyFields(t *testing.T) {
	checkFullMapping(t, &publicpartiesv1.PartyFields{}, mapPartyFields)
}

// Every PartiesService RPC that isn't a read is in partyWrites.
func TestPartyWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, partiesv1connect.PartiesServiceName) {
		if opts, ok := md.Options().(*descriptorpb.MethodOptions); !ok || opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			writes = append(writes, string(md.Name()))
		}
	}
	if !slices.Equal(writes, partyWrites) {
		t.Errorf("PartiesService writes = %v, partyWrites = %v", writes, partyWrites)
	}
}

func TestPartyWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range partyWrites {
		t.Run(name, func(t *testing.T) {
			md := partyMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.parties.v1.PartiesWriteService/"+name {
				t.Fatalf("expected one PartiesWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestPartyWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range partyWrites {
		t.Run(name, func(t *testing.T) {
			md := partyMethod(t, name)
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
	md := partyMethod(t, "GetPartiesById")
	req := dynamicpb.NewMessage(md.Input())
	fillValid(req, 3)
	if _, err := g.call(t, md, req, nil); err != nil {
		t.Errorf("GetPartiesById without a writer: %v", err)
	}
}

// TestPartyWriteValidation checks the protovalidate rules on the party
// writes (docs/archive/party-writes/spec.md, Validation): each invalid request is
// InvalidArgument and never reaches the mesh, and the limits themselves
// pass.
func TestPartyWriteValidation(t *testing.T) {
	g := startGateway(t, nil)
	c := partiesClient(g)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	id := testutil.PartyID(1)
	from := timestamppb.New(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	mask := &fieldmaskpb.FieldMask{Paths: []string{"name"}}
	name := func(n string) *publicpartiesv1.PartyFields { return &publicpartiesv1.PartyFields{Name: str(n)} }

	check := func(what string, err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v, want InvalidArgument", what, err)
		}
		if calls := g.mesh.reset(0); len(calls) != 0 {
			t.Errorf("%s: invalid request reached the mesh", what)
		}
	}
	for what, req := range map[string]*publicpartiesv1.CreatePartyRequest{
		"no effective_from":        {Fields: name("Fixture Owner 99")},
		"empty name":               {Fields: name(""), EffectiveFrom: from},
		"501-character name":       {Fields: name(strings.Repeat("a", 501)), EffectiveFrom: from},
		"non-UUID address":         {Fields: &publicpartiesv1.PartyFields{Name: str("Fixture Owner 99"), MailingAddressId: str("nope")}, EffectiveFrom: from},
		"1001-character legacy_id": {Fields: name("Fixture Owner 99"), EffectiveFrom: from, LegacyId: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CreateParty(ctx, connect.NewRequest(req))
		check("create, "+what, err)
	}
	for what, req := range map[string]*publicpartiesv1.CorrectPartyRequest{
		"non-UUID id": {PartyId: "nope", UpdateMask: mask},
		"no mask":     {PartyId: id},
		"long etag":   {PartyId: id, UpdateMask: mask, Etag: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CorrectParty(ctx, connect.NewRequest(req))
		check("correct, "+what, err)
	}
	for what, req := range map[string]*publicpartiesv1.ChangePartyRequest{
		"no effective_from": {PartyId: id, UpdateMask: mask},
		"no mask":           {PartyId: id, EffectiveFrom: from},
		"non-UUID id":       {PartyId: "nope", UpdateMask: mask, EffectiveFrom: from},
	} {
		g.mesh.reset(0)
		_, err := c.ChangeParty(ctx, connect.NewRequest(req))
		check("change, "+what, err)
	}

	g.mesh.reset(0)
	_, err := c.RetireParty(ctx, connect.NewRequest(&publicpartiesv1.RetirePartyRequest{PartyId: id}))
	check("retire, no effective_to", err)
	_, err = c.VoidParty(ctx, connect.NewRequest(&publicpartiesv1.VoidPartyRequest{PartyId: "nope"}))
	check("void, non-UUID id", err)
	_, err = c.MovePartyBoundary(ctx, connect.NewRequest(&publicpartiesv1.MovePartyBoundaryRequest{PartyId: id, Boundary: from}))
	check("move, no move_to", err)
	_, err = c.RemovePartyBoundary(ctx, connect.NewRequest(&publicpartiesv1.RemovePartyBoundaryRequest{PartyId: id, Boundary: from, Keep: 99}))
	check("remove, undefined keep", err)

	// The limits themselves are allowed: 500 characters, not bytes.
	g.mesh.reset(0)
	if _, err := c.CreateParty(ctx, connect.NewRequest(&publicpartiesv1.CreatePartyRequest{
		Fields:        &publicpartiesv1.PartyFields{Name: str(strings.Repeat("é", 500)), MailingAddressId: str(testutil.AddressID(21))},
		EffectiveFrom: from,
		LegacyId:      str(strings.Repeat("a", 1000)),
	})); err != nil {
		t.Errorf("create at the limits: %v", err)
	}
	if calls := g.mesh.reset(0); len(calls) != 1 {
		t.Errorf("create at the limits: %d mesh calls, want 1", len(calls))
	}
	// Clearing the address passes validation.
	if _, err := c.CorrectParty(ctx, connect.NewRequest(&publicpartiesv1.CorrectPartyRequest{
		PartyId: id, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"mailing_address_id"}},
	})); err != nil {
		t.Errorf("correct, clearing the address: %v", err)
	}
}

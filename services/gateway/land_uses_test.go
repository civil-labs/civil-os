package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	publiclandusesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1/landusesv1connect"
	"github.com/civil-labs/civil-os/internal/testutil"
)

func landUsesClient(g *gateway) landusesv1connect.LandUsesServiceClient {
	return landusesv1connect.NewLandUsesServiceClient(http.DefaultClient, g.url,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+g.token)
				return next(ctx, req)
			}
		})))
}

// TestLandUseWriteValidation checks the protovalidate rules on the land use
// writes (docs/archive/land-use-writes/spec.md, Messages): each invalid request is
// InvalidArgument and never reaches the mesh, and the limits themselves pass.
func TestLandUseWriteValidation(t *testing.T) {
	g := startGateway(t, nil)
	c := landUsesClient(g)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	id := testutil.FixtureID(testutil.LandUsePrefix, 1)
	typeID := testutil.FixtureID(testutil.LandUseTypePrefix, 1)
	mask := &fieldmaskpb.FieldMask{Paths: []string{"name"}}

	for name, req := range map[string]*publiclandusesv1.CreateLandUseRequest{
		"no fields":                  {},
		"empty name":                 {Fields: &publiclandusesv1.LandUseFields{Name: str("")}},
		"201-character name":         {Fields: &publiclandusesv1.LandUseFields{Name: str(strings.Repeat("a", 201))}},
		"51-character code":          {Fields: &publiclandusesv1.LandUseFields{Name: str("A"), Code: str(strings.Repeat("a", 51))}},
		"empty code":                 {Fields: &publiclandusesv1.LandUseFields{Name: str("A"), Code: str("")}},
		"2001-character description": {Fields: &publiclandusesv1.LandUseFields{Name: str("A"), Description: str(strings.Repeat("a", 2001))}},
		"non-UUID type":              {Fields: &publiclandusesv1.LandUseFields{Name: str("A"), LandUseTypeId: str("residential")}},
		"1001-character legacy_id":   {Fields: &publiclandusesv1.LandUseFields{Name: str("A")}, LegacyId: str(strings.Repeat("a", 1001))},
	} {
		g.mesh.reset(0)
		_, err := c.CreateLandUse(ctx, connect.NewRequest(req))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("create, %s: got %v, want InvalidArgument", name, err)
		}
		if calls := g.mesh.reset(0); len(calls) != 0 {
			t.Errorf("create, %s: invalid request reached the mesh", name)
		}
	}

	for name, req := range map[string]*publiclandusesv1.CorrectLandUseTypeRequest{
		"non-UUID id":       {LandUseTypeId: "res", UpdateMask: mask},
		"no mask":           {LandUseTypeId: typeID},
		"long etag":         {LandUseTypeId: typeID, UpdateMask: mask, Etag: str(strings.Repeat("a", 1001))},
		"51-character code": {LandUseTypeId: typeID, UpdateMask: mask, Fields: &publiclandusesv1.LandUseTypeFields{Code: str(strings.Repeat("a", 51))}},
	} {
		g.mesh.reset(0)
		_, err := c.CorrectLandUseType(ctx, connect.NewRequest(req))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("correct type, %s: got %v, want InvalidArgument", name, err)
		}
		if calls := g.mesh.reset(0); len(calls) != 0 {
			t.Errorf("correct type, %s: invalid request reached the mesh", name)
		}
	}

	g.mesh.reset(0)
	if _, err := c.DeleteLandUse(ctx, connect.NewRequest(&publiclandusesv1.DeleteLandUseRequest{LandUseId: "nope"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("delete, non-UUID id: got %v, want InvalidArgument", err)
	}

	// The limits themselves are allowed.
	g.mesh.reset(0)
	if _, err := c.CreateLandUse(ctx, connect.NewRequest(&publiclandusesv1.CreateLandUseRequest{
		Fields: &publiclandusesv1.LandUseFields{
			Name:          str(strings.Repeat("é", 200)),
			Code:          str(strings.Repeat("a", 50)),
			Description:   str(strings.Repeat("a", 2000)),
			LandUseTypeId: str(typeID),
		},
		LegacyId: str(strings.Repeat("a", 1000)),
	})); err != nil {
		t.Errorf("create at the limits: %v", err)
	}
	if _, err := c.CorrectLandUse(ctx, connect.NewRequest(&publiclandusesv1.CorrectLandUseRequest{
		LandUseId: id, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"code"}},
	})); err != nil {
		t.Errorf("correct, clearing code: %v", err)
	}
}

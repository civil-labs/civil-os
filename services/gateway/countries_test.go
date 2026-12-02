package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	publicaddressesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1/addressesv1connect"
	"github.com/civil-labs/civil-os/internal/testutil"
)

func addressesClient(g *gateway) addressesv1connect.AddressesServiceClient {
	return addressesv1connect.NewAddressesServiceClient(http.DefaultClient, g.url,
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+g.token)
				return next(ctx, req)
			}
		})))
}

// TestCountryReadValidation checks the protovalidate rules on the country
// reads (docs/archive/countries-and-administrative-areas/spec.md, "Errors"): each
// invalid request is InvalidArgument and never reaches the mesh.
func TestCountryReadValidation(t *testing.T) {
	g := startGateway(t, nil)
	c := addressesClient(g)
	ctx := context.Background()

	check := func(name string, err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v, want InvalidArgument", name, err)
		}
		if calls := g.mesh.reset(0); len(calls) != 0 {
			t.Errorf("%s: invalid request reached the mesh", name)
		}
	}

	for name, req := range map[string]*publicaddressesv1.GetAdministrativeAreasRequest{
		"no country_id":       {},
		"non-UUID country_id": {CountryId: "not-a-uuid"},
	} {
		g.mesh.reset(0)
		_, err := c.GetAdministrativeAreas(ctx, connect.NewRequest(req))
		check("areas, "+name, err)
	}

	tooMany := make([]string, 101)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("Name %d", i)
	}
	for name, names := range map[string][]string{
		"no names":           nil,
		"101 names":          tooMany,
		"empty name":         {""},
		"201-character name": {strings.Repeat("a", 201)},
		"duplicate name":     {"Testland", "Testland"},
	} {
		g.mesh.reset(0)
		_, err := c.GetCountriesByName(ctx, connect.NewRequest(&publicaddressesv1.GetCountriesByNameRequest{Names: names}))
		check("by name, "+name, err)
	}

	// The limits themselves are allowed.
	limit := make([]string, 100)
	for i := range limit {
		limit[i] = fmt.Sprintf("%d %s", i, strings.Repeat("a", 196))
	}
	g.mesh.reset(0)
	if _, err := c.GetCountriesByName(ctx, connect.NewRequest(&publicaddressesv1.GetCountriesByNameRequest{Names: limit})); err != nil {
		t.Errorf("100 names of 200 characters: %v", err)
	}
	if _, err := c.GetAdministrativeAreas(ctx, connect.NewRequest(&publicaddressesv1.GetAdministrativeAreasRequest{
		CountryId: testutil.FixtureID(testutil.CountryPrefix, 1),
	})); err != nil {
		t.Errorf("a valid country_id: %v", err)
	}
}

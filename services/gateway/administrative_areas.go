package main

import (
	"context"

	"connectrpc.com/connect"

	publicaddressesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1"
	meshaddressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
)

// Administrative area writes (docs/archive/administrative-area-writes/spec.md),
// forwarded to the database writer like the country writes.

func mapAdministrativeAreaFields(f *publicaddressesv1.AdministrativeAreaFields) *meshaddressesv1.AdministrativeAreaFields {
	if f == nil {
		return nil
	}
	return &meshaddressesv1.AdministrativeAreaFields{Code: f.Code, Name: f.Name, CountryId: f.CountryId}
}

func (s *AddressServer) CreateAdministrativeArea(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.CreateAdministrativeAreaRequest],
) (*connect.Response[publicaddressesv1.CreateAdministrativeAreaResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateAdministrativeArea", req, &meshaddressesv1.CreateAdministrativeAreaRequest{
		Fields: mapAdministrativeAreaFields(req.Msg.Fields),
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.CreateAdministrativeAreaRequest]) (*connect.Response[meshaddressesv1.CreateAdministrativeAreaResponse], error) {
		return s.dbWriterClient.CreateAdministrativeArea(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.CreateAdministrativeAreaResponse{
		AdministrativeArea: mapAdministrativeArea(res.GetAdministrativeArea()),
	}), nil
}

func (s *AddressServer) CorrectAdministrativeArea(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.CorrectAdministrativeAreaRequest],
) (*connect.Response[publicaddressesv1.CorrectAdministrativeAreaResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectAdministrativeArea", req, &meshaddressesv1.CorrectAdministrativeAreaRequest{
		AdministrativeAreaId: m.AdministrativeAreaId,
		Fields:               mapAdministrativeAreaFields(m.Fields),
		UpdateMask:           m.UpdateMask,
		Etag:                 m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.CorrectAdministrativeAreaRequest]) (*connect.Response[meshaddressesv1.CorrectAdministrativeAreaResponse], error) {
		return s.dbWriterClient.CorrectAdministrativeArea(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.CorrectAdministrativeAreaResponse{
		AdministrativeArea: mapAdministrativeArea(res.GetAdministrativeArea()),
	}), nil
}

func (s *AddressServer) DeleteAdministrativeArea(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.DeleteAdministrativeAreaRequest],
) (*connect.Response[publicaddressesv1.DeleteAdministrativeAreaResponse], error) {
	if _, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteAdministrativeArea", req, &meshaddressesv1.DeleteAdministrativeAreaRequest{
		AdministrativeAreaId: req.Msg.AdministrativeAreaId,
		Etag:                 req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.DeleteAdministrativeAreaRequest]) (*connect.Response[meshaddressesv1.DeleteAdministrativeAreaResponse], error) {
		return s.dbWriterClient.DeleteAdministrativeArea(ctx, r)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.DeleteAdministrativeAreaResponse{}), nil
}

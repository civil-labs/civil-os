package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"

	publicaddressesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1"
	meshaddressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
)

// Country and administrative area reads
// (docs/archive/countries-and-administrative-areas/spec.md, "Read APIs"). The public
// messages' protovalidate rules check the requests; the reader serves them.

func (s *AddressServer) GetCountries(
	ctx context.Context,
	_ *connect.Request[publicaddressesv1.GetCountriesRequest],
) (*connect.Response[publicaddressesv1.GetCountriesResponse], error) {
	meshRes, err := s.dbReaderClient.GetCountries(ctx, connect.NewRequest(&meshaddressesv1.GetCountriesRequest{}))
	if err != nil {
		s.logger.Error("upstream GetCountries request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicaddressesv1.GetCountriesResponse{
		Countries: mapCountries(meshRes.Msg.GetCountries()),
	}), nil
}

func (s *AddressServer) GetAdministrativeAreas(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.GetAdministrativeAreasRequest],
) (*connect.Response[publicaddressesv1.GetAdministrativeAreasResponse], error) {
	meshRes, err := s.dbReaderClient.GetAdministrativeAreas(ctx, connect.NewRequest(&meshaddressesv1.GetAdministrativeAreasRequest{
		CountryId: req.Msg.GetCountryId(),
	}))
	if err != nil {
		s.logger.Error("upstream GetAdministrativeAreas request failed", slog.Any("error", err))
		return nil, err
	}
	areas := make(map[string]*publicaddressesv1.AdministrativeArea, len(meshRes.Msg.GetAdministrativeAreas()))
	for id, a := range meshRes.Msg.GetAdministrativeAreas() {
		areas[id] = mapAdministrativeArea(a)
	}
	return connect.NewResponse(&publicaddressesv1.GetAdministrativeAreasResponse{AdministrativeAreas: areas}), nil
}

func (s *AddressServer) GetCountriesByName(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.GetCountriesByNameRequest],
) (*connect.Response[publicaddressesv1.GetCountriesByNameResponse], error) {
	meshRes, err := s.dbReaderClient.GetCountriesByName(ctx, connect.NewRequest(&meshaddressesv1.GetCountriesByNameRequest{
		Names: req.Msg.GetNames(),
	}))
	if err != nil {
		s.logger.Error("upstream GetCountriesByName request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.GetCountriesByNameResponse{
		Countries: mapCountries(meshRes.Msg.GetCountries()),
	}), nil
}

// GetCountryNames lists one country's names (docs/archive/country-writes/spec.md).
func (s *AddressServer) GetCountryNames(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.GetCountryNamesRequest],
) (*connect.Response[publicaddressesv1.GetCountryNamesResponse], error) {
	meshRes, err := s.dbReaderClient.GetCountryNames(ctx, connect.NewRequest(&meshaddressesv1.GetCountryNamesRequest{
		CountryId: req.Msg.GetCountryId(),
	}))
	if err != nil {
		s.logger.Error("upstream GetCountryNames request failed", slog.Any("error", err))
		return nil, err
	}
	names := make(map[string]*publicaddressesv1.CountryName, len(meshRes.Msg.GetNames()))
	for k, n := range meshRes.Msg.GetNames() {
		names[k] = mapCountryName(n)
	}
	return connect.NewResponse(&publicaddressesv1.GetCountryNamesResponse{Names: names}), nil
}

func mapCountry(c *meshaddressesv1.Country) *publicaddressesv1.Country {
	return &publicaddressesv1.Country{Id: c.GetId(), Code: c.GetCode(), Name: c.GetName(), Etag: c.GetEtag()}
}

func mapCountryName(n *meshaddressesv1.CountryName) *publicaddressesv1.CountryName {
	return &publicaddressesv1.CountryName{Id: n.GetId(), Name: n.GetName(), CountryId: n.GetCountryId(), Own: n.GetOwn()}
}

func mapCountries(m map[string]*meshaddressesv1.Country) map[string]*publicaddressesv1.Country {
	out := make(map[string]*publicaddressesv1.Country, len(m))
	for k, c := range m {
		out[k] = mapCountry(c)
	}
	return out
}

func mapAdministrativeArea(a *meshaddressesv1.AdministrativeArea) *publicaddressesv1.AdministrativeArea {
	return &publicaddressesv1.AdministrativeArea{
		Id: a.GetId(), Code: a.GetCode(), Name: a.GetName(), CountryId: a.GetCountryId(), Etag: a.GetEtag(),
	}
}

// Country writes (docs/archive/country-writes/spec.md), forwarded to the database
// writer like the address writes.

func mapCountryFields(f *publicaddressesv1.CountryFields) *meshaddressesv1.CountryFields {
	if f == nil {
		return nil
	}
	return &meshaddressesv1.CountryFields{Code: f.Code, Name: f.Name}
}

func (s *AddressServer) CreateCountry(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.CreateCountryRequest],
) (*connect.Response[publicaddressesv1.CreateCountryResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateCountry", req, &meshaddressesv1.CreateCountryRequest{
		Fields: mapCountryFields(req.Msg.Fields),
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.CreateCountryRequest]) (*connect.Response[meshaddressesv1.CreateCountryResponse], error) {
		return s.dbWriterClient.CreateCountry(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.CreateCountryResponse{Country: mapCountry(res.GetCountry())}), nil
}

func (s *AddressServer) CorrectCountry(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.CorrectCountryRequest],
) (*connect.Response[publicaddressesv1.CorrectCountryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectCountry", req, &meshaddressesv1.CorrectCountryRequest{
		CountryId:  m.CountryId,
		Fields:     mapCountryFields(m.Fields),
		UpdateMask: m.UpdateMask,
		Etag:       m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.CorrectCountryRequest]) (*connect.Response[meshaddressesv1.CorrectCountryResponse], error) {
		return s.dbWriterClient.CorrectCountry(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.CorrectCountryResponse{Country: mapCountry(res.GetCountry())}), nil
}

func (s *AddressServer) DeleteCountry(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.DeleteCountryRequest],
) (*connect.Response[publicaddressesv1.DeleteCountryResponse], error) {
	if _, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteCountry", req, &meshaddressesv1.DeleteCountryRequest{
		CountryId: req.Msg.CountryId,
		Etag:      req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.DeleteCountryRequest]) (*connect.Response[meshaddressesv1.DeleteCountryResponse], error) {
		return s.dbWriterClient.DeleteCountry(ctx, r)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.DeleteCountryResponse{}), nil
}

func (s *AddressServer) AddCountryName(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.AddCountryNameRequest],
) (*connect.Response[publicaddressesv1.AddCountryNameResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "AddCountryName", req, &meshaddressesv1.AddCountryNameRequest{
		CountryId: req.Msg.CountryId,
		Name:      req.Msg.Name,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.AddCountryNameRequest]) (*connect.Response[meshaddressesv1.AddCountryNameResponse], error) {
		return s.dbWriterClient.AddCountryName(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.AddCountryNameResponse{Name: mapCountryName(res.GetName())}), nil
}

func (s *AddressServer) RemoveCountryName(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.RemoveCountryNameRequest],
) (*connect.Response[publicaddressesv1.RemoveCountryNameResponse], error) {
	if _, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RemoveCountryName", req, &meshaddressesv1.RemoveCountryNameRequest{
		CountryNameId: req.Msg.CountryNameId,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.RemoveCountryNameRequest]) (*connect.Response[meshaddressesv1.RemoveCountryNameResponse], error) {
		return s.dbWriterClient.RemoveCountryName(ctx, r)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.RemoveCountryNameResponse{}), nil
}

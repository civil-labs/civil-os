package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	publicaddressesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1"
	meshaddressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	meshaddressesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
)

type AddressServer struct {
	dbReaderClient meshaddressesv1connect.AddressesReadServiceClient
	dbWriterClient meshaddressesv1connect.AddressesWriteServiceClient // nil when writes are disabled
	logger         *slog.Logger
}

func (s *AddressServer) GetAddressesById(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.GetAddressesByIdRequest],
) (*connect.Response[publicaddressesv1.GetAddressesByIdResponse], error) {
	s.logger.Debug("received GetAddressesById request", slog.Int("ids", len(req.Msg.AddressIds)))

	meshRes, err := s.dbReaderClient.GetAddressesById(ctx, connect.NewRequest(&meshaddressesv1.GetAddressesByIdRequest{
		AddressIds: req.Msg.AddressIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	}))
	if err != nil {
		s.logger.Error("upstream GetAddressesById request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	addresses := make(map[string]*publicaddressesv1.Address, len(meshRes.Msg.Addresses))
	for id, a := range meshRes.Msg.Addresses {
		addresses[id] = mapAddress(a)
	}
	return connect.NewResponse(&publicaddressesv1.GetAddressesByIdResponse{Addresses: addresses}), nil
}

func mapAddress(m *meshaddressesv1.Address) *publicaddressesv1.Address {
	a := &publicaddressesv1.Address{
		AddressId:        m.GetAddressId(),
		FormattedAddress: m.GetFormattedAddress(),
		AddressLine_1:    m.AddressLine_1,
		AddressLine_2:    m.AddressLine_2,
		AddressLine_3:    m.AddressLine_3,
		Locality:         m.Locality,
		Sublocality:      m.Sublocality,
		PostalCode:       m.PostalCode,
		Coordinates:      m.Coordinates, // google.type.LatLng on both sides
		Etag:             m.GetEtag(),
		LegalValidFrom:   m.LegalValidFrom,
		LegalValidTo:     m.LegalValidTo,
	}
	if ar := m.AdministrativeArea; ar != nil {
		a.AdministrativeArea = mapAdministrativeArea(ar)
	}
	if c := m.Country; c != nil {
		a.Country = mapCountry(c)
	}
	return a
}

// forwardWrite sends a write to the database writer, forwarding the
// caller's W3C trace context so the writer records it as trace_id. Without a
// writer (enabled false) it's Unavailable. The writer's error code passes
// through unchanged.
func forwardWrite[Req, Res any](
	ctx context.Context,
	logger *slog.Logger,
	enabled bool,
	rpc string,
	public interface{ Header() http.Header },
	msg *Req,
	call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error),
) (*Res, error) {
	logger.Debug("received " + rpc + " request")
	if !enabled {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("writes are not enabled on this instance"))
	}
	meshReq := connect.NewRequest(msg)
	if traceparent := public.Header().Get("traceparent"); traceparent != "" {
		meshReq.Header().Set("traceparent", traceparent)
	}
	res, err := call(ctx, meshReq)
	if err != nil {
		logger.Warn("upstream "+rpc+" request failed", slog.Any("error", err))
		return nil, err
	}
	return res.Msg, nil
}

func mapAddressFields(f *publicaddressesv1.AddressFields) *meshaddressesv1.AddressFields {
	if f == nil {
		return nil
	}
	return &meshaddressesv1.AddressFields{
		FormattedAddress:     f.FormattedAddress,
		AddressLine_1:        f.AddressLine_1,
		AddressLine_2:        f.AddressLine_2,
		AddressLine_3:        f.AddressLine_3,
		Locality:             f.Locality,
		Sublocality:          f.Sublocality,
		PostalCode:           f.PostalCode,
		AdministrativeAreaId: f.AdministrativeAreaId,
		CountryId:            f.CountryId,
		Coordinates:          f.Coordinates, // google.type.LatLng on both sides
	}
}

// mapWrittenAddress maps a write response's address; nil stays nil.
func mapWrittenAddress(a *meshaddressesv1.Address) *publicaddressesv1.Address {
	if a == nil {
		return nil
	}
	return mapAddress(a)
}

func (s *AddressServer) CreateAddress(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.CreateAddressRequest],
) (*connect.Response[publicaddressesv1.CreateAddressResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateAddress", req, &meshaddressesv1.CreateAddressRequest{
		Fields:        mapAddressFields(m.Fields),
		EffectiveFrom: m.EffectiveFrom,
		LegacyId:      m.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.CreateAddressRequest]) (*connect.Response[meshaddressesv1.CreateAddressResponse], error) {
		return s.dbWriterClient.CreateAddress(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.CreateAddressResponse{Address: mapWrittenAddress(res.Address)}), nil
}

func (s *AddressServer) CorrectAddress(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.CorrectAddressRequest],
) (*connect.Response[publicaddressesv1.CorrectAddressResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectAddress", req, &meshaddressesv1.CorrectAddressRequest{
		AddressId:  m.AddressId,
		Fields:     mapAddressFields(m.Fields),
		UpdateMask: m.UpdateMask,
		LegalAsOf:  m.LegalAsOf,
		Etag:       m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.CorrectAddressRequest]) (*connect.Response[meshaddressesv1.CorrectAddressResponse], error) {
		return s.dbWriterClient.CorrectAddress(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.CorrectAddressResponse{Address: mapWrittenAddress(res.Address)}), nil
}

func (s *AddressServer) ChangeAddress(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.ChangeAddressRequest],
) (*connect.Response[publicaddressesv1.ChangeAddressResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "ChangeAddress", req, &meshaddressesv1.ChangeAddressRequest{
		AddressId:     m.AddressId,
		Fields:        mapAddressFields(m.Fields),
		UpdateMask:    m.UpdateMask,
		EffectiveFrom: m.EffectiveFrom,
		Etag:          m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.ChangeAddressRequest]) (*connect.Response[meshaddressesv1.ChangeAddressResponse], error) {
		return s.dbWriterClient.ChangeAddress(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.ChangeAddressResponse{Address: mapWrittenAddress(res.Address)}), nil
}

func (s *AddressServer) RetireAddress(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.RetireAddressRequest],
) (*connect.Response[publicaddressesv1.RetireAddressResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RetireAddress", req, &meshaddressesv1.RetireAddressRequest{
		AddressId:   m.AddressId,
		EffectiveTo: m.EffectiveTo,
		Etag:        m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.RetireAddressRequest]) (*connect.Response[meshaddressesv1.RetireAddressResponse], error) {
		return s.dbWriterClient.RetireAddress(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.RetireAddressResponse{Address: mapWrittenAddress(res.Address)}), nil
}

func (s *AddressServer) VoidAddress(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.VoidAddressRequest],
) (*connect.Response[publicaddressesv1.VoidAddressResponse], error) {
	m := req.Msg
	if _, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "VoidAddress", req, &meshaddressesv1.VoidAddressRequest{
		AddressId: m.AddressId,
		Etag:      m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.VoidAddressRequest]) (*connect.Response[meshaddressesv1.VoidAddressResponse], error) {
		return s.dbWriterClient.VoidAddress(ctx, r)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.VoidAddressResponse{}), nil
}

func (s *AddressServer) MoveAddressBoundary(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.MoveAddressBoundaryRequest],
) (*connect.Response[publicaddressesv1.MoveAddressBoundaryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "MoveAddressBoundary", req, &meshaddressesv1.MoveAddressBoundaryRequest{
		AddressId: m.AddressId,
		Boundary:  m.Boundary,
		MoveTo:    m.MoveTo,
		Etag:      m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.MoveAddressBoundaryRequest]) (*connect.Response[meshaddressesv1.MoveAddressBoundaryResponse], error) {
		return s.dbWriterClient.MoveAddressBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	addresses := make([]*publicaddressesv1.Address, 0, len(res.Addresses))
	for _, a := range res.Addresses {
		addresses = append(addresses, mapAddress(a))
	}
	return connect.NewResponse(&publicaddressesv1.MoveAddressBoundaryResponse{Addresses: addresses}), nil
}

func (s *AddressServer) RemoveAddressBoundary(
	ctx context.Context,
	req *connect.Request[publicaddressesv1.RemoveAddressBoundaryRequest],
) (*connect.Response[publicaddressesv1.RemoveAddressBoundaryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RemoveAddressBoundary", req, &meshaddressesv1.RemoveAddressBoundaryRequest{
		AddressId: m.AddressId,
		Boundary:  m.Boundary,
		Keep:      meshaddressesv1.Keep(m.Keep), // the same values on both sides
		Etag:      m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaddressesv1.RemoveAddressBoundaryRequest]) (*connect.Response[meshaddressesv1.RemoveAddressBoundaryResponse], error) {
		return s.dbWriterClient.RemoveAddressBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaddressesv1.RemoveAddressBoundaryResponse{Address: mapWrittenAddress(res.Address)}), nil
}

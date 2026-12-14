package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"

	publicpartiesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1"
	meshpartiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
	meshpartiesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1/partiesv1connect"
)

// PartyServer serves PartiesService: party reads, and party writes
// (docs/archive/party-writes/spec.md).
type PartyServer struct {
	dbReaderClient meshpartiesv1connect.PartiesReadServiceClient
	dbWriterClient meshpartiesv1connect.PartiesWriteServiceClient // nil when writes are disabled
	logger         *slog.Logger
}

func (s *PartyServer) GetPartiesById(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.GetPartiesByIdRequest],
) (*connect.Response[publicpartiesv1.GetPartiesByIdResponse], error) {
	s.logger.Debug("received GetPartiesById request", slog.Int("ids", len(req.Msg.PartyIds)))

	meshRes, err := s.dbReaderClient.GetPartiesById(ctx, connect.NewRequest(&meshpartiesv1.GetPartiesByIdRequest{
		PartyIds:  req.Msg.PartyIds,
		LegalAsOf: req.Msg.LegalAsOf,
	}))
	if err != nil {
		s.logger.Error("upstream GetPartiesById request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	parties := make(map[string]*publicpartiesv1.Party, len(meshRes.Msg.Parties))
	for id, p := range meshRes.Msg.Parties {
		parties[id] = mapParty(p)
	}
	return connect.NewResponse(&publicpartiesv1.GetPartiesByIdResponse{Parties: parties}), nil
}

func mapParty(m *meshpartiesv1.Party) *publicpartiesv1.Party {
	return &publicpartiesv1.Party{
		PartyId:          m.GetPartyId(),
		Name:             m.GetName(),
		MailingAddressId: m.MailingAddressId,
		MailingAddress:   m.MailingAddress,
		Etag:             m.GetEtag(),
		LegalValidFrom:   m.LegalValidFrom,
		LegalValidTo:     m.LegalValidTo,
	}
}

func (s *PartyServer) GetPartiesByAddressId(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.GetPartiesByAddressIdRequest],
) (*connect.Response[publicpartiesv1.GetPartiesByAddressIdResponse], error) {
	s.logger.Debug("received GetPartiesByAddressId request")

	m := req.Msg
	meshRes, err := s.dbReaderClient.GetPartiesByAddressId(ctx, connect.NewRequest(&meshpartiesv1.GetPartiesByAddressIdRequest{
		AddressId: m.AddressId, LegalAsOf: m.LegalAsOf, First: pageSize(m.First), After: m.After,
	}))
	if err != nil {
		s.logger.Error("upstream GetPartiesByAddressId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicpartiesv1.GetPartiesByAddressIdResponse{
		Parties:  mapSlice(meshRes.Msg.Parties, mapParty),
		PageInfo: mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func mapPartyFields(f *publicpartiesv1.PartyFields) *meshpartiesv1.PartyFields {
	if f == nil {
		return nil
	}
	return &meshpartiesv1.PartyFields{
		Name:             f.Name,
		MailingAddressId: f.MailingAddressId,
	}
}

// mapWrittenParty maps the party a write returns, which is unset only when
// the writer sent none.
func mapWrittenParty(m *meshpartiesv1.Party) *publicpartiesv1.Party {
	if m == nil {
		return nil
	}
	return mapParty(m)
}

// Party writes go to the database writer through forwardWrite: Unavailable
// without one, traceparent forwarded.

func (s *PartyServer) CreateParty(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.CreatePartyRequest],
) (*connect.Response[publicpartiesv1.CreatePartyResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateParty", req, &meshpartiesv1.CreatePartyRequest{
		Fields:        mapPartyFields(req.Msg.Fields),
		EffectiveFrom: req.Msg.EffectiveFrom,
		LegacyId:      req.Msg.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.CreatePartyRequest]) (*connect.Response[meshpartiesv1.CreatePartyResponse], error) {
		return s.dbWriterClient.CreateParty(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.CreatePartyResponse{Party: mapWrittenParty(res.GetParty())}), nil
}

func (s *PartyServer) CorrectParty(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.CorrectPartyRequest],
) (*connect.Response[publicpartiesv1.CorrectPartyResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectParty", req, &meshpartiesv1.CorrectPartyRequest{
		PartyId:    req.Msg.PartyId,
		Fields:     mapPartyFields(req.Msg.Fields),
		UpdateMask: req.Msg.UpdateMask,
		LegalAsOf:  req.Msg.LegalAsOf,
		Etag:       req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.CorrectPartyRequest]) (*connect.Response[meshpartiesv1.CorrectPartyResponse], error) {
		return s.dbWriterClient.CorrectParty(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.CorrectPartyResponse{Party: mapWrittenParty(res.GetParty())}), nil
}

func (s *PartyServer) ChangeParty(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.ChangePartyRequest],
) (*connect.Response[publicpartiesv1.ChangePartyResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "ChangeParty", req, &meshpartiesv1.ChangePartyRequest{
		PartyId:       req.Msg.PartyId,
		Fields:        mapPartyFields(req.Msg.Fields),
		UpdateMask:    req.Msg.UpdateMask,
		EffectiveFrom: req.Msg.EffectiveFrom,
		Etag:          req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.ChangePartyRequest]) (*connect.Response[meshpartiesv1.ChangePartyResponse], error) {
		return s.dbWriterClient.ChangeParty(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.ChangePartyResponse{Party: mapWrittenParty(res.GetParty())}), nil
}

func (s *PartyServer) RetireParty(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.RetirePartyRequest],
) (*connect.Response[publicpartiesv1.RetirePartyResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RetireParty", req, &meshpartiesv1.RetirePartyRequest{
		PartyId:     req.Msg.PartyId,
		EffectiveTo: req.Msg.EffectiveTo,
		Etag:        req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.RetirePartyRequest]) (*connect.Response[meshpartiesv1.RetirePartyResponse], error) {
		return s.dbWriterClient.RetireParty(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.RetirePartyResponse{Party: mapWrittenParty(res.GetParty())}), nil
}

func (s *PartyServer) VoidParty(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.VoidPartyRequest],
) (*connect.Response[publicpartiesv1.VoidPartyResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "VoidParty", req, &meshpartiesv1.VoidPartyRequest{
		PartyId: req.Msg.PartyId,
		Etag:    req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.VoidPartyRequest]) (*connect.Response[meshpartiesv1.VoidPartyResponse], error) {
		return s.dbWriterClient.VoidParty(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.VoidPartyResponse{}), nil
}

func (s *PartyServer) MovePartyBoundary(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.MovePartyBoundaryRequest],
) (*connect.Response[publicpartiesv1.MovePartyBoundaryResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "MovePartyBoundary", req, &meshpartiesv1.MovePartyBoundaryRequest{
		PartyId:  req.Msg.PartyId,
		Boundary: req.Msg.Boundary,
		MoveTo:   req.Msg.MoveTo,
		Etag:     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.MovePartyBoundaryRequest]) (*connect.Response[meshpartiesv1.MovePartyBoundaryResponse], error) {
		return s.dbWriterClient.MovePartyBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.MovePartyBoundaryResponse{Parties: mapSlice(res.GetParties(), mapParty)}), nil
}

func (s *PartyServer) RemovePartyBoundary(
	ctx context.Context,
	req *connect.Request[publicpartiesv1.RemovePartyBoundaryRequest],
) (*connect.Response[publicpartiesv1.RemovePartyBoundaryResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RemovePartyBoundary", req, &meshpartiesv1.RemovePartyBoundaryRequest{
		PartyId:  req.Msg.PartyId,
		Boundary: req.Msg.Boundary,
		Keep:     meshpartiesv1.Keep(req.Msg.Keep), // the enums match: TestKeepValuesMatch
		Etag:     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshpartiesv1.RemovePartyBoundaryRequest]) (*connect.Response[meshpartiesv1.RemovePartyBoundaryResponse], error) {
		return s.dbWriterClient.RemovePartyBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicpartiesv1.RemovePartyBoundaryResponse{Party: mapWrittenParty(res.GetParty())}), nil
}

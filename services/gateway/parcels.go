package main

import (
	"context"
	"log/slog"

	publicparcelsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parcels/v1"

	meshparcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	meshparcelsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"

	"connectrpc.com/connect"
)

type ParcelServer struct {
	dbReaderClient meshparcelsv1connect.ParcelsReadServiceClient
	dbWriterClient meshparcelsv1connect.ParcelsWriteServiceClient // nil when writes are disabled
	logger         *slog.Logger
}

func (s *ParcelServer) GetParcelsWithImprovementSummaryByParcelId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelsWithImprovementSummaryByParcelIdResponse], error) {

	s.logger.Debug("received GetParcelsWithImprovementSummaryByParcelId request")

	meshReq := connect.NewRequest(&meshparcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
		ParcelIds:                req.Msg.ParcelIds,
		LegalAsOf:                req.Msg.GetLegalAsOf(),
		ValuationId:              req.Msg.ValuationId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
	})

	meshRes, err := s.dbReaderClient.GetParcelsWithImprovementSummaryByParcelId(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetParcelsWithImprovementSummaryByParcelId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publicparcelsv1.GetParcelsWithImprovementSummaryByParcelIdResponse{
		Parcels: mapParcelWithImprovementSummary(meshRes.Msg.Parcels),
	}

	return connect.NewResponse(publicRes), nil
}

func (s *ParcelServer) SearchParcelsAddresses(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.SearchParcelsAddressesRequest],
) (*connect.Response[publicparcelsv1.SearchParcelsAddressesResponse], error) {
	s.logger.Debug("received SearchParcelsAddresses request")

	m := req.Msg
	meshRes, err := s.dbReaderClient.SearchParcelsAddresses(ctx, connect.NewRequest(&meshparcelsv1.SearchParcelsAddressesRequest{
		Query: m.Query, LegalAsOf: m.LegalAsOf, First: pageSize(m.First), After: m.After,
	}))
	if err != nil {
		s.logger.Error("upstream SearchParcelsAddresses request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicparcelsv1.SearchParcelsAddressesResponse{
		Hits:     mapSlice(meshRes.Msg.Hits, mapParcelSearchHit),
		PageInfo: mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func mapParcelSearchHit(m *meshparcelsv1.ParcelSearchHit) *publicparcelsv1.ParcelSearchHit {
	return &publicparcelsv1.ParcelSearchHit{
		ParcelId:         m.GetParcelId(),
		FeatureId:        m.FeatureId,
		AddressId:        m.GetAddressId(),
		FormattedAddress: m.GetFormattedAddress(),
	}
}

func (s *ParcelServer) CreateParcel(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.CreateParcelRequest],
) (*connect.Response[publicparcelsv1.CreateParcelResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateParcel", req, &meshparcelsv1.CreateParcelRequest{
		Fields:        mapParcelFields(m.Fields),
		EffectiveFrom: m.EffectiveFrom,
		LegacyId:      m.LegacyId,
		Geometry:      mapParcelGeometryFields(m.Geometry),
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.CreateParcelRequest]) (*connect.Response[meshparcelsv1.CreateParcelResponse], error) {
		return s.dbWriterClient.CreateParcel(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.CreateParcelResponse{
		Parcel:   mapParcelDetails(res.Parcel),
		Geometry: mapParcelGeometry(res.Geometry),
	}), nil
}

func (s *ParcelServer) CorrectParcel(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.CorrectParcelRequest],
) (*connect.Response[publicparcelsv1.CorrectParcelResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectParcel", req, &meshparcelsv1.CorrectParcelRequest{
		ParcelId:   m.ParcelId,
		Fields:     mapParcelFields(m.Fields),
		UpdateMask: m.UpdateMask,
		LegalAsOf:  m.LegalAsOf,
		Etag:       m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.CorrectParcelRequest]) (*connect.Response[meshparcelsv1.CorrectParcelResponse], error) {
		return s.dbWriterClient.CorrectParcel(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.CorrectParcelResponse{Parcel: mapParcelDetails(res.Parcel)}), nil
}

func (s *ParcelServer) CorrectParcelGeometry(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.CorrectParcelGeometryRequest],
) (*connect.Response[publicparcelsv1.CorrectParcelGeometryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectParcelGeometry", req, &meshparcelsv1.CorrectParcelGeometryRequest{
		ParcelId:   m.ParcelId,
		Fields:     mapParcelGeometryFields(m.Fields),
		UpdateMask: m.UpdateMask,
		LegalAsOf:  m.LegalAsOf,
		Etag:       m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.CorrectParcelGeometryRequest]) (*connect.Response[meshparcelsv1.CorrectParcelGeometryResponse], error) {
		return s.dbWriterClient.CorrectParcelGeometry(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.CorrectParcelGeometryResponse{Geometry: mapParcelGeometry(res.Geometry)}), nil
}

func (s *ParcelServer) ChangeParcel(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.ChangeParcelRequest],
) (*connect.Response[publicparcelsv1.ChangeParcelResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "ChangeParcel", req, &meshparcelsv1.ChangeParcelRequest{
		ParcelId:      m.ParcelId,
		Fields:        mapParcelFields(m.Fields),
		UpdateMask:    m.UpdateMask,
		EffectiveFrom: m.EffectiveFrom,
		Etag:          m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.ChangeParcelRequest]) (*connect.Response[meshparcelsv1.ChangeParcelResponse], error) {
		return s.dbWriterClient.ChangeParcel(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.ChangeParcelResponse{Parcel: mapParcelDetails(res.Parcel)}), nil
}

func (s *ParcelServer) ChangeParcelGeometry(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.ChangeParcelGeometryRequest],
) (*connect.Response[publicparcelsv1.ChangeParcelGeometryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "ChangeParcelGeometry", req, &meshparcelsv1.ChangeParcelGeometryRequest{
		ParcelId:      m.ParcelId,
		Fields:        mapParcelGeometryFields(m.Fields),
		UpdateMask:    m.UpdateMask,
		EffectiveFrom: m.EffectiveFrom,
		Etag:          m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.ChangeParcelGeometryRequest]) (*connect.Response[meshparcelsv1.ChangeParcelGeometryResponse], error) {
		return s.dbWriterClient.ChangeParcelGeometry(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.ChangeParcelGeometryResponse{Geometry: mapParcelGeometry(res.Geometry)}), nil
}

func (s *ParcelServer) RetireParcel(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.RetireParcelRequest],
) (*connect.Response[publicparcelsv1.RetireParcelResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RetireParcel", req, &meshparcelsv1.RetireParcelRequest{
		ParcelId:    m.ParcelId,
		EffectiveTo: m.EffectiveTo,
		Etag:        m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.RetireParcelRequest]) (*connect.Response[meshparcelsv1.RetireParcelResponse], error) {
		return s.dbWriterClient.RetireParcel(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.RetireParcelResponse{Parcel: mapParcelDetails(res.Parcel)}), nil
}

func (s *ParcelServer) VoidParcel(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.VoidParcelRequest],
) (*connect.Response[publicparcelsv1.VoidParcelResponse], error) {
	m := req.Msg
	if _, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "VoidParcel", req, &meshparcelsv1.VoidParcelRequest{
		ParcelId: m.ParcelId,
		Etag:     m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.VoidParcelRequest]) (*connect.Response[meshparcelsv1.VoidParcelResponse], error) {
		return s.dbWriterClient.VoidParcel(ctx, r)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.VoidParcelResponse{}), nil
}

func (s *ParcelServer) MoveParcelBoundary(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.MoveParcelBoundaryRequest],
) (*connect.Response[publicparcelsv1.MoveParcelBoundaryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "MoveParcelBoundary", req, &meshparcelsv1.MoveParcelBoundaryRequest{
		ParcelId: m.ParcelId,
		Boundary: m.Boundary,
		MoveTo:   m.MoveTo,
		Etag:     m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.MoveParcelBoundaryRequest]) (*connect.Response[meshparcelsv1.MoveParcelBoundaryResponse], error) {
		return s.dbWriterClient.MoveParcelBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	out := &publicparcelsv1.MoveParcelBoundaryResponse{}
	for _, p := range res.Parcels {
		out.Parcels = append(out.Parcels, mapParcelDetails(p))
	}
	return connect.NewResponse(out), nil
}

func (s *ParcelServer) RemoveParcelBoundary(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.RemoveParcelBoundaryRequest],
) (*connect.Response[publicparcelsv1.RemoveParcelBoundaryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RemoveParcelBoundary", req, &meshparcelsv1.RemoveParcelBoundaryRequest{
		ParcelId: m.ParcelId,
		Boundary: m.Boundary,
		Keep:     meshparcelsv1.Keep(m.Keep), // the enums match: TestKeepValuesMatch
		Etag:     m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.RemoveParcelBoundaryRequest]) (*connect.Response[meshparcelsv1.RemoveParcelBoundaryResponse], error) {
		return s.dbWriterClient.RemoveParcelBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.RemoveParcelBoundaryResponse{Parcel: mapParcelDetails(res.Parcel)}), nil
}

func (s *ParcelServer) MoveParcelGeometryBoundary(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.MoveParcelGeometryBoundaryRequest],
) (*connect.Response[publicparcelsv1.MoveParcelGeometryBoundaryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "MoveParcelGeometryBoundary", req, &meshparcelsv1.MoveParcelGeometryBoundaryRequest{
		ParcelId: m.ParcelId,
		Boundary: m.Boundary,
		MoveTo:   m.MoveTo,
		Etag:     m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.MoveParcelGeometryBoundaryRequest]) (*connect.Response[meshparcelsv1.MoveParcelGeometryBoundaryResponse], error) {
		return s.dbWriterClient.MoveParcelGeometryBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	out := &publicparcelsv1.MoveParcelGeometryBoundaryResponse{}
	for _, g := range res.Geometries {
		out.Geometries = append(out.Geometries, mapParcelGeometry(g))
	}
	return connect.NewResponse(out), nil
}

func (s *ParcelServer) RemoveParcelGeometryBoundary(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.RemoveParcelGeometryBoundaryRequest],
) (*connect.Response[publicparcelsv1.RemoveParcelGeometryBoundaryResponse], error) {
	m := req.Msg
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RemoveParcelGeometryBoundary", req, &meshparcelsv1.RemoveParcelGeometryBoundaryRequest{
		ParcelId: m.ParcelId,
		Boundary: m.Boundary,
		Keep:     meshparcelsv1.Keep(m.Keep), // the enums match: TestKeepValuesMatch
		Etag:     m.Etag,
	}, func(ctx context.Context, r *connect.Request[meshparcelsv1.RemoveParcelGeometryBoundaryRequest]) (*connect.Response[meshparcelsv1.RemoveParcelGeometryBoundaryResponse], error) {
		return s.dbWriterClient.RemoveParcelGeometryBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicparcelsv1.RemoveParcelGeometryBoundaryResponse{Geometry: mapParcelGeometry(res.Geometry)}), nil
}

func mapParcelFields(f *publicparcelsv1.ParcelFields) *meshparcelsv1.ParcelFields {
	if f == nil {
		return nil
	}
	return &meshparcelsv1.ParcelFields{
		AddressId:    f.AddressId,
		LandUseId:    f.LandUseId,
		LandAreaSqFt: f.LandAreaSqFt,
		FrontageFt:   f.FrontageFt,
		DepthFt:      f.DepthFt,
		Properties:   f.Properties,
	}
}

func mapParcelGeometryFields(f *publicparcelsv1.ParcelGeometryFields) *meshparcelsv1.ParcelGeometryFields {
	if f == nil {
		return nil
	}
	return &meshparcelsv1.ParcelGeometryFields{
		WebGeometry:   f.WebGeometry,
		LegalGeometry: f.LegalGeometry,
		LocalSrid:     f.LocalSrid,
	}
}

func (s *ParcelServer) GetCategoricalParcelAttributeStatsById(
	_ context.Context,
	req *connect.Request[publicparcelsv1.GetCategoricalParcelAttributeStatsByIdRequest],
) (*connect.Response[publicparcelsv1.GetCategoricalParcelAttributeStatsByIdResponse], error) {
	res := &publicparcelsv1.GetCategoricalParcelAttributeStatsByIdResponse{
		Mode: "example",
		UniqueValues: map[string]int32{
			"value1": 12,
			"value2": 13,
		},
	}
	return connect.NewResponse(res), nil
}

func (s *ParcelServer) GetNumericalParcelAttributeStatsById(
	_ context.Context,
	req *connect.Request[publicparcelsv1.GetNumericalParcelAttributeStatsByIdRequest],
) (*connect.Response[publicparcelsv1.GetNumericalParcelAttributeStatsByIdResponse], error) {
	res := &publicparcelsv1.GetNumericalParcelAttributeStatsByIdResponse{
		Mode:                    5,
		Minimum:                 1,
		Maximum:                 10,
		Percentile_10:           1,
		Percentile_20:           2,
		Percentile_30:           3,
		Percentile_40:           4,
		Percentile_50:           5,
		Percentile_60:           6,
		Percentile_70:           7,
		Percentile_80:           8,
		Percentile_90:           9,
		Percentile_100:          10,
		Mean:                    5,
		StandardDeviation:       2,
		CoefficientOfDispersion: 3,
	}
	return connect.NewResponse(res), nil
}

func (s *ParcelServer) GetEquityComparables(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetEquityComparablesRequest],
) (*connect.Response[publicparcelsv1.GetEquityComparablesResponse], error) {

	s.logger.Debug("received GetEquityComparables request")

	meshReq := connect.NewRequest(&meshparcelsv1.GetEquityComparablesRequest{
		WktPolygon:        req.Msg.WktPolygon,
		Criteria:          mapCriteria(req.Msg.Criteria),
		SelectedParcelIds: req.Msg.SelectedParcelIds,
	})

	meshRes, err := s.dbReaderClient.GetEquityComparables(ctx, meshReq)

	if err != nil {
		s.logger.Error("upstream GetEquityComparables request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publicparcelsv1.GetEquityComparablesResponse{
		Parcels: mapEquityComparableParcels(meshRes.Msg.Parcels),
	}

	return connect.NewResponse(publicRes), nil
}

func (s *ParcelServer) GetSalesComparables(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetSalesComparablesRequest],
) (*connect.Response[publicparcelsv1.GetSalesComparablesResponse], error) {

	s.logger.Debug("received GetSalesComparables request")

	meshReq := connect.NewRequest(&meshparcelsv1.GetSalesComparablesRequest{
		WktPolygon:        req.Msg.WktPolygon,
		Criteria:          mapCriteria(req.Msg.Criteria),
		SelectedParcelIds: req.Msg.SelectedParcelIds,
		TimeRange:         req.Msg.TimeRange,
	})

	meshRes, err := s.dbReaderClient.GetSalesComparables(ctx, meshReq)

	if err != nil {
		s.logger.Error("upstream GetSalesComparables request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publicparcelsv1.GetSalesComparablesResponse{
		Parcels: mapSaleComparableParcels(meshRes.Msg.Parcels),
	}

	return connect.NewResponse(publicRes), nil
}

func mapCriteria(publicCriteria []*publicparcelsv1.ComparableCriteria) []*meshparcelsv1.ComparableCriteria {
	if publicCriteria == nil {
		return nil
	}
	meshCriteria := make([]*meshparcelsv1.ComparableCriteria, len(publicCriteria))
	for i, pc := range publicCriteria {
		if pc == nil {
			continue
		}
		meshCriteria[i] = &meshparcelsv1.ComparableCriteria{
			Attribute:             meshparcelsv1.ParcelAttribute(pc.Attribute),
			MinNumericalTolerance: pc.MinNumericalTolerance,
			MaxNumericalTolerance: pc.MaxNumericalTolerance,
			CategoricalTolerance:  pc.CategoricalTolerance,
		}
	}
	return meshCriteria
}

func mapComparableAttributes(meshAttrs []*meshparcelsv1.ComparableAttribute) []*publicparcelsv1.ComparableAttribute {
	if meshAttrs == nil {
		return nil
	}
	publicAttrs := make([]*publicparcelsv1.ComparableAttribute, len(meshAttrs))
	for i, ma := range meshAttrs {
		if ma == nil {
			continue
		}
		publicAttrs[i] = &publicparcelsv1.ComparableAttribute{
			Attribute:        publicparcelsv1.ParcelAttribute(ma.Attribute),
			NumericalValue:   ma.NumericalValue,
			CategoricalValue: ma.CategoricalValue,
		}
	}
	return publicAttrs
}

func mapEquityComparableParcels(meshParcels map[string]*meshparcelsv1.EquityComparableParcel) map[string]*publicparcelsv1.EquityComparableParcel {
	if meshParcels == nil {
		return nil
	}
	publicParcels := make(map[string]*publicparcelsv1.EquityComparableParcel, len(meshParcels))
	for id, mp := range meshParcels {
		if mp == nil {
			continue
		}
		publicParcels[id] = &publicparcelsv1.EquityComparableParcel{
			ParcelId:         mp.ParcelId,
			FeatureId:        mp.FeatureId,
			AddressId:        mp.AddressId,
			FormattedAddress: mp.FormattedAddress,
			Attributes:       mapComparableAttributes(mp.Attributes),
		}
	}
	return publicParcels
}

func mapSaleComparableParcels(meshParcels map[string]*meshparcelsv1.SaleComparableParcel) map[string]*publicparcelsv1.SaleComparableParcel {
	if meshParcels == nil {
		return nil
	}
	publicParcels := make(map[string]*publicparcelsv1.SaleComparableParcel, len(meshParcels))
	for id, mp := range meshParcels {
		if mp == nil {
			continue
		}
		publicParcels[id] = &publicparcelsv1.SaleComparableParcel{
			ParcelId:         mp.ParcelId,
			FeatureId:        mp.FeatureId,
			AddressId:        mp.AddressId,
			FormattedAddress: mp.FormattedAddress,
			SaleTime:         mp.SaleTime,
			SalePrice:        mp.SalePrice,
			Attributes:       mapComparableAttributes(mp.Attributes),
		}
	}
	return publicParcels
}

func (s *ParcelServer) GetParcelsWithImprovementSummaryByFeatureId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelsWithImprovementSummaryByFeatureIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelsWithImprovementSummaryByFeatureIdResponse], error) {

	s.logger.Debug("received GetParcelsWithImprovementSummaryByFeatureId request")

	meshReq := connect.NewRequest(&meshparcelsv1.GetParcelsWithImprovementSummaryByFeatureIdRequest{
		FeatureIds:               req.Msg.FeatureIds,
		LegalAsOf:                req.Msg.GetLegalAsOf(),
		ValuationId:              req.Msg.ValuationId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
	})

	meshRes, err := s.dbReaderClient.GetParcelsWithImprovementSummaryByFeatureId(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetParcelsWithImprovementSummaryByFeatureId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publicparcelsv1.GetParcelsWithImprovementSummaryByFeatureIdResponse{
		Parcels: mapParcelWithImprovementSummary(meshRes.Msg.Parcels),
	}

	return connect.NewResponse(publicRes), nil
}

func (s *ParcelServer) GetParcelIdsByFeatureId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelIdsByFeatureIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelIdsByFeatureIdResponse], error) {

	s.logger.Debug("received GetParcelIdsByFeatureId request")

	meshReq := connect.NewRequest(&meshparcelsv1.GetParcelIdsByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
	})

	meshRes, err := s.dbReaderClient.GetParcelIdsByFeatureId(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetParcelIdsByFeatureId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publicparcelsv1.GetParcelIdsByFeatureIdResponse{
		ParcelIds: meshRes.Msg.ParcelIds,
	}

	return connect.NewResponse(publicRes), nil
}

func (s *ParcelServer) GetEstimatedParcelsExtentWGS84(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetEstimatedParcelsExtentWGS84Request],
) (*connect.Response[publicparcelsv1.GetEstimatedParcelsExtentWGS84Response], error) {

	s.logger.Debug("received GetEstimatedParcelsExtentWGS84 request")

	meshReq := connect.NewRequest(&meshparcelsv1.GetEstimatedParcelsExtentWGS84Request{})

	meshRes, err := s.dbReaderClient.GetEstimatedParcelsExtentWGS84(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetEstimatedParcelsExtentWGS84 request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publicparcelsv1.GetEstimatedParcelsExtentWGS84Response{
		MinX: meshRes.Msg.MinX,
		MinY: meshRes.Msg.MinY,
		MaxX: meshRes.Msg.MaxX,
		MaxY: meshRes.Msg.MaxY,
	}

	return connect.NewResponse(publicRes), nil
}

func (s *ParcelServer) GetParcelExtentsWGS84ByParcelId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelExtentsWGS84ByParcelIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelExtentsWGS84ByParcelIdResponse], error) {
	s.logger.Debug("received GetParcelExtentsWGS84ByParcelId request", slog.Int("ids", len(req.Msg.ParcelIds)))

	meshRes, err := s.dbReaderClient.GetParcelExtentsWGS84ByParcelId(ctx, connect.NewRequest(&meshparcelsv1.GetParcelExtentsWGS84ByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	}))
	if err != nil {
		s.logger.Error("upstream GetParcelExtentsWGS84ByParcelId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	extents := make(map[string]*publicparcelsv1.ExtentWGS84, len(meshRes.Msg.Extents))
	for id, e := range meshRes.Msg.Extents {
		extents[id] = mapExtent(e)
	}
	return connect.NewResponse(&publicparcelsv1.GetParcelExtentsWGS84ByParcelIdResponse{Extents: extents}), nil
}

func mapExtent(m *meshparcelsv1.ExtentWGS84) *publicparcelsv1.ExtentWGS84 {
	return &publicparcelsv1.ExtentWGS84{MinX: m.GetMinX(), MinY: m.GetMinY(), MaxX: m.GetMaxX(), MaxY: m.GetMaxY()}
}

func mapParcelWithImprovementSummary(meshParcels map[string]*meshparcelsv1.ParcelWithImprovementSummary) map[string]*publicparcelsv1.ParcelWithImprovementSummary {
	if meshParcels == nil {
		return nil
	}
	publicParcels := make(map[string]*publicparcelsv1.ParcelWithImprovementSummary, len(meshParcels))
	for id, mp := range meshParcels {
		if mp == nil {
			continue
		}

		var publicSummary *publicparcelsv1.ParcelImprovementsSummary
		if mp.ImprovementSummary != nil {
			ms := mp.ImprovementSummary
			publicSummary = &publicparcelsv1.ParcelImprovementsSummary{
				ImprovementIds:                ms.ImprovementIds,
				PrimaryImprovementId:          ms.PrimaryImprovementId,
				TotalAreaSqFt:                 ms.TotalAreaSqFt,
				TotalBathrooms:                ms.TotalBathrooms,
				TotalBedrooms:                 ms.TotalBedrooms,
				TotalUnits:                    ms.TotalUnits,
				PrimaryYearBuilt:              ms.PrimaryYearBuilt,
				PrimaryEffectiveYearBuilt:     ms.PrimaryEffectiveYearBuilt,
				PrimaryConditionId:            ms.PrimaryConditionId,
				TotalMarketImprovementValue:   ms.TotalMarketImprovementValue,
				TotalAssessedImprovementValue: ms.TotalAssessedImprovementValue,
				TotalFullBathrooms:            ms.TotalFullBathrooms,
				TotalHalfBathrooms:            ms.TotalHalfBathrooms,
			}
		}

		publicParcels[id] = &publicparcelsv1.ParcelWithImprovementSummary{
			ParcelDetails:      mapParcelDetails(mp.ParcelDetails),
			ImprovementSummary: publicSummary,
		}
	}
	return publicParcels
}

// mapParcelDetails maps one ParcelDetails, for reads and for the writes
// that return one. A nil message maps to nil.
func mapParcelDetails(md *meshparcelsv1.ParcelDetails) *publicparcelsv1.ParcelDetails {
	if md == nil {
		return nil
	}
	return &publicparcelsv1.ParcelDetails{
		ParcelId:            md.ParcelId,
		FeatureId:           md.FeatureId,
		FormattedAddress:    md.FormattedAddress,
		AddressId:           md.AddressId,
		PrimaryOwnerName:    md.PrimaryOwnerName,
		PrimaryOwnerAddress: md.PrimaryOwnerAddress,
		PartyIds:            md.PartyIds,
		LandUseId:           md.LandUseId,
		NeighborhoodId:      md.NeighborhoodId,
		LandAreaSqFt:        md.LandAreaSqFt,
		FrontageFt:          md.FrontageFt,
		DepthFt:             md.DepthFt,
		ZoningIds:           md.ZoningIds,
		MarketLandValue:     md.MarketLandValue,
		AssessedLandValue:   md.AssessedLandValue,
		Properties:          md.Properties,
		Etag:                md.Etag,
		LegalValidFrom:      md.LegalValidFrom,
		LegalValidTo:        md.LegalValidTo,
	}
}

// GetParcelGeometriesByParcelId returns each parcel's geometry row at
// legal_as_of, with its bounds and etag.
func (s *ParcelServer) GetParcelGeometriesByParcelId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelGeometriesByParcelIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelGeometriesByParcelIdResponse], error) {
	s.logger.Debug("received GetParcelGeometriesByParcelId request", slog.Int("ids", len(req.Msg.ParcelIds)))

	meshRes, err := s.dbReaderClient.GetParcelGeometriesByParcelId(ctx, connect.NewRequest(&meshparcelsv1.GetParcelGeometriesByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	}))
	if err != nil {
		s.logger.Error("upstream GetParcelGeometriesByParcelId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	geometries := make(map[string]*publicparcelsv1.ParcelGeometry, len(meshRes.Msg.Geometries))
	for id, g := range meshRes.Msg.Geometries {
		geometries[id] = mapParcelGeometry(g)
	}
	return connect.NewResponse(&publicparcelsv1.GetParcelGeometriesByParcelIdResponse{Geometries: geometries}), nil
}

// mapParcelGeometry maps one geometry row, for the read and for the
// geometry writes. A nil message maps to nil.
func mapParcelGeometry(m *meshparcelsv1.ParcelGeometry) *publicparcelsv1.ParcelGeometry {
	if m == nil {
		return nil
	}
	return &publicparcelsv1.ParcelGeometry{
		ParcelId:       m.ParcelId,
		FeatureId:      m.FeatureId,
		WebGeometry:    m.WebGeometry,
		LegalGeometry:  m.LegalGeometry,
		LocalSrid:      m.LocalSrid,
		LegalValidFrom: m.LegalValidFrom,
		LegalValidTo:   m.LegalValidTo,
		Etag:           m.Etag,
	}
}

func (s *ParcelServer) logParcelIds(method string, parcelIds []string) []string {
	var sample []string
	if len(parcelIds) > 5 {
		sample = parcelIds[:5]
	} else {
		sample = parcelIds
	}
	s.logger.Debug(method+" request attributes",
		slog.Int("count", len(parcelIds)),
		slog.Any("sample_parcel_ids", sample),
	)
	return sample
}

func (s *ParcelServer) logFeatureIds(method string, featureIds []int64) []int64 {
	var sample []int64
	if len(featureIds) > 5 {
		sample = featureIds[:5]
	} else {
		sample = featureIds
	}
	s.logger.Debug(method+" request attributes",
		slog.Int("count", len(featureIds)),
		slog.Any("sample_feature_ids", sample),
	)
	return sample
}

func logReturnedValues[K comparable, V any](logger *slog.Logger, method string, sample []K, values map[K]V) {
	sampleMap := make(map[K]V)
	for _, id := range sample {
		if val, ok := values[id]; ok {
			sampleMap[id] = val
		}
	}
	logger.Debug(method+" response attributes",
		slog.Int("returned_count", len(values)),
		slog.Any("sample_values", sampleMap),
	)
}

func (s *ParcelServer) GetLandAreaSqftByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetLandAreaSqftByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetLandAreaSqftByParcelIdResponse], error) {
	sample := s.logParcelIds("GetLandAreaSqftByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetLandAreaSqftByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetLandAreaSqftByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetLandAreaSqftByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetLandAreaSqftByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetFrontageFtByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetFrontageFtByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetFrontageFtByParcelIdResponse], error) {
	sample := s.logParcelIds("GetFrontageFtByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetFrontageFtByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetFrontageFtByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetFrontageFtByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetFrontageFtByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetDepthFtByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetDepthFtByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetDepthFtByParcelIdResponse], error) {
	sample := s.logParcelIds("GetDepthFtByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetDepthFtByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetDepthFtByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetDepthFtByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetDepthFtByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetLandUseIdByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetLandUseIdByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetLandUseIdByParcelIdResponse], error) {
	sample := s.logParcelIds("GetLandUseIdByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetLandUseIdByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetLandUseIdByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetLandUseIdByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetLandUseIdByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetZoningIdByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetZoningIdByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetZoningIdByParcelIdResponse], error) {
	sample := s.logParcelIds("GetZoningIdByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetZoningIdByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetZoningIdByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetZoningIdByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetZoningIdByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetImprovementAreaSqftByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetImprovementAreaSqftByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetImprovementAreaSqftByParcelIdResponse], error) {
	sample := s.logParcelIds("GetImprovementAreaSqftByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetImprovementAreaSqftByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetImprovementAreaSqftByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetImprovementAreaSqftByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetImprovementAreaSqftByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetBedroomsByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetBedroomsByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetBedroomsByParcelIdResponse], error) {
	sample := s.logParcelIds("GetBedroomsByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetBedroomsByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetBedroomsByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetBedroomsByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetBedroomsByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetBathroomsByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetBathroomsByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetBathroomsByParcelIdResponse], error) {
	sample := s.logParcelIds("GetBathroomsByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetBathroomsByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetBathroomsByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetBathroomsByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetBathroomsByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetUnitsByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetUnitsByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetUnitsByParcelIdResponse], error) {
	sample := s.logParcelIds("GetUnitsByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetUnitsByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetUnitsByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetUnitsByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetUnitsByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementYearBuiltByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementYearBuiltByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementYearBuiltByParcelIdResponse], error) {
	sample := s.logParcelIds("GetPrimaryImprovementYearBuiltByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementYearBuiltByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementYearBuiltByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementYearBuiltByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementYearBuiltByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementEffectiveYearBuiltByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByParcelIdResponse], error) {
	sample := s.logParcelIds("GetPrimaryImprovementEffectiveYearBuiltByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementEffectiveYearBuiltByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementEffectiveYearBuiltByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementConditionIdByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementConditionIdByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementConditionIdByParcelIdResponse], error) {
	sample := s.logParcelIds("GetPrimaryImprovementConditionIdByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementConditionIdByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementConditionIdByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementConditionIdByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementConditionIdByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementTypeIdByParcelId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementTypeIdByParcelIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementTypeIdByParcelIdResponse], error) {
	sample := s.logParcelIds("GetPrimaryImprovementTypeIdByParcelId", req.Msg.ParcelIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementTypeIdByParcelIdRequest{
		ParcelIds: req.Msg.ParcelIds,
		LegalAsOf: req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementTypeIdByParcelId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementTypeIdByParcelId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementTypeIdByParcelIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetLandAreaSqftByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetLandAreaSqftByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetLandAreaSqftByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetLandAreaSqftByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetLandAreaSqftByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetLandAreaSqftByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetLandAreaSqftByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetLandAreaSqftByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetFrontageFtByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetFrontageFtByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetFrontageFtByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetFrontageFtByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetFrontageFtByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetFrontageFtByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetFrontageFtByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetFrontageFtByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetDepthFtByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetDepthFtByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetDepthFtByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetDepthFtByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetDepthFtByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetDepthFtByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetDepthFtByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetDepthFtByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetLandUseIdByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetLandUseIdByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetLandUseIdByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetLandUseIdByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetLandUseIdByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetLandUseIdByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetLandUseIdByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetLandUseIdByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetZoningIdByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetZoningIdByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetZoningIdByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetZoningIdByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetZoningIdByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetZoningIdByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetZoningIdByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetZoningIdByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetImprovementAreaSqftByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetImprovementAreaSqftByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetImprovementAreaSqftByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetImprovementAreaSqftByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetImprovementAreaSqftByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetImprovementAreaSqftByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetImprovementAreaSqftByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetImprovementAreaSqftByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetBedroomsByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetBedroomsByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetBedroomsByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetBedroomsByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetBedroomsByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetBedroomsByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetBedroomsByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetBedroomsByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetBathroomsByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetBathroomsByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetBathroomsByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetBathroomsByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetBathroomsByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetBathroomsByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetBathroomsByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetBathroomsByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetUnitsByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetUnitsByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetUnitsByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetUnitsByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetUnitsByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetUnitsByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetUnitsByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetUnitsByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementYearBuiltByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementYearBuiltByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementYearBuiltByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetPrimaryImprovementYearBuiltByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementYearBuiltByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementYearBuiltByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementYearBuiltByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementYearBuiltByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementEffectiveYearBuiltByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetPrimaryImprovementEffectiveYearBuiltByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementEffectiveYearBuiltByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementEffectiveYearBuiltByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementEffectiveYearBuiltByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementConditionIdByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementConditionIdByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementConditionIdByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetPrimaryImprovementConditionIdByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementConditionIdByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementConditionIdByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementConditionIdByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementConditionIdByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetPrimaryImprovementTypeIdByFeatureId(ctx context.Context, req *connect.Request[publicparcelsv1.GetPrimaryImprovementTypeIdByFeatureIdRequest]) (*connect.Response[publicparcelsv1.GetPrimaryImprovementTypeIdByFeatureIdResponse], error) {
	sample := s.logFeatureIds("GetPrimaryImprovementTypeIdByFeatureId", req.Msg.FeatureIds)
	meshReq := connect.NewRequest(&meshparcelsv1.GetPrimaryImprovementTypeIdByFeatureIdRequest{
		FeatureIds: req.Msg.FeatureIds,
		LegalAsOf:  req.Msg.LegalAsOf,
	})
	meshRes, err := s.dbReaderClient.GetPrimaryImprovementTypeIdByFeatureId(ctx, meshReq)
	if err != nil {
		return nil, err
	}
	logReturnedValues(s.logger, "GetPrimaryImprovementTypeIdByFeatureId", sample, meshRes.Msg.Values)
	return connect.NewResponse(&publicparcelsv1.GetPrimaryImprovementTypeIdByFeatureIdResponse{Values: meshRes.Msg.Values}), nil
}

func (s *ParcelServer) GetParcelsByAddressId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelsByAddressIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelsByAddressIdResponse], error) {
	s.logger.Debug("received GetParcelsByAddressId request")

	m := req.Msg
	meshRes, err := s.dbReaderClient.GetParcelsByAddressId(ctx, connect.NewRequest(&meshparcelsv1.GetParcelsByAddressIdRequest{
		AddressId: m.AddressId, LegalAsOf: m.LegalAsOf, First: pageSize(m.First), After: m.After,
	}))
	if err != nil {
		s.logger.Error("upstream GetParcelsByAddressId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicparcelsv1.GetParcelsByAddressIdResponse{
		Parcels:  mapSlice(meshRes.Msg.Parcels, mapAddressParcel),
		PageInfo: mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func (s *ParcelServer) GetParcelsByPartyId(
	ctx context.Context,
	req *connect.Request[publicparcelsv1.GetParcelsByPartyIdRequest],
) (*connect.Response[publicparcelsv1.GetParcelsByPartyIdResponse], error) {
	s.logger.Debug("received GetParcelsByPartyId request")

	meshRes, err := s.dbReaderClient.GetParcelsByPartyId(ctx, connect.NewRequest(&meshparcelsv1.GetParcelsByPartyIdRequest{
		PartyId:   req.Msg.PartyId,
		LegalAsOf: req.Msg.LegalAsOf,
		First:     pageSize(req.Msg.First),
		After:     req.Msg.After,
	}))
	if err != nil {
		s.logger.Error("upstream GetParcelsByPartyId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicparcelsv1.GetParcelsByPartyIdResponse{
		Parcels:  mapSlice(meshRes.Msg.Parcels, mapPartyParcel),
		PageInfo: mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func mapAddressParcel(m *meshparcelsv1.AddressParcel) *publicparcelsv1.AddressParcel {
	return &publicparcelsv1.AddressParcel{
		ParcelId:  m.GetParcelId(),
		FeatureId: m.FeatureId,
	}
}

func mapPartyParcel(m *meshparcelsv1.PartyParcel) *publicparcelsv1.PartyParcel {
	return &publicparcelsv1.PartyParcel{
		ParcelId:       m.GetParcelId(),
		FeatureId:      m.FeatureId,
		OwnershipShare: m.GetOwnershipShare(),
	}
}

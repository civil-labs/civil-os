package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
)

// Boundary corrections on a parcel's two timelines (docs/archive/parcel-writes/spec.md,
// Attribute writes and Geometry writes). They work as the address ones do,
// through the shared timeline code, with the parcel's own checks: a move
// that shortens the parcel's life cascades to its child rows, an attribute
// row that gains time must have its address over that time (plan, finding
// 9), and a geometry row that gains time must stay inside the attribute rows.

// insideRow is a legal time inside r, to read it at.
func insideRow(r legalRow) time.Time {
	switch {
	case r.from != nil:
		return *r.from
	case r.to != nil:
		return r.to.Add(-time.Microsecond)
	}
	return time.Now()
}

// boundaryTimes reads and checks a boundary move's two times.
func boundaryTimes(boundary, moveTo interface{ AsTime() time.Time }, hasBoundary, hasMoveTo bool) (time.Time, time.Time, error) {
	if !hasBoundary || !hasMoveTo {
		return time.Time{}, time.Time{}, connect.NewError(connect.CodeInvalidArgument, errors.New("boundary and move_to are required"))
	}
	b, to := boundary.AsTime(), moveTo.AsTime()
	if b.Equal(to) {
		return b, to, connect.NewError(connect.CodeInvalidArgument, errors.New("move_to is the same as boundary"))
	}
	return b, to, nil
}

// checkAttributesCover refuses a geometry row gaining legal time outside
// the parcel's attribute rows (docs/archive/parcel-writes/spec.md, Geometry inside
// the parcel's life).
func checkAttributesCover(ctx context.Context, tx pgx.Tx, parcelID int64, gained interval) error {
	attrs, err := parcelAttributes.load(ctx, tx, parcelID)
	if err != nil {
		return err
	}
	if gap := uncovered(attrs, gained.from, gained.to); gap != nil {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"a geometry row would gain %s, but the parcel has no attribute row over %s: a shape can't lie outside the parcel's life",
			gained, gap))
	}
	return nil
}

// MoveParcelBoundary corrects where a boundary between attribute rows was
// recorded. Time it uncovers is cut from the parcel's child rows (cascade).
func (s *ParcelServer) MoveParcelBoundary(
	ctx context.Context,
	req *connect.Request[parcelsv1.MoveParcelBoundaryRequest],
) (*connect.Response[parcelsv1.MoveParcelBoundaryResponse], error) {
	m := req.Msg
	b, to, err := boundaryTimes(m.Boundary, m.MoveTo, m.Boundary != nil, m.MoveTo != nil)
	if err != nil {
		return nil, err
	}
	var out []*parcelsv1.ParcelDetails
	_, err = parcelWrite(ctx, s, "MoveParcelBoundary", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (any, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelAttributes.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		if err := checkMoveTo(at, to); err != nil {
			return nil, err
		}
		if err := parcelAttributes.checkEtag(rows, m.Etag, at.e, at.l); err != nil {
			return nil, err
		}
		lost, gainer, gained := moveEffects(at, b, to)
		if lost != nil {
			what := "move the parcel's start later"
			if at.l == nil {
				what = "move the parcel's end earlier"
			}
			if err := cascade(ctx, tx, parcelID, *lost, traceID, what); err != nil {
				return nil, err
			}
		}
		if gainer != nil {
			a, err := loadParcelAttrs(ctx, tx, gainer.id)
			if err != nil {
				return nil, err
			}
			if err := checkAddressCovers(ctx, tx, a, gained.from, gained.to); err != nil {
				return nil, err
			}
		}
		moved, err := parcelAttributes.moveBoundary(ctx, tx, at, b, to, traceID)
		if err != nil {
			return nil, err
		}
		for _, r := range moved {
			p, err := readParcel(ctx, tx, parcelID, insideRow(r))
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.MoveParcelBoundaryResponse{Parcels: out}), nil
}

// RemoveParcelBoundary corrects an attribute boundary that was never real.
// It never shortens the parcel's life, so nothing cascades; child rows a
// retirement ended stay ended.
func (s *ParcelServer) RemoveParcelBoundary(
	ctx context.Context,
	req *connect.Request[parcelsv1.RemoveParcelBoundaryRequest],
) (*connect.Response[parcelsv1.RemoveParcelBoundaryResponse], error) {
	m := req.Msg
	if m.Boundary == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("boundary is required"))
	}
	b := m.Boundary.AsTime()
	keep, err := asKeep(int32(m.GetKeep()))
	if err != nil {
		return nil, err
	}
	out, err := parcelWrite(ctx, s, "RemoveParcelBoundary", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelDetails, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelAttributes.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		plan, err := planRemoval(at, b, keep,
			"the boundary is the parcel's first start, and a parcel needs a start: move it instead")
		if err != nil {
			return nil, err
		}
		if err := parcelAttributes.checkEtag(rows, m.Etag, plan.kept); err != nil {
			return nil, err
		}
		a, err := loadParcelAttrs(ctx, tx, plan.kept.id)
		if err != nil {
			return nil, err
		}
		if err := checkAddressCovers(ctx, tx, a, plan.gained.from, plan.gained.to); err != nil {
			return nil, err
		}
		kept, err := parcelAttributes.remove(ctx, tx, plan, traceID)
		if err != nil {
			return nil, err
		}
		return readParcel(ctx, tx, parcelID, insideRow(kept))
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.RemoveParcelBoundaryResponse{Parcel: out}), nil
}

// MoveParcelGeometryBoundary corrects where a boundary between geometry rows
// was recorded. Nothing cascades from a geometry row.
func (s *ParcelServer) MoveParcelGeometryBoundary(
	ctx context.Context,
	req *connect.Request[parcelsv1.MoveParcelGeometryBoundaryRequest],
) (*connect.Response[parcelsv1.MoveParcelGeometryBoundaryResponse], error) {
	m := req.Msg
	b, to, err := boundaryTimes(m.Boundary, m.MoveTo, m.Boundary != nil, m.MoveTo != nil)
	if err != nil {
		return nil, err
	}
	var out []*parcelsv1.ParcelGeometry
	_, err = parcelWrite(ctx, s, "MoveParcelGeometryBoundary", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (any, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelGeometry.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		if err := checkMoveTo(at, to); err != nil {
			return nil, err
		}
		if err := parcelGeometry.checkEtag(rows, m.Etag, at.e, at.l); err != nil {
			return nil, err
		}
		if _, gainer, gained := moveEffects(at, b, to); gainer != nil {
			if err := checkAttributesCover(ctx, tx, parcelID, *gained); err != nil {
				return nil, err
			}
		}
		moved, err := parcelGeometry.moveBoundary(ctx, tx, at, b, to, traceID)
		if err != nil {
			return nil, err
		}
		for _, r := range moved {
			g, err := readGeometry(ctx, tx, r.id)
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.MoveParcelGeometryBoundaryResponse{Geometries: out}), nil
}

// RemoveParcelGeometryBoundary corrects a geometry boundary that was never
// real. A merged row keeps the kept row's feature_id.
func (s *ParcelServer) RemoveParcelGeometryBoundary(
	ctx context.Context,
	req *connect.Request[parcelsv1.RemoveParcelGeometryBoundaryRequest],
) (*connect.Response[parcelsv1.RemoveParcelGeometryBoundaryResponse], error) {
	m := req.Msg
	if m.Boundary == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("boundary is required"))
	}
	b := m.Boundary.AsTime()
	keep, err := asKeep(int32(m.GetKeep()))
	if err != nil {
		return nil, err
	}
	out, err := parcelWrite(ctx, s, "RemoveParcelGeometryBoundary", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelGeometry, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelGeometry.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		plan, err := planRemoval(at, b, keep,
			"the boundary is the start of the parcel's first shape: a parcel loses its shape only by retiring, so move it instead")
		if err != nil {
			return nil, err
		}
		if err := parcelGeometry.checkEtag(rows, m.Etag, plan.kept); err != nil {
			return nil, err
		}
		if err := checkAttributesCover(ctx, tx, parcelID, plan.gained); err != nil {
			return nil, err
		}
		kept, err := parcelGeometry.remove(ctx, tx, plan, traceID)
		if err != nil {
			return nil, err
		}
		return readGeometry(ctx, tx, kept.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.RemoveParcelGeometryBoundaryResponse{Geometry: out}), nil
}

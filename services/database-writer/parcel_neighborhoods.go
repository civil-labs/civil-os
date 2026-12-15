package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	neighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
)

// Assignment writes (docs/archive/neighborhood-writes/spec.md, Assignments). An
// assignment timeline is a parcel's rows under one definition, so the
// shared timeline code works on parcelNeighborhoods.in(definitionID). Every
// write locks the parcel's identity row first, as the parcel writes do,
// and the neighborhood it sets FOR KEY SHARE, so a delete of it waits.

var parcelNeighborhoods = timeline{
	table: "core.parcel_neighborhoods",
	rowID: "parcel_neighborhood_id",
	owner: "parcel_id",
	scope: "neighborhood_definition_id",
	kind:  etag.KindParcelNeighborhood,
}

// assignmentWrite runs fn in a transaction for one assignment write,
// through inTx.
func assignmentWrite[T any](
	ctx context.Context,
	s *NeighborhoodServer,
	rpc string,
	header interface{ Get(string) string },
	parcelID string,
	fn func(tx pgx.Tx, traceID string) (T, error),
) (T, error) {
	return inTx(ctx, s.db, s.logger, "parcel neighborhood", rpc, header, "parcel_id", parcelID, fn)
}

// lockDefinition returns the internal ID of the definition an assignment
// write names. An unknown one is NotFound (spec, Rules). A definition with
// a neighborhood can't be deleted, and the neighborhood is locked, so it
// needs no lock of its own (spec, Concurrency).
func lockDefinition(ctx context.Context, tx pgx.Tx, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT neighborhood_definition_id FROM core.neighborhood_definitions WHERE public_id = $1::uuid`,
		publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeNotFound, fmt.Errorf("neighborhood definition %s not found", publicID))
	}
	return id, err
}

// lockNeighborhood locks a neighborhood FOR KEY SHARE and returns its
// internal ID and its definition's. An unknown one is InvalidArgument; so is
// one outside definitionID, naming its definition, unless definitionID is 0
// (spec, Rules).
func lockNeighborhood(ctx context.Context, tx pgx.Tx, publicID string, definitionID int64) (id, defID int64, err error) {
	var defPublicID string
	err = tx.QueryRow(ctx, `
		SELECT n.neighborhood_id, n.neighborhood_definition_id, d.public_id::text
		FROM core.neighborhoods n
		JOIN core.neighborhood_definitions d ON d.neighborhood_definition_id = n.neighborhood_definition_id
		WHERE n.public_id = $1::uuid
		FOR KEY SHARE OF n`, publicID).Scan(&id, &defID, &defPublicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, invalid("neighborhood_id %s names no neighborhood", publicID)
	}
	if err != nil {
		return 0, 0, err
	}
	if definitionID != 0 && defID != definitionID {
		return 0, 0, invalid("neighborhood %s belongs to neighborhood definition %s, not the one named", publicID, defPublicID)
	}
	return id, defID, nil
}

// checkParcelLife refuses a row over [from, to) that the parcel's attribute
// rows don't cover, naming the first interval outside its life (spec,
// Rules; plan, finding 8).
func checkParcelLife(ctx context.Context, tx pgx.Tx, parcelID int64, from, to *time.Time) error {
	attrs, err := parcelAttributes.load(ctx, tx, parcelID)
	if err != nil {
		return err
	}
	if gap := uncovered(attrs, from, to); gap != nil {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"the assignment row %s would lie outside the parcel's life: it has no attribute row over %s",
			interval{from, to}, gap))
	}
	return nil
}

func insertAssignment(ctx context.Context, tx pgx.Tx, parcelID, neighborhoodID, definitionID int64, from time.Time, to *time.Time, traceID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO core.parcel_neighborhoods (parcel_id, neighborhood_id, neighborhood_definition_id, legal_valid_range, trace_id)
		VALUES ($1, $2, $3, tstzrange($4, $5, '[)'), $6)
		RETURNING parcel_neighborhood_id`, parcelID, neighborhoodID, definitionID, from, to, traceID).Scan(&id)
	return id, err
}

// readParcelNeighborhood reads one assignment row back as
// GetParcelNeighborhoodsByParcelId returns it.
func readParcelNeighborhood(ctx context.Context, tx pgx.Tx, rowID int64) (*neighborhoodsv1.ParcelNeighborhood, error) {
	pn := &neighborhoodsv1.ParcelNeighborhood{}
	var from, to *time.Time
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT p.public_id::text, d.public_id::text, n.public_id::text,
			lower(pn.legal_valid_range), upper(pn.legal_valid_range), pn.system_updated_at
		FROM core.parcel_neighborhoods pn
		JOIN core.parcels p ON p.parcel_id = pn.parcel_id
		JOIN core.neighborhood_definitions d ON d.neighborhood_definition_id = pn.neighborhood_definition_id
		JOIN core.neighborhoods n ON n.neighborhood_id = pn.neighborhood_id
		WHERE pn.parcel_neighborhood_id = $1`, rowID).Scan(
		&pn.ParcelId, &pn.NeighborhoodDefinitionId, &pn.NeighborhoodId, &from, &to, &version)
	if err != nil {
		return nil, err
	}
	if from != nil {
		pn.LegalValidFrom = timestamppb.New(*from)
	}
	if to != nil {
		pn.LegalValidTo = timestamppb.New(*to)
	}
	pn.Etag = etag.Encode(etag.KindParcelNeighborhood, from, version)
	return pn, nil
}

// checkIDs checks each named ID is a UUID: pairs of field name and value.
func checkIDs(pairs ...string) error {
	for i := 0; i+1 < len(pairs); i += 2 {
		if err := checkUUID(pairs[i], pairs[i+1]); err != nil {
			return err
		}
	}
	return nil
}

// CreateParcelNeighborhood starts a parcel's timeline under the
// neighborhood's definition with one open row (spec, Assignments).
func (s *NeighborhoodServer) CreateParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.CreateParcelNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.CreateParcelNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_id", m.GetNeighborhoodId()); err != nil {
		return nil, err
	}
	if m.EffectiveFrom == nil {
		return nil, invalid("effective_from is required")
	}
	from := m.EffectiveFrom.AsTime()
	out, err := assignmentWrite(ctx, s, "CreateParcelNeighborhood", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*neighborhoodsv1.ParcelNeighborhood, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		nbhdID, defID, err := lockNeighborhood(ctx, tx, m.GetNeighborhoodId(), 0)
		if err != nil {
			return nil, err
		}
		rows, err := parcelNeighborhoods.in(defID).load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf(
				"parcel %s already has neighborhood rows under the definition: use ChangeParcelNeighborhood", m.GetParcelId()))
		}
		if err := checkParcelLife(ctx, tx, parcelID, &from, nil); err != nil {
			return nil, err
		}
		rowID, err := insertAssignment(ctx, tx, parcelID, nbhdID, defID, from, nil, traceID)
		if err != nil {
			return nil, err
		}
		return readParcelNeighborhood(ctx, tx, rowID)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.CreateParcelNeighborhoodResponse{ParcelNeighborhood: out}), nil
}

// CorrectParcelNeighborhood rewrites the neighborhood of the row at
// legal_as_of, keeping its bounds (spec, Assignments).
func (s *NeighborhoodServer) CorrectParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.CorrectParcelNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.CorrectParcelNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_definition_id", m.GetNeighborhoodDefinitionId(), "neighborhood_id", m.GetNeighborhoodId()); err != nil {
		return nil, err
	}
	at := legalTime(m.LegalAsOf, time.Now())
	out, err := assignmentWrite(ctx, s, "CorrectParcelNeighborhood", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*neighborhoodsv1.ParcelNeighborhood, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		defID, err := lockDefinition(ctx, tx, m.GetNeighborhoodDefinitionId())
		if err != nil {
			return nil, err
		}
		nbhdID, _, err := lockNeighborhood(ctx, tx, m.GetNeighborhoodId(), defID)
		if err != nil {
			return nil, err
		}
		tl := parcelNeighborhoods.in(defID)
		rows, err := tl.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		target := rowAt(rows, at)
		if target == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"parcel %s has no neighborhood row under the definition at %s", m.GetParcelId(), describeStart(&at)))
		}
		if err := tl.checkEtag(rows, m.Etag, target); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE core.parcel_neighborhoods SET neighborhood_id = $2, trace_id = $3
			WHERE parcel_neighborhood_id = $1`, target.id, nbhdID, traceID); err != nil {
			return nil, err
		}
		return readParcelNeighborhood(ctx, tx, target.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.CorrectParcelNeighborhoodResponse{ParcelNeighborhood: out}), nil
}

// ChangeParcelNeighborhood records a move to a neighborhood at
// effective_from: it splits the row containing it, or reopens the timeline
// up to the next row's start where none does (spec, Assignments).
func (s *NeighborhoodServer) ChangeParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.ChangeParcelNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.ChangeParcelNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_definition_id", m.GetNeighborhoodDefinitionId(), "neighborhood_id", m.GetNeighborhoodId()); err != nil {
		return nil, err
	}
	if m.EffectiveFrom == nil {
		return nil, invalid("effective_from is required")
	}
	at := m.EffectiveFrom.AsTime()
	out, err := assignmentWrite(ctx, s, "ChangeParcelNeighborhood", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*neighborhoodsv1.ParcelNeighborhood, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		defID, err := lockDefinition(ctx, tx, m.GetNeighborhoodDefinitionId())
		if err != nil {
			return nil, err
		}
		nbhdID, _, err := lockNeighborhood(ctx, tx, m.GetNeighborhoodId(), defID)
		if err != nil {
			return nil, err
		}
		tl := parcelNeighborhoods.in(defID)
		rows, err := tl.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if err := tl.checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}

		var to *time.Time
		if r != nil {
			if r.startsAt(&at) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
					"a row starts at %s, so nothing would be split: use CorrectParcelNeighborhood to rewrite it",
					describeStart(&at)))
			}
			to = r.to
			// Shrink R before inserting, so the rows never overlap.
			if err := tl.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
				return nil, err
			}
		} else {
			// Reopen: the new row adds legal time, which the parcel's life
			// must cover.
			to = nextStart(rows, at)
			if err := checkParcelLife(ctx, tx, parcelID, &at, to); err != nil {
				return nil, err
			}
		}
		rowID, err := insertAssignment(ctx, tx, parcelID, nbhdID, defID, at, to, traceID)
		if err != nil {
			return nil, err
		}
		return readParcelNeighborhood(ctx, tx, rowID)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.ChangeParcelNeighborhoodResponse{ParcelNeighborhood: out}), nil
}

// DeleteParcelNeighborhood deletes every row of a parcel's timeline under a
// definition. The etag's kind is checked and its row ignored, as VoidParty
// does (spec, Etags).
func (s *NeighborhoodServer) DeleteParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.DeleteParcelNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.DeleteParcelNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_definition_id", m.GetNeighborhoodDefinitionId()); err != nil {
		return nil, err
	}
	if m.Etag != nil {
		if _, _, err := etag.Decode(etag.KindParcelNeighborhood, *m.Etag); err != nil {
			return nil, invalid("etag is malformed, or is the etag of another kind of row")
		}
	}
	_, err := assignmentWrite(ctx, s, "DeleteParcelNeighborhood", req.Header(), m.GetParcelId(), func(tx pgx.Tx, _ string) (any, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		defID, err := lockDefinition(ctx, tx, m.GetNeighborhoodDefinitionId())
		if err != nil {
			return nil, err
		}
		tag, err := tx.Exec(ctx, `
			DELETE FROM core.parcel_neighborhoods WHERE parcel_id = $1 AND neighborhood_definition_id = $2`, parcelID, defID)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf(
				"parcel %s has no neighborhood rows under the definition", m.GetParcelId()))
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.DeleteParcelNeighborhoodResponse{}), nil
}

// lockTimeline locks the parcel and the definition, and loads the parcel's
// rows under it: the start of every write that only moves bounds.
func lockTimeline(ctx context.Context, tx pgx.Tx, parcel, definition string) (parcelID int64, tl timeline, rows []legalRow, err error) {
	if parcelID, err = lockParcel(ctx, tx, parcel); err != nil {
		return 0, tl, nil, err
	}
	defID, err := lockDefinition(ctx, tx, definition)
	if err != nil {
		return 0, tl, nil, err
	}
	tl = parcelNeighborhoods.in(defID)
	rows, err = tl.load(ctx, tx, parcelID)
	return parcelID, tl, rows, err
}

// RetireParcelNeighborhood ends the row containing effective_to there, as
// RetireAddress steps 1–3 and 5. Nothing depends on an assignment's legal
// time, so there is no referrer check (spec, Assignments).
func (s *NeighborhoodServer) RetireParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.RetireParcelNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.RetireParcelNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_definition_id", m.GetNeighborhoodDefinitionId()); err != nil {
		return nil, err
	}
	if m.EffectiveTo == nil {
		return nil, invalid("effective_to is required")
	}
	at := m.EffectiveTo.AsTime()
	out, err := assignmentWrite(ctx, s, "RetireParcelNeighborhood", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*neighborhoodsv1.ParcelNeighborhood, error) {
		_, tl, rows, err := lockTimeline(ctx, tx, m.GetParcelId(), m.GetNeighborhoodDefinitionId())
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if r == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"parcel %s has no row under the definition at %s: it is already retired, or hasn't begun",
				m.GetParcelId(), describeStart(&at)))
		}
		if err := tl.checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}
		if r.startsAt(&at) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"the row starting at %s would be empty: retire later, or remove that boundary", describeStart(&at)))
		}
		for i := range rows {
			if r.to != nil && rows[i].from != nil && !rows[i].from.Before(*r.to) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
					"a later row starts at %s: retire after it, or correct it first", describeStart(rows[i].from)))
			}
		}
		if err := tl.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
			return nil, err
		}
		return readParcelNeighborhood(ctx, tx, r.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.RetireParcelNeighborhoodResponse{ParcelNeighborhood: out}), nil
}

// MoveParcelNeighborhoodBoundary works as MoveAddressBoundary. Time a row
// gains must lie inside the parcel's life; time uncovered is never refused.
func (s *NeighborhoodServer) MoveParcelNeighborhoodBoundary(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.MoveParcelNeighborhoodBoundaryRequest],
) (*connect.Response[neighborhoodsv1.MoveParcelNeighborhoodBoundaryResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_definition_id", m.GetNeighborhoodDefinitionId()); err != nil {
		return nil, err
	}
	if m.Boundary == nil || m.MoveTo == nil {
		return nil, invalid("boundary and move_to are required")
	}
	b, to := m.Boundary.AsTime(), m.MoveTo.AsTime()
	if b.Equal(to) {
		return nil, invalid("move_to is the same as boundary")
	}
	out, err := assignmentWrite(ctx, s, "MoveParcelNeighborhoodBoundary", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) ([]*neighborhoodsv1.ParcelNeighborhood, error) {
		parcelID, tl, rows, err := lockTimeline(ctx, tx, m.GetParcelId(), m.GetNeighborhoodDefinitionId())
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
		if err := tl.checkEtag(rows, m.Etag, at.e, at.l); err != nil {
			return nil, err
		}
		if _, gainer, gained := moveEffects(at, b, to); gainer != nil {
			if err := checkParcelLife(ctx, tx, parcelID, gained.from, gained.to); err != nil {
				return nil, err
			}
		}
		moved, err := tl.moveBoundary(ctx, tx, at, b, to, traceID)
		if err != nil {
			return nil, err
		}
		var out []*neighborhoodsv1.ParcelNeighborhood
		for _, r := range moved {
			pn, err := readParcelNeighborhood(ctx, tx, r.id)
			if err != nil {
				return nil, err
			}
			out = append(out, pn)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.MoveParcelNeighborhoodBoundaryResponse{ParcelNeighborhoods: out}), nil
}

// RemoveParcelNeighborhoodBoundary works as RemoveAddressBoundary, with the
// time the kept row gains inside the parcel's life.
func (s *NeighborhoodServer) RemoveParcelNeighborhoodBoundary(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.RemoveParcelNeighborhoodBoundaryRequest],
) (*connect.Response[neighborhoodsv1.RemoveParcelNeighborhoodBoundaryResponse], error) {
	m := req.Msg
	if err := checkIDs("parcel_id", m.GetParcelId(), "neighborhood_definition_id", m.GetNeighborhoodDefinitionId()); err != nil {
		return nil, err
	}
	if m.Boundary == nil {
		return nil, invalid("boundary is required")
	}
	b := m.Boundary.AsTime()
	keep, err := asKeep(int32(m.GetKeep()))
	if err != nil {
		return nil, err
	}
	out, err := assignmentWrite(ctx, s, "RemoveParcelNeighborhoodBoundary", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*neighborhoodsv1.ParcelNeighborhood, error) {
		parcelID, tl, rows, err := lockTimeline(ctx, tx, m.GetParcelId(), m.GetNeighborhoodDefinitionId())
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		plan, err := planRemoval(at, b, keep,
			"the boundary is the timeline's first start, and a timeline needs a start: move it instead")
		if err != nil {
			return nil, err
		}
		if err := tl.checkEtag(rows, m.Etag, plan.kept); err != nil {
			return nil, err
		}
		if err := checkParcelLife(ctx, tx, parcelID, plan.gained.from, plan.gained.to); err != nil {
			return nil, err
		}
		kept, err := tl.remove(ctx, tx, plan, traceID)
		if err != nil {
			return nil, err
		}
		return readParcelNeighborhood(ctx, tx, kept.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.RemoveParcelNeighborhoodBoundaryResponse{ParcelNeighborhood: out}), nil
}

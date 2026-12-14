package main

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/civil-labs/civil-os/internal/etag"
	partiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
)

// RetireParty records that the party stopped existing at effective_to, by
// ending the row containing it there. It's refused while the party owns
// something, or is named in a transfer, at or after effective_to
// (docs/archive/party-writes/spec.md, Retire and void).
func (s *PartyServer) RetireParty(
	ctx context.Context,
	req *connect.Request[partiesv1.RetirePartyRequest],
) (*connect.Response[partiesv1.RetirePartyResponse], error) {
	m := req.Msg
	if m.EffectiveTo == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_to is required"))
	}
	at := m.EffectiveTo.AsTime()
	out, err := partyWrite(ctx, s, "RetireParty", req.Header(), m.GetPartyId(), func(tx pgx.Tx, traceID string) (*partiesv1.Party, error) {
		partyID, err := lockParty(ctx, tx, m.GetPartyId())
		if err != nil {
			return nil, err
		}
		rows, err := partyTimeline.load(ctx, tx, partyID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if r == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"party %s has no legal row at %s: it is already retired, or hasn't begun",
				m.GetPartyId(), describeStart(&at)))
		}
		if err := partyTimeline.checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}
		if r.startsAt(&at) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"the row starting at %s would be empty: retire later, or remove that boundary", describeStart(&at)))
		}
		if later := nextStart(rows, at); later != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"a later row starts at %s: retire after it, or correct it first", describeStart(later)))
		}
		if err := checkPartyBlockers(ctx, tx, partyID, m.GetPartyId(), interval{from: &at}, "retire"); err != nil {
			return nil, err
		}
		if err := partyTimeline.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
			return nil, err
		}
		retired := *r
		retired.to = &at
		return readParty(ctx, tx, partyID, insideRow(retired))
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&partiesv1.RetirePartyResponse{Party: out}), nil
}

// VoidParty marks the party voided: it never existed. Its rows stay as they
// are and are hidden with it. It's refused while ownership of a record that
// isn't voided, or any transfer, names the party. The etag's kind is
// checked, but not its row, since voiding acts on the whole party.
func (s *PartyServer) VoidParty(
	ctx context.Context,
	req *connect.Request[partiesv1.VoidPartyRequest],
) (*connect.Response[partiesv1.VoidPartyResponse], error) {
	m := req.Msg
	if m.Etag != nil {
		if _, _, err := etag.Decode(etag.KindPartyAttributes, *m.Etag); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("etag is malformed, or is the etag of another kind of row"))
		}
	}
	_, err := partyWrite(ctx, s, "VoidParty", req.Header(), m.GetPartyId(), func(tx pgx.Tx, traceID string) (any, error) {
		partyID, err := lockParty(ctx, tx, m.GetPartyId())
		if err != nil {
			return nil, err
		}
		if err := checkPartyBlockers(ctx, tx, partyID, m.GetPartyId(), interval{}, "void"); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `
			UPDATE core.parties SET is_voided = true, voided_at = now(), trace_id = $2
			WHERE party_id = $1`, partyID, traceID)
		return nil, err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&partiesv1.VoidPartyResponse{}), nil
}

// MovePartyBoundary corrects where a boundary was recorded: every row
// meeting at it moves to move_to. A move that uncovers legal time is
// refused while the party owns something or is named in a transfer then,
// and a row that gains time must have its mailing address over it.
func (s *PartyServer) MovePartyBoundary(
	ctx context.Context,
	req *connect.Request[partiesv1.MovePartyBoundaryRequest],
) (*connect.Response[partiesv1.MovePartyBoundaryResponse], error) {
	m := req.Msg
	b, to, err := boundaryTimes(m.Boundary, m.MoveTo, m.Boundary != nil, m.MoveTo != nil)
	if err != nil {
		return nil, err
	}
	var out []*partiesv1.Party
	_, err = partyWrite(ctx, s, "MovePartyBoundary", req.Header(), m.GetPartyId(), func(tx pgx.Tx, traceID string) (any, error) {
		partyID, err := lockParty(ctx, tx, m.GetPartyId())
		if err != nil {
			return nil, err
		}
		rows, err := partyTimeline.load(ctx, tx, partyID)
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
		if err := partyTimeline.checkEtag(rows, m.Etag, at.e, at.l); err != nil {
			return nil, err
		}
		lost, gainer, gained := moveEffects(at, b, to)
		if lost != nil {
			if err := checkPartyBlockers(ctx, tx, partyID, m.GetPartyId(), *lost, "move the boundary of"); err != nil {
				return nil, err
			}
		}
		if gainer != nil {
			a, err := loadPartyAttrs(ctx, tx, gainer.id)
			if err != nil {
				return nil, err
			}
			if err := checkPartyAddress(ctx, tx, a, gained.from, gained.to); err != nil {
				return nil, err
			}
		}
		moved, err := partyTimeline.moveBoundary(ctx, tx, at, b, to, traceID)
		if err != nil {
			return nil, err
		}
		for _, r := range moved {
			p, err := readParty(ctx, tx, partyID, insideRow(r))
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
	return connect.NewResponse(&partiesv1.MovePartyBoundaryResponse{Parties: out}), nil
}

// RemovePartyBoundary corrects a boundary that was never real: the rows
// meeting there merge, a retirement is undone, or a gap is closed. It never
// uncovers legal time, so there's no ownership check; the row that grows
// must have its mailing address over the time it gains.
func (s *PartyServer) RemovePartyBoundary(
	ctx context.Context,
	req *connect.Request[partiesv1.RemovePartyBoundaryRequest],
) (*connect.Response[partiesv1.RemovePartyBoundaryResponse], error) {
	m := req.Msg
	if m.Boundary == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("boundary is required"))
	}
	b := m.Boundary.AsTime()
	keep, err := asKeep(int32(m.GetKeep()))
	if err != nil {
		return nil, err
	}
	out, err := partyWrite(ctx, s, "RemovePartyBoundary", req.Header(), m.GetPartyId(), func(tx pgx.Tx, traceID string) (*partiesv1.Party, error) {
		partyID, err := lockParty(ctx, tx, m.GetPartyId())
		if err != nil {
			return nil, err
		}
		rows, err := partyTimeline.load(ctx, tx, partyID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		plan, err := planRemoval(at, b, keep,
			"the boundary is the party's first start, and a party needs a start: move it instead")
		if err != nil {
			return nil, err
		}
		if err := partyTimeline.checkEtag(rows, m.Etag, plan.kept); err != nil {
			return nil, err
		}
		a, err := loadPartyAttrs(ctx, tx, plan.kept.id)
		if err != nil {
			return nil, err
		}
		if err := checkPartyAddress(ctx, tx, a, plan.gained.from, plan.gained.to); err != nil {
			return nil, err
		}
		kept, err := partyTimeline.remove(ctx, tx, plan, traceID)
		if err != nil {
			return nil, err
		}
		return readParty(ctx, tx, partyID, insideRow(kept))
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&partiesv1.RemovePartyBoundaryResponse{Party: out}), nil
}

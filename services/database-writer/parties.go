package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	partiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
	"github.com/civil-labs/civil-os/internal/partyrow"
)

// PartyServer implements PartiesWriteService (docs/archive/party-writes/spec.md).
// Every write runs in one transaction that first locks the party's identity
// row, so writes to one party are serialized, and sets trace_id on every row
// it writes. Messages and log lines name a party by its public_id only,
// never by its name or address (spec, Decisions: Personal data).
type PartyServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

// partyTimeline is a party's attribute rows.
var partyTimeline = timeline{
	table: "core.party_attributes",
	rowID: "party_attribute_id",
	owner: "party_id",
	kind:  etag.KindPartyAttributes,
}

// maxPartyNameLen is the longest name, in characters, after trimming.
const maxPartyNameLen = 500

// partyPaths are the PartyFields paths a mask may name.
var partyPaths = []string{"name", "mailing_address_id"}

// partyAttrs are the stored values of one attribute row. addressID is nil
// when the mailing address is unknown; addressPublicID is kept for messages.
type partyAttrs struct {
	name            string
	addressID       *int64
	addressPublicID string
}

// partyWrite runs fn in a transaction for one party write, through inTx.
func partyWrite[T any](
	ctx context.Context,
	s *PartyServer,
	rpc string,
	header interface{ Get(string) string },
	partyID string,
	fn func(tx pgx.Tx, traceID string) (T, error),
) (T, error) {
	return inTx(ctx, s.db, s.logger, "party", rpc, header, "party_id", partyID, fn)
}

// lockParty locks the identity row of a non-voided party and returns its
// internal ID. An unknown or voided party is NotFound.
func lockParty(ctx context.Context, tx pgx.Tx, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT party_id FROM core.parties WHERE public_id = $1::uuid AND NOT is_voided FOR UPDATE`,
		publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeNotFound, fmt.Errorf("party %s not found", publicID))
	}
	return id, err
}

// loadPartyAttrs reads the stored values of one attribute row.
func loadPartyAttrs(ctx context.Context, tx pgx.Tx, rowID int64) (partyAttrs, error) {
	var a partyAttrs
	var addressPublicID *string
	err := tx.QueryRow(ctx, `
		SELECT pa.name, pa.address_id, a.public_id::text
		FROM core.party_attributes pa
		LEFT JOIN core.addresses a ON a.address_id = pa.address_id
		WHERE pa.party_attribute_id = $1`, rowID).Scan(&a.name, &a.addressID, &addressPublicID)
	if addressPublicID != nil {
		a.addressPublicID = *addressPublicID
	}
	return a, err
}

// applyPartyFields returns base with each path set from f. name is trimmed,
// and can't be unset or empty (InvalidArgument). A masked, unset
// mailing_address_id clears it; a set one must name a live address, which
// is locked FOR KEY SHARE (lockLiveAddress).
func applyPartyFields(ctx context.Context, tx pgx.Tx, base partyAttrs, f *partiesv1.PartyFields, paths []string) (partyAttrs, error) {
	a := base
	for _, p := range paths {
		switch p {
		case "name":
			if f.Name == nil {
				return a, connect.NewError(connect.CodeInvalidArgument, errors.New("name is required, and can't be cleared"))
			}
			name := strings.TrimSpace(*f.Name)
			if n := utf8.RuneCountInString(name); n < 1 || n > maxPartyNameLen {
				return a, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(
					"name must be 1 to %d characters, not counting leading and trailing whitespace", maxPartyNameLen))
			}
			a.name = name
		case "mailing_address_id":
			a.addressID, a.addressPublicID = nil, ""
			if f.MailingAddressId != nil {
				id, err := lockLiveAddress(ctx, tx, "mailing_address_id", *f.MailingAddressId)
				if err != nil {
					return a, err
				}
				a.addressID, a.addressPublicID = &id, *f.MailingAddressId
			}
		}
	}
	return a, nil
}

// checkPartyAddress fails a write that would have the party's row refer to
// its mailing address over [from, to) where the address doesn't exist
// (docs/archive/party-writes/spec.md, References). A row with no address isn't
// checked.
func checkPartyAddress(ctx context.Context, tx pgx.Tx, a partyAttrs, from, to *time.Time) error {
	if a.addressID == nil {
		return nil
	}
	return checkAddressCovers(ctx, tx, *a.addressID, a.addressPublicID, "party", from, to)
}

// insertPartyAttrs inserts an attribute row over [from, to) (to nil: open)
// and returns its ID.
func insertPartyAttrs(ctx context.Context, tx pgx.Tx, partyID int64, a partyAttrs, from time.Time, to *time.Time, traceID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO core.party_attributes (party_id, legal_valid_range, name, address_id, trace_id)
		VALUES ($1, tstzrange($2, $3, '[)'), $4, $5, $6)
		RETURNING party_attribute_id`,
		partyID, from, to, a.name, a.addressID, traceID).Scan(&id)
	return id, err
}

// updatePartyAttrs rewrites an attribute row's values in place. Its legal
// range is untouched; the history trigger keeps the old version.
func updatePartyAttrs(ctx context.Context, tx pgx.Tx, rowID int64, a partyAttrs, traceID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE core.party_attributes SET name = $2, address_id = $3, trace_id = $4
		WHERE party_attribute_id = $1`, rowID, a.name, a.addressID, traceID)
	return err
}

// readParty reads party partyID as of legal time at, as a read would return
// it.
func readParty(ctx context.Context, tx pgx.Tx, partyID int64, at time.Time) (*partiesv1.Party, error) {
	return partyrow.Scan(tx.QueryRow(ctx, `
		SELECT `+partyrow.Columns+`
		FROM core.parties pt`+partyrow.Joins+`
		WHERE pt.party_id = $2`, at, partyID))
}

// CreateParty inserts a party with one open attribute row from
// effective_from. name is required; an unset mailing address is unknown.
func (s *PartyServer) CreateParty(
	ctx context.Context,
	req *connect.Request[partiesv1.CreatePartyRequest],
) (*connect.Response[partiesv1.CreatePartyResponse], error) {
	m := req.Msg
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	f := m.GetFields()
	if f == nil {
		f = &partiesv1.PartyFields{}
	}
	from := m.EffectiveFrom.AsTime()
	out, err := partyWrite(ctx, s, "CreateParty", req.Header(), "", func(tx pgx.Tx, traceID string) (*partiesv1.Party, error) {
		a, err := applyPartyFields(ctx, tx, partyAttrs{}, f, partyPaths)
		if err != nil {
			return nil, err
		}
		if err := checkPartyAddress(ctx, tx, a, &from, nil); err != nil {
			return nil, err
		}

		var partyID int64
		err = tx.QueryRow(ctx,
			`INSERT INTO core.parties (legacy_id, trace_id) VALUES ($1, $2) RETURNING party_id`,
			m.LegacyId, traceID).Scan(&partyID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == "idx_parties_legacy_id" {
			return nil, connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("legacy_id %q is already in use", m.GetLegacyId()))
		}
		if err != nil {
			return nil, err
		}
		if _, err := insertPartyAttrs(ctx, tx, partyID, a, from, nil, traceID); err != nil {
			return nil, err
		}
		return readParty(ctx, tx, partyID, from)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&partiesv1.CreatePartyResponse{Party: out}), nil
}

// CorrectParty rewrites, in place, the masked fields of the attribute row
// containing legal_as_of (default now). Its legal bounds don't change.
func (s *PartyServer) CorrectParty(
	ctx context.Context,
	req *connect.Request[partiesv1.CorrectPartyRequest],
) (*connect.Response[partiesv1.CorrectPartyResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	if err := checkMaskPaths(paths, partyPaths, "PartyFields"); err != nil {
		return nil, err
	}
	f := m.GetFields()
	if f == nil {
		f = &partiesv1.PartyFields{}
	}
	at := legalTime(m.LegalAsOf, time.Now())
	out, err := partyWrite(ctx, s, "CorrectParty", req.Header(), m.GetPartyId(), func(tx pgx.Tx, traceID string) (*partiesv1.Party, error) {
		partyID, err := lockParty(ctx, tx, m.GetPartyId())
		if err != nil {
			return nil, err
		}
		rows, err := partyTimeline.load(ctx, tx, partyID)
		if err != nil {
			return nil, err
		}
		target := rowAt(rows, at)
		if target == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"party %s has no legal row at %s", m.GetPartyId(), describeStart(&at)))
		}
		if err := partyTimeline.checkEtag(rows, m.Etag, target); err != nil {
			return nil, err
		}
		base, err := loadPartyAttrs(ctx, tx, target.id)
		if err != nil {
			return nil, err
		}
		a, err := applyPartyFields(ctx, tx, base, f, paths)
		if err != nil {
			return nil, err
		}
		// An address the write sets must exist over the whole row.
		if slices.Contains(paths, "mailing_address_id") {
			if err := checkPartyAddress(ctx, tx, a, target.from, target.to); err != nil {
				return nil, err
			}
		}
		if err := updatePartyAttrs(ctx, tx, target.id, a, traceID); err != nil {
			return nil, err
		}
		return readParty(ctx, tx, partyID, readTime(*target, at))
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&partiesv1.CorrectPartyResponse{Party: out}), nil
}

// ChangeParty records that the masked fields took new values at
// effective_from. It splits the attribute row containing it, or reopens the
// party where no row does (docs/archive/party-writes/spec.md, Attribute writes).
func (s *PartyServer) ChangeParty(
	ctx context.Context,
	req *connect.Request[partiesv1.ChangePartyRequest],
) (*connect.Response[partiesv1.ChangePartyResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	if err := checkMaskPaths(paths, partyPaths, "PartyFields"); err != nil {
		return nil, err
	}
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	f := m.GetFields()
	if f == nil {
		f = &partiesv1.PartyFields{}
	}
	at := m.EffectiveFrom.AsTime()
	out, err := partyWrite(ctx, s, "ChangeParty", req.Header(), m.GetPartyId(), func(tx pgx.Tx, traceID string) (*partiesv1.Party, error) {
		partyID, err := lockParty(ctx, tx, m.GetPartyId())
		if err != nil {
			return nil, err
		}
		rows, err := partyTimeline.load(ctx, tx, partyID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if err := partyTimeline.checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}

		var base partyAttrs
		var to *time.Time
		if r != nil {
			if r.startsAt(&at) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
					"a row starts at %s, so nothing would be split: use CorrectParty to rewrite it",
					describeStart(&at)))
			}
			if base, err = loadPartyAttrs(ctx, tx, r.id); err != nil {
				return nil, err
			}
			to = r.to
			// Shrink R before inserting, so the rows never overlap.
			if err := partyTimeline.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
				return nil, err
			}
		} else {
			// Reopen: a row up to the next one's start, copying nothing, so
			// an unmasked address is unknown.
			if !slices.Contains(paths, "name") {
				return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(
					"no row contains %s, so this change reopens the party and copies nothing: update_mask must name name",
					describeStart(&at)))
			}
			to = nextStart(rows, at)
		}
		a, err := applyPartyFields(ctx, tx, base, f, paths)
		if err != nil {
			return nil, err
		}
		// An address the write sets must exist over the whole new row. A
		// split copies an address that already covered it, and a reopening
		// change, the only one that adds legal time, copies none.
		if slices.Contains(paths, "mailing_address_id") {
			if err := checkPartyAddress(ctx, tx, a, &at, to); err != nil {
				return nil, err
			}
		}
		if _, err := insertPartyAttrs(ctx, tx, partyID, a, at, to, traceID); err != nil {
			return nil, err
		}
		return readParty(ctx, tx, partyID, at)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&partiesv1.ChangePartyResponse{Party: out}), nil
}

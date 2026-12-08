package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	"github.com/civil-labs/civil-os/internal/parcelrow"
)

// ParcelServer implements ParcelsWriteService (docs/archive/parcel-writes/spec.md).
// Every write runs in one transaction that first locks the parcel's
// identity row, so writes to one parcel are serialized, and sets trace_id on
// every row it writes.
type ParcelServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

// A parcel's facts are on two legal timelines, each with its own etag.
var (
	parcelAttributes = timeline{
		table: "core.parcel_attributes",
		rowID: "parcel_attribute_id",
		owner: "parcel_id",
		kind:  etag.KindParcelAttributes,
	}
	parcelGeometry = timeline{
		table: "geo.parcel_geometry",
		rowID: "parcel_geometry_id",
		owner: "parcel_id",
		kind:  etag.KindParcelGeometry,
	}
)

// parcelWrite runs fn in a transaction for one parcel write, through inTx.
func parcelWrite[T any](
	ctx context.Context,
	s *ParcelServer,
	rpc string,
	header interface{ Get(string) string },
	parcelID string,
	fn func(tx pgx.Tx, traceID string) (T, error),
) (T, error) {
	return inTx(ctx, s.db, s.logger, "parcel", rpc, header, "parcel_id", parcelID, fn)
}

// lockParcel locks the identity row of a non-voided parcel and returns its
// internal ID. An unknown or voided parcel is NotFound.
func lockParcel(ctx context.Context, tx pgx.Tx, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT parcel_id FROM core.parcels WHERE public_id = $1::uuid AND NOT is_voided FOR UPDATE`,
		publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeNotFound, fmt.Errorf("parcel %s not found", publicID))
	}
	return id, err
}

// parcelAttrs are the stored values of one attribute row, in metres.
// addressPublicID is kept for messages.
type parcelAttrs struct {
	addressID, landUseID       *int64
	addressPublicID            string
	areaSqM, frontageM, depthM *float64
	properties                 *string
}

// parcelPaths are the ParcelFields paths a mask may name.
var parcelPaths = []string{"address_id", "land_use_id", "land_area_sq_ft", "frontage_ft", "depth_ft", "properties"}

// checkMaskPaths validates an update mask: required, non-empty, and naming
// only paths in writable, of the message what.
func checkMaskPaths(paths, writable []string, what string) error {
	if len(paths) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("update_mask must name at least one field"))
	}
	for _, p := range paths {
		if !slices.Contains(writable, p) {
			return connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("update_mask path %q is not a %s field", p, what))
		}
	}
	return nil
}

// loadParcelAttrs reads the stored values of one attribute row.
func loadParcelAttrs(ctx context.Context, tx pgx.Tx, rowID int64) (parcelAttrs, error) {
	var a parcelAttrs
	var addressID, landUseID int64
	err := tx.QueryRow(ctx, `
		SELECT pa.address_id, a.public_id::text, pa.land_use_id, pa.land_area_sq_m, pa.frontage_m, pa.depth_m, pa.properties::text
		FROM core.parcel_attributes pa
		JOIN core.addresses a ON a.address_id = pa.address_id
		WHERE pa.parcel_attribute_id = $1`, rowID).Scan(
		&addressID, &a.addressPublicID, &landUseID, &a.areaSqM, &a.frontageM, &a.depthM, &a.properties)
	a.addressID, a.landUseID = &addressID, &landUseID
	return a, err
}

// applyParcelFields returns base with each path set from f, in storage
// units. A masked, unset field clears, except address_id and land_use_id,
// which can't be null (InvalidArgument), and land_area_sq_ft, which is then
// to be computed (computeArea). The address is locked FOR KEY SHARE, so it
// can't be retired or voided while this write runs
// (docs/archive/parcel-writes/plan.md, finding 5).
func applyParcelFields(ctx context.Context, tx pgx.Tx, base parcelAttrs, f *parcelsv1.ParcelFields, paths []string) (a parcelAttrs, computeArea bool, err error) {
	a = base
	for _, p := range paths {
		switch p {
		case "address_id":
			if f.AddressId == nil {
				return a, false, connect.NewError(connect.CodeInvalidArgument, errors.New("address_id is required"))
			}
			var id int64
			err := tx.QueryRow(ctx,
				`SELECT address_id FROM core.addresses WHERE public_id = $1::uuid AND NOT is_voided FOR KEY SHARE`,
				*f.AddressId).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return a, false, connect.NewError(connect.CodeInvalidArgument,
					fmt.Errorf("address_id %s not found, or voided", *f.AddressId))
			}
			if err != nil {
				return a, false, err
			}
			a.addressID, a.addressPublicID = &id, *f.AddressId
		case "land_use_id":
			if f.LandUseId == nil {
				return a, false, connect.NewError(connect.CodeInvalidArgument, errors.New("land_use_id is required"))
			}
			id, err := lookupID(ctx, tx, `SELECT land_use_id FROM core.land_uses WHERE public_id = $1::uuid`, *f.LandUseId, "land_use_id")
			if err != nil {
				return a, false, err
			}
			a.landUseID = &id
		case "land_area_sq_ft":
			if f.LandAreaSqFt == nil {
				computeArea = true
				a.areaSqM = nil
				continue
			}
			if a.areaSqM, err = convertNonNegative("land_area_sq_ft", f.LandAreaSqFt, parcelrow.SquareFeetPerSquareMeter); err != nil {
				return a, false, connect.NewError(connect.CodeInvalidArgument, err)
			}
		case "frontage_ft":
			if a.frontageM, err = convertNonNegative("frontage_ft", f.FrontageFt, parcelrow.FeetPerMeter); err != nil {
				return a, false, connect.NewError(connect.CodeInvalidArgument, err)
			}
		case "depth_ft":
			if a.depthM, err = convertNonNegative("depth_ft", f.DepthFt, parcelrow.FeetPerMeter); err != nil {
				return a, false, connect.NewError(connect.CodeInvalidArgument, err)
			}
		case "properties":
			if f.Properties != nil && !isJSONObject(*f.Properties) {
				return a, false, connect.NewError(connect.CodeInvalidArgument, errors.New("properties must be a JSON object"))
			}
			a.properties = f.Properties
		}
	}
	return a, computeArea, nil
}

func isJSONObject(s string) bool {
	var obj map[string]any
	return json.Unmarshal([]byte(s), &obj) == nil && obj != nil
}

func convertNonNegative(field string, value *float64, unitsPerStorageUnit float64) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return nil, fmt.Errorf("%s must be a finite, non-negative number", field)
	}
	converted := *value / unitsPerStorageUnit
	return &converted, nil
}

// checkAddressCovers fails a write that would have the parcel refer to its
// address at a legal time the address doesn't exist: the address's rows
// must cover [from, to) with no gap (docs/archive/parcel-writes/spec.md, References).
// The plan's finding 9 says when it runs.
func checkAddressCovers(ctx context.Context, tx pgx.Tx, a parcelAttrs, from, to *time.Time) error {
	rows, err := addressTimeline.load(ctx, tx, *a.addressID)
	if err != nil {
		return err
	}
	if gap := uncovered(rows, from, to); gap != nil {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"address %s doesn't exist over %s, which the parcel's row would refer to it for", a.addressPublicID, gap))
	}
	return nil
}

// landArea is the spheroidal area, in square metres, of the parcel's
// geometry row containing at, or nil when there is none
// (docs/archive/parcel-writes/spec.md, Land area).
func landArea(ctx context.Context, tx pgx.Tx, parcelID int64, at time.Time) (*float64, error) {
	var area float64
	err := tx.QueryRow(ctx, `
		SELECT extensions.ST_Area(geom_web::extensions.geography)
		FROM geo.parcel_geometry
		WHERE parcel_id = $1 AND legal_valid_range @> $2::timestamptz`, parcelID, at).Scan(&area)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &area, nil
}

const parcelAttrColumns = `address_id, land_use_id, land_area_sq_m, frontage_m, depth_m, properties, trace_id`

func parcelAttrValues(a parcelAttrs, traceID string) []any {
	return []any{a.addressID, a.landUseID, a.areaSqM, a.frontageM, a.depthM, a.properties, traceID}
}

// insertParcelAttrs inserts an attribute row over [from, to) (to nil: open)
// and returns its ID.
func insertParcelAttrs(ctx context.Context, tx pgx.Tx, parcelID int64, a parcelAttrs, from time.Time, to *time.Time, traceID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO core.parcel_attributes (parcel_id, legal_valid_range, `+parcelAttrColumns+`)
		VALUES ($1, tstzrange($2, $3, '[)'), $4, $5, $6, $7, $8, $9::jsonb, $10)
		RETURNING parcel_attribute_id`,
		append([]any{parcelID, from, to}, parcelAttrValues(a, traceID)...)...).Scan(&id)
	return id, err
}

// updateParcelAttrs rewrites an attribute row's values in place. Its legal
// range is untouched; the history trigger keeps the old version.
func updateParcelAttrs(ctx context.Context, tx pgx.Tx, rowID int64, a parcelAttrs, traceID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE core.parcel_attributes
		SET address_id = $2, land_use_id = $3, land_area_sq_m = $4, frontage_m = $5, depth_m = $6,
		    properties = $7::jsonb, trace_id = $8
		WHERE parcel_attribute_id = $1`,
		append([]any{rowID}, parcelAttrValues(a, traceID)...)...)
	return err
}

// readParcel reads parcel parcelID as of legal time at, as a read would
// return it. A write's ParcelDetails has no valuation or neighborhood
// (docs/archive/parcel-writes/spec.md, Messages).
func readParcel(ctx context.Context, tx pgx.Tx, parcelID int64, at time.Time) (*parcelsv1.ParcelDetails, error) {
	var d parcelrow.Details
	err := tx.QueryRow(ctx, `
		WITH matched_parcels AS (SELECT $4::bigint AS parcel_id)
		SELECT `+parcelrow.DetailsColumns+`
		FROM matched_parcels mp
		JOIN core.parcels p ON mp.parcel_id = p.parcel_id`+parcelrow.DetailsJoins,
		at, (*string)(nil), (*string)(nil), parcelID).Scan(d.Dest()...)
	if err != nil {
		return nil, err
	}
	return d.Build(), nil
}

// readTime is a time inside a written row: its start, or for a row
// unbounded below, the request's legal time.
func readTime(r legalRow, requested time.Time) time.Time {
	if r.from != nil {
		return *r.from
	}
	return requested
}

// readGeometry reads one geometry row back as a read would return it.
func readGeometry(ctx context.Context, tx pgx.Tx, rowID int64) (*parcelsv1.ParcelGeometry, error) {
	return parcelrow.ScanGeometry(tx.QueryRow(ctx, `
		SELECT `+parcelrow.GeometryColumns+`
		FROM geo.parcel_geometry pg
		JOIN core.parcels p ON p.parcel_id = pg.parcel_id
		WHERE pg.parcel_geometry_id = $1`, rowID))
}

// CreateParcel inserts a parcel with one open attribute row from
// effective_from and, when geometry is sent, one geometry row over the same
// range with a new feature_id.
func (s *ParcelServer) CreateParcel(
	ctx context.Context,
	req *connect.Request[parcelsv1.CreateParcelRequest],
) (*connect.Response[parcelsv1.CreateParcelResponse], error) {
	m := req.Msg
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	f := m.GetFields()
	if f == nil {
		f = &parcelsv1.ParcelFields{}
	}
	g := m.GetGeometry()
	if g != nil {
		// A create sets every path: web_geometry is required, and the legal
		// shape and its SRID come together.
		if err := checkGeometryMask(geometryPaths, g); err != nil {
			return nil, err
		}
		if err := validateGeometry(ctx, s.db, g, geometryPaths); err != nil {
			return nil, err
		}
	}
	from := m.EffectiveFrom.AsTime()
	res := &parcelsv1.CreateParcelResponse{}
	_, err := parcelWrite(ctx, s, "CreateParcel", req.Header(), "", func(tx pgx.Tx, traceID string) (any, error) {
		a, computeArea, err := applyParcelFields(ctx, tx, parcelAttrs{}, f, parcelPaths)
		if err != nil {
			return nil, err
		}
		if err := checkAddressCovers(ctx, tx, a, &from, nil); err != nil {
			return nil, err
		}

		var parcelID int64
		err = tx.QueryRow(ctx,
			`INSERT INTO core.parcels (legacy_id, trace_id) VALUES ($1, $2) RETURNING parcel_id`,
			m.LegacyId, traceID).Scan(&parcelID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == "idx_parcels_legacy_id" {
			return nil, connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("legacy_id %q is already in use", m.GetLegacyId()))
		}
		if err != nil {
			return nil, err
		}

		var geomRowID int64
		if g != nil {
			if geomRowID, err = insertGeometry(ctx, tx, parcelID, g, nil, from, nil, traceID); err != nil {
				return nil, err
			}
			if computeArea {
				if a.areaSqM, err = landArea(ctx, tx, parcelID, from); err != nil {
					return nil, err
				}
			}
		}
		if _, err := insertParcelAttrs(ctx, tx, parcelID, a, from, nil, traceID); err != nil {
			return nil, err
		}
		if res.Parcel, err = readParcel(ctx, tx, parcelID, from); err != nil {
			return nil, err
		}
		if g != nil {
			if res.Geometry, err = readGeometry(ctx, tx, geomRowID); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

// CorrectParcel rewrites, in place, the masked fields of the attribute row
// containing legal_as_of (default now). Its legal bounds don't change.
func (s *ParcelServer) CorrectParcel(
	ctx context.Context,
	req *connect.Request[parcelsv1.CorrectParcelRequest],
) (*connect.Response[parcelsv1.CorrectParcelResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	if err := checkMaskPaths(paths, parcelPaths, "ParcelFields"); err != nil {
		return nil, err
	}
	f := m.GetFields()
	if f == nil {
		f = &parcelsv1.ParcelFields{}
	}
	at := legalTime(m.LegalAsOf, time.Now())
	out, err := parcelWrite(ctx, s, "CorrectParcel", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelDetails, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelAttributes.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		target := rowAt(rows, at)
		if target == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"parcel %s has no attribute row at %s", m.GetParcelId(), describeStart(&at)))
		}
		if err := parcelAttributes.checkEtag(rows, m.Etag, target); err != nil {
			return nil, err
		}
		base, err := loadParcelAttrs(ctx, tx, target.id)
		if err != nil {
			return nil, err
		}
		a, computeArea, err := applyParcelFields(ctx, tx, base, f, paths)
		if err != nil {
			return nil, err
		}
		// A new address must exist over the whole row (finding 9).
		if slices.Contains(paths, "address_id") {
			if err := checkAddressCovers(ctx, tx, a, target.from, target.to); err != nil {
				return nil, err
			}
		}
		if computeArea {
			if a.areaSqM, err = landArea(ctx, tx, parcelID, at); err != nil {
				return nil, err
			}
		}
		if err := updateParcelAttrs(ctx, tx, target.id, a, traceID); err != nil {
			return nil, err
		}
		return readParcel(ctx, tx, parcelID, readTime(*target, at))
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.CorrectParcelResponse{Parcel: out}), nil
}

// CorrectParcelGeometry rewrites, in place, the masked fields of the
// geometry row containing legal_as_of (default now). Its legal bounds and
// feature_id don't change, and the parcel's attributes aren't touched.
func (s *ParcelServer) CorrectParcelGeometry(
	ctx context.Context,
	req *connect.Request[parcelsv1.CorrectParcelGeometryRequest],
) (*connect.Response[parcelsv1.CorrectParcelGeometryResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	g := m.GetFields()
	if g == nil {
		g = &parcelsv1.ParcelGeometryFields{}
	}
	if err := checkGeometryMask(paths, g); err != nil {
		return nil, err
	}
	if err := validateGeometry(ctx, s.db, g, paths); err != nil {
		return nil, err
	}
	at := legalTime(m.LegalAsOf, time.Now())
	out, err := parcelWrite(ctx, s, "CorrectParcelGeometry", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelGeometry, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelGeometry.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		target := rowAt(rows, at)
		if target == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"parcel %s has no geometry row at %s", m.GetParcelId(), describeStart(&at)))
		}
		if err := parcelGeometry.checkEtag(rows, m.Etag, target); err != nil {
			return nil, err
		}
		if err := updateGeometry(ctx, tx, target.id, g, paths, traceID); err != nil {
			return nil, err
		}
		return readGeometry(ctx, tx, target.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.CorrectParcelGeometryResponse{Geometry: out}), nil
}

// nextStart is the start of the first row starting after t, or nil.
func nextStart(rows []legalRow, t time.Time) *time.Time {
	for i := range rows {
		if rows[i].from != nil && rows[i].from.After(t) {
			return rows[i].from
		}
	}
	return nil
}

// ChangeParcel records that the masked fields took new values at
// effective_from. It splits the attribute row containing it, or reopens the
// parcel where no row does (docs/archive/parcel-writes/spec.md, Attribute writes).
func (s *ParcelServer) ChangeParcel(
	ctx context.Context,
	req *connect.Request[parcelsv1.ChangeParcelRequest],
) (*connect.Response[parcelsv1.ChangeParcelResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	if err := checkMaskPaths(paths, parcelPaths, "ParcelFields"); err != nil {
		return nil, err
	}
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	f := m.GetFields()
	if f == nil {
		f = &parcelsv1.ParcelFields{}
	}
	at := m.EffectiveFrom.AsTime()
	out, err := parcelWrite(ctx, s, "ChangeParcel", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelDetails, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelAttributes.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if err := parcelAttributes.checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}

		var base parcelAttrs
		var to *time.Time
		if r != nil {
			if r.startsAt(&at) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
					"a row starts at %s, so nothing would be split: use CorrectParcel to rewrite it",
					describeStart(&at)))
			}
			if base, err = loadParcelAttrs(ctx, tx, r.id); err != nil {
				return nil, err
			}
			to = r.to
			// Shrink R before inserting, so the rows never overlap.
			if err := parcelAttributes.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
				return nil, err
			}
		} else {
			// Reopen: a row up to the next one's start, copying nothing.
			if !slices.Contains(paths, "address_id") || !slices.Contains(paths, "land_use_id") {
				return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(
					"no row contains %s, so this change reopens the parcel and copies nothing: update_mask must name address_id and land_use_id",
					describeStart(&at)))
			}
			to = nextStart(rows, at)
		}
		a, computeArea, err := applyParcelFields(ctx, tx, base, f, paths)
		if err != nil {
			return nil, err
		}
		// A new address must exist over the whole new row. A reopening
		// change, the only one that adds legal time, always sets one
		// (docs/archive/parcel-writes/plan.md, finding 9).
		if slices.Contains(paths, "address_id") {
			if err := checkAddressCovers(ctx, tx, a, &at, to); err != nil {
				return nil, err
			}
		}
		if computeArea {
			if a.areaSqM, err = landArea(ctx, tx, parcelID, at); err != nil {
				return nil, err
			}
		}
		if _, err := insertParcelAttrs(ctx, tx, parcelID, a, at, to, traceID); err != nil {
			return nil, err
		}
		return readParcel(ctx, tx, parcelID, at)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.ChangeParcelResponse{Parcel: out}), nil
}

// RetireParcel records that the parcel stopped existing at effective_to:
// its child rows are trimmed to end there (cascade), then the attribute row
// containing it ends there (docs/archive/parcel-writes/spec.md, Retire and void).
func (s *ParcelServer) RetireParcel(
	ctx context.Context,
	req *connect.Request[parcelsv1.RetireParcelRequest],
) (*connect.Response[parcelsv1.RetireParcelResponse], error) {
	m := req.Msg
	if m.EffectiveTo == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_to is required"))
	}
	at := m.EffectiveTo.AsTime()
	out, err := parcelWrite(ctx, s, "RetireParcel", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelDetails, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelAttributes.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if r == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"parcel %s has no attribute row at %s: it is already retired, or hasn't begun",
				m.GetParcelId(), describeStart(&at)))
		}
		if err := parcelAttributes.checkEtag(rows, m.Etag, r); err != nil {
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
		if err := cascade(ctx, tx, parcelID, interval{from: &at}, traceID, "retire the parcel"); err != nil {
			return nil, err
		}
		if err := parcelAttributes.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
			return nil, err
		}
		// Read inside the row, which now ends at effective_to.
		readAt := at.Add(-time.Microsecond)
		if r.from != nil {
			readAt = *r.from
		}
		return readParcel(ctx, tx, parcelID, readAt)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.RetireParcelResponse{Parcel: out}), nil
}

// VoidParcel marks the parcel voided: it never existed. Its rows, and its
// child rows, stay as they are and are hidden with it. The etag's kind is
// checked, but not its row, since voiding acts on the whole parcel.
func (s *ParcelServer) VoidParcel(
	ctx context.Context,
	req *connect.Request[parcelsv1.VoidParcelRequest],
) (*connect.Response[parcelsv1.VoidParcelResponse], error) {
	m := req.Msg
	if m.Etag != nil {
		if _, _, err := etag.Decode(etag.KindParcelAttributes, *m.Etag); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("etag is malformed, or is the etag of another kind of row"))
		}
	}
	_, err := parcelWrite(ctx, s, "VoidParcel", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (any, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		transfers, err := transfersIn(ctx, tx, parcelID, interval{})
		if err != nil {
			return nil, err
		}
		if len(transfers) > 0 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"cannot void the parcel: it was sold, so it existed: %s", listBlockers(transfers)))
		}
		_, err = tx.Exec(ctx, `
			UPDATE core.parcels SET is_voided = true, voided_at = now(), trace_id = $2
			WHERE parcel_id = $1`, parcelID, traceID)
		return nil, err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.VoidParcelResponse{}), nil
}

func lookupID(ctx context.Context, tx pgx.Tx, query, publicID, field string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, query, publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%s %s not found", field, publicID))
	}
	return id, err
}

// traceIDFromTraceparent returns the trace ID from a W3C traceparent header
// ("00-<32 hex trace id>-<16 hex span id>-<2 hex flags>"), or a new random
// 32-hex-character ID when the header is absent or invalid (spec decision C2).
func traceIDFromTraceparent(header string) string {
	parts := strings.Split(strings.TrimSpace(header), "-")
	if len(parts) == 4 && len(parts[0]) == 2 && parts[0] != "ff" && len(parts[1]) == 32 && len(parts[2]) == 16 && len(parts[3]) == 2 {
		traceID := strings.ToLower(parts[1])
		if _, err := hex.DecodeString(traceID); err == nil && traceID != strings.Repeat("0", 32) {
			return traceID
		}
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error on supported platforms
	return hex.EncodeToString(b)
}

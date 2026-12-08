package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
)

// geometryPaths are the ParcelGeometryFields paths a mask may name.
var geometryPaths = []string{"web_geometry", "legal_geometry", "local_srid"}

// checkGeometryMask validates a geometry write's mask and values
// (docs/archive/parcel-writes/spec.md, Validation): web_geometry can't be cleared,
// and legal_geometry and local_srid are named, set and cleared together.
func checkGeometryMask(paths []string, g *parcelsv1.ParcelGeometryFields) error {
	if err := checkMaskPaths(paths, geometryPaths, "ParcelGeometryFields"); err != nil {
		return err
	}
	if slices.Contains(paths, "web_geometry") && g.WebGeometry == nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("web_geometry can't be cleared: a geometry row needs a web shape"))
	}
	if slices.Contains(paths, "legal_geometry") != slices.Contains(paths, "local_srid") {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("update_mask must name legal_geometry and local_srid together"))
	}
	if slices.Contains(paths, "legal_geometry") && (g.LegalGeometry == nil) != (g.LocalSrid == nil) {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("legal_geometry and local_srid must be set together, or both unset"))
	}
	return nil
}

// shapeFacts are what PostGIS reports about a parsed shape.
type shapeFacts struct {
	geomType               string
	empty                  bool
	dims, srid             int
	valid                  bool
	reason                 string
	xmin, ymin, xmax, ymax *float64
	sridKnown              bool
}

// checkShape applies the spec's rules to a parsed shape. web is true for
// web_geometry, which must be in WGS 84 and inside its bounds; the legal
// shape must be in local_srid, wantSRID, which must be known
// (docs/archive/parcel-writes/plan.md, finding 3).
func checkShape(field string, s shapeFacts, web bool, wantSRID int) error {
	bad := func(format string, args ...any) error {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(field+" "+format, args...))
	}
	switch {
	case !web && !s.sridKnown:
		return bad("is in SRID %d, which the database doesn't know", wantSRID)
	case s.geomType != "ST_Polygon" && s.geomType != "ST_MultiPolygon":
		return bad("must be a Polygon or MultiPolygon, not %s", strings.TrimPrefix(s.geomType, "ST_"))
	case s.empty:
		return bad("is empty")
	case s.dims != 2:
		return bad("must have two dimensions, not %d", s.dims)
	case web && s.srid != 4326:
		return bad("must be in EPSG:4326, not SRID %d", s.srid)
	case !web && s.srid != wantSRID:
		return bad("is in SRID %d, not local_srid %d", s.srid, wantSRID)
	case !s.valid:
		return bad("is invalid: %s", s.reason)
	case web && (s.xmin == nil || *s.xmin < -180 || *s.xmax > 180 || *s.ymin < -90 || *s.ymax > 90):
		return bad("has coordinates outside WGS 84's bounds")
	}
	return nil
}

// validateGeometry checks the masked shapes of g in the database, before the
// write's transaction: a shape that doesn't parse raises a PostGIS error
// that would abort a transaction (docs/archive/parcel-writes/plan.md, finding 3).
func validateGeometry(ctx context.Context, db *pgxpool.Pool, g *parcelsv1.ParcelGeometryFields, paths []string) error {
	if slices.Contains(paths, "web_geometry") && g.WebGeometry != nil {
		if err := validateShape(ctx, db, "web_geometry", "GeoJSON",
			`extensions.ST_GeomFromGeoJSON($1::text)`, true, 4326, *g.WebGeometry); err != nil {
			return err
		}
	}
	if slices.Contains(paths, "legal_geometry") && g.LegalGeometry != nil {
		// PostGIS reads an EWKT SRID prefix and then overrides it with the
		// SRID it's given, so a shape in another SRID would be stored as if
		// in local_srid.
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(*g.LegalGeometry)), "SRID=") {
			return connect.NewError(connect.CodeInvalidArgument, errors.New("legal_geometry must be WKT, not EWKT: give its SRID in local_srid"))
		}
		srid := int(g.GetLocalSrid())
		if err := validateShape(ctx, db, "legal_geometry", "WKT",
			`extensions.ST_GeomFromText($1::text, $2::int)`, false, srid, *g.LegalGeometry, srid); err != nil {
			return err
		}
	}
	return nil
}

func validateShape(ctx context.Context, db *pgxpool.Pool, field, format, parse string, web bool, wantSRID int, args ...any) error {
	if !web {
		var known bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM extensions.spatial_ref_sys WHERE srid = $1)`, wantSRID).Scan(&known); err != nil {
			return err
		}
		if !known {
			return checkShape(field, shapeFacts{}, web, wantSRID)
		}
	}
	var s shapeFacts
	s.sridKnown = true
	query := `
		SELECT extensions.ST_GeometryType(g), extensions.ST_IsEmpty(g), extensions.ST_NDims(g), extensions.ST_SRID(g),
		       extensions.ST_IsValid(g), extensions.ST_IsValidReason(g),
		       extensions.ST_XMin(g), extensions.ST_YMin(g), extensions.ST_XMax(g), extensions.ST_YMax(g)
		FROM (SELECT ` + parse + ` AS g) shape`
	if !web {
		// The bounds only matter in WGS 84; extents of an empty shape are null.
		query = strings.Replace(query, "extensions.ST_XMin(g), extensions.ST_YMin(g), extensions.ST_XMax(g), extensions.ST_YMax(g)",
			"NULL::float8, NULL::float8, NULL::float8, NULL::float8", 1)
	}
	err := db.QueryRow(ctx, query, args...).Scan(&s.geomType, &s.empty, &s.dims, &s.srid, &s.valid, &s.reason,
		&s.xmin, &s.ymin, &s.xmax, &s.ymax)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "XX000" {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%s isn't valid %s: %s", field, format, pgErr.Message))
	}
	if err != nil {
		return err
	}
	return checkShape(field, s, web, wantSRID)
}

// webExpr and legalExpr turn validated input, as parameters $web and
// $legal, $srid, into stored shapes. A Polygon is stored as a one-part
// MultiPolygon.
func webExpr(web int) string {
	return fmt.Sprintf(`extensions.ST_Multi(extensions.ST_SetSRID(extensions.ST_GeomFromGeoJSON($%d::text), 4326))`, web)
}

func legalExpr(legal, srid int) string {
	return fmt.Sprintf(`CASE WHEN $%[1]d::text IS NULL THEN NULL ELSE extensions.ST_Multi(extensions.ST_GeomFromText($%[1]d::text, $%[2]d::int)) END`, legal, srid)
}

// insertGeometry inserts a geometry row over [from, to) (to nil: open) and
// returns its ID. featureID nil gives the row a new feature ID.
func insertGeometry(ctx context.Context, tx pgx.Tx, parcelID int64, g *parcelsv1.ParcelGeometryFields, featureID *int64, from time.Time, to *time.Time, traceID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO geo.parcel_geometry (parcel_id, feature_id, geom_web, geom_legal, local_srid, legal_valid_range, trace_id)
		VALUES ($1, COALESCE($2::bigint, geo.generate_secure_mvt_id()), `+webExpr(3)+`, `+legalExpr(4, 5)+`, $5,
		        tstzrange($6, $7, '[)'), $8)
		RETURNING parcel_geometry_id`,
		parcelID, featureID, g.WebGeometry, g.LegalGeometry, g.LocalSrid, from, to, traceID).Scan(&id)
	return id, err
}

// updateGeometry rewrites the masked fields of a geometry row in place. Its
// legal range and feature ID are untouched; the history trigger keeps the
// old version.
func updateGeometry(ctx context.Context, tx pgx.Tx, rowID int64, g *parcelsv1.ParcelGeometryFields, paths []string, traceID string) error {
	set := []string{"trace_id = $2"}
	args := []any{rowID, traceID}
	if slices.Contains(paths, "web_geometry") {
		args = append(args, g.WebGeometry)
		set = append(set, "geom_web = "+webExpr(len(args)))
	}
	if slices.Contains(paths, "legal_geometry") {
		args = append(args, g.LegalGeometry, g.LocalSrid)
		set = append(set, "geom_legal = "+legalExpr(len(args)-1, len(args)), fmt.Sprintf("local_srid = $%d", len(args)))
	}
	_, err := tx.Exec(ctx, `UPDATE geo.parcel_geometry SET `+strings.Join(set, ", ")+` WHERE parcel_geometry_id = $1`, args...)
	return err
}

// copyGeometry inserts a geometry row over [from, to) (to nil: open) with
// the values of row srcID, the masked fields of g overriding them, and
// returns its ID. It keeps srcID's feature_id.
func copyGeometry(ctx context.Context, tx pgx.Tx, srcID int64, g *parcelsv1.ParcelGeometryFields, paths []string, from time.Time, to *time.Time, traceID string) (int64, error) {
	args := []any{srcID, from, to, traceID}
	web, legal, srid := "s.geom_web", "s.geom_legal", "s.local_srid"
	if slices.Contains(paths, "web_geometry") {
		args = append(args, g.WebGeometry)
		web = webExpr(len(args))
	}
	if slices.Contains(paths, "legal_geometry") {
		args = append(args, g.LegalGeometry, g.LocalSrid)
		legal, srid = legalExpr(len(args)-1, len(args)), fmt.Sprintf("$%d::int", len(args))
	}
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO geo.parcel_geometry (parcel_id, feature_id, geom_web, geom_legal, local_srid, legal_valid_range, trace_id)
		SELECT s.parcel_id, s.feature_id, `+web+`, `+legal+`, `+srid+`, tstzrange($2, $3, '[)'), $4
		FROM geo.parcel_geometry s WHERE s.parcel_geometry_id = $1
		RETURNING parcel_geometry_id`, args...).Scan(&id)
	return id, err
}

// reopenFeature is the feature_id a reopening geometry row at t takes: that
// of the parcel's latest row before t, or of its earliest after t, or nil
// (a new one) when it has none (docs/archive/parcel-writes/spec.md, Geometry writes).
// No row contains t.
func reopenFeature(ctx context.Context, tx pgx.Tx, rows []legalRow, t time.Time) (*int64, error) {
	var pick *legalRow
	for i := range rows {
		if startBefore(rows[i].from, &t) {
			pick = &rows[i] // rows are in order: the last one before t wins
		} else if pick == nil {
			pick = &rows[i]
			break
		}
	}
	if pick == nil {
		return nil, nil
	}
	var feature int64
	err := tx.QueryRow(ctx, `SELECT feature_id FROM geo.parcel_geometry WHERE parcel_geometry_id = $1`, pick.id).Scan(&feature)
	return &feature, err
}

// ChangeParcelGeometry records that the parcel's shape changed at
// effective_from. It splits the geometry row containing it, or reopens the
// geometry where no row does, inside the parcel's attribute rows.
func (s *ParcelServer) ChangeParcelGeometry(
	ctx context.Context,
	req *connect.Request[parcelsv1.ChangeParcelGeometryRequest],
) (*connect.Response[parcelsv1.ChangeParcelGeometryResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	g := m.GetFields()
	if g == nil {
		g = &parcelsv1.ParcelGeometryFields{}
	}
	if err := checkGeometryMask(paths, g); err != nil {
		return nil, err
	}
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	if err := validateGeometry(ctx, s.db, g, paths); err != nil {
		return nil, err
	}
	at := m.EffectiveFrom.AsTime()
	out, err := parcelWrite(ctx, s, "ChangeParcelGeometry", req.Header(), m.GetParcelId(), func(tx pgx.Tx, traceID string) (*parcelsv1.ParcelGeometry, error) {
		parcelID, err := lockParcel(ctx, tx, m.GetParcelId())
		if err != nil {
			return nil, err
		}
		rows, err := parcelGeometry.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if err := parcelGeometry.checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}

		var rowID int64
		if r != nil {
			if r.startsAt(&at) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
					"a geometry row starts at %s, so nothing would be split: use CorrectParcelGeometry to rewrite it",
					describeStart(&at)))
			}
			// Shrink R before inserting, so the rows never overlap.
			if err := parcelGeometry.setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
				return nil, err
			}
			if rowID, err = copyGeometry(ctx, tx, r.id, g, paths, at, r.to, traceID); err != nil {
				return nil, err
			}
			return readGeometry(ctx, tx, rowID)
		}

		// Reopen: a row up to the next one's start, copying nothing.
		if !slices.Contains(paths, "web_geometry") {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(
				"no geometry row contains %s, so this change reopens the parcel's shape and copies nothing: update_mask must name web_geometry",
				describeStart(&at)))
		}
		to := nextStart(rows, at)
		attrs, err := parcelAttributes.load(ctx, tx, parcelID)
		if err != nil {
			return nil, err
		}
		if gap := uncovered(attrs, &at, to); gap != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"the new geometry row %s would lie outside the parcel's life: it has no attribute row over %s",
				interval{&at, to}, gap))
		}
		feature, err := reopenFeature(ctx, tx, rows, at)
		if err != nil {
			return nil, err
		}
		masked := &parcelsv1.ParcelGeometryFields{WebGeometry: g.WebGeometry}
		if slices.Contains(paths, "legal_geometry") {
			masked.LegalGeometry, masked.LocalSrid = g.LegalGeometry, g.LocalSrid
		}
		if rowID, err = insertGeometry(ctx, tx, parcelID, masked, feature, at, to, traceID); err != nil {
			return nil, err
		}
		return readGeometry(ctx, tx, rowID)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&parcelsv1.ChangeParcelGeometryResponse{Geometry: out}), nil
}

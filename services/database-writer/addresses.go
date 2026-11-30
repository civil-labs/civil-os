package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/addressrow"
	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
)

// AddressServer implements AddressesWriteService
// (docs/address-writes/spec.md). Every write runs in one transaction that
// first locks the address's identity row, so writes to one address are
// serialized, and sets trace_id on every row it writes.
type AddressServer struct {
	// Answers ChangeAddress, RetireAddress and VoidAddress with Unimplemented
	// until they land (docs/address-writes/plan.md, step 3.2).
	addressesv1connect.UnimplementedAddressesWriteServiceHandler

	db     *pgxpool.Pool
	logger *slog.Logger
}

// Postgres SQLSTATE for unique_violation.
const pgUniqueViolation = "23505"

// attrRow is one legal row of an address: its bounds and version. from is nil
// when the row is unbounded below, and to is nil when it's open.
type attrRow struct {
	id       int64
	from, to *time.Time
	version  time.Time
}

// contains reports whether t falls in the row's [from, to).
func (r attrRow) contains(t time.Time) bool {
	return (r.from == nil || !t.Before(*r.from)) && (r.to == nil || t.Before(*r.to))
}

// startsAt reports whether the row starts at from (nil: unbounded below).
func (r attrRow) startsAt(from *time.Time) bool {
	if r.from == nil || from == nil {
		return r.from == nil && from == nil
	}
	return r.from.Equal(*from)
}

func describeStart(from *time.Time) string {
	if from == nil {
		return "an unbounded start"
	}
	return from.UTC().Format(time.RFC3339Nano)
}

// addressAttrs are the stored values of one attribute row. areaCode isn't
// stored: it's the administrative area's code, for the formatted address.
type addressAttrs struct {
	formatted                                          string
	line1, line2, line3, locality, sublocality, postal *string
	areaID, countryID                                  *int64
	areaCode                                           *string
	lat, lng                                           *float64
}

// write runs fn in a transaction and maps its error to a Connect code: a
// *connect.Error passes through, a check violation is InvalidArgument, and
// anything else is logged and Internal (as in UpdateParcel).
func (s *AddressServer) write(
	ctx context.Context,
	rpc string,
	header interface{ Get(string) string },
	addressID string,
	fn func(tx pgx.Tx, traceID string) (*addressesv1.Address, error),
) (*addressesv1.Address, error) {
	traceID := traceIDFromTraceparent(header.Get("traceparent"))
	logger := s.logger.With(slog.String("rpc", rpc), slog.String("address_id", addressID), slog.String("trace_id", traceID))
	logger.Debug("received address write")

	var out *addressesv1.Address
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		out, err = fn(tx, traceID)
		return err
	})
	if err != nil {
		var connectErr *connect.Error
		if errors.As(err, &connectErr) {
			return nil, connectErr
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgCheckViolation {
			return nil, connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("value rejected by database constraint %q", pgErr.ConstraintName))
		}
		logger.Error("address write failed", slog.Any("error", err))
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to %s", strings.ToLower(rpc)))
	}
	logger.Info("address written")
	return out, nil
}

// lockAddress locks the identity row of a non-voided address and returns its
// internal ID. An unknown or voided address is NotFound.
func lockAddress(ctx context.Context, tx pgx.Tx, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT address_id FROM core.addresses WHERE public_id = $1::uuid AND NOT is_voided FOR UPDATE`,
		publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeNotFound, fmt.Errorf("address %s not found", publicID))
	}
	return id, err
}

// loadRows returns every legal row of an address in legal-time order.
// Addresses have few rows, so each write works on this slice.
func loadRows(ctx context.Context, tx pgx.Tx, addressID int64) ([]attrRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT address_attribute_id, lower(legal_valid_range), upper(legal_valid_range), system_updated_at
		FROM core.address_attributes
		WHERE address_id = $1
		ORDER BY lower(legal_valid_range) NULLS FIRST`, addressID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (attrRow, error) {
		var a attrRow
		return a, r.Scan(&a.id, &a.from, &a.to, &a.version)
	})
}

// rowAt returns the row containing t, or nil.
func rowAt(rows []attrRow, t time.Time) *attrRow {
	for i := range rows {
		if rows[i].contains(t) {
			return &rows[i]
		}
	}
	return nil
}

// checkEtag checks an optional etag against the rows the write may act on
// (docs/address-writes/spec.md, Concurrency). A malformed token is
// InvalidArgument. When the row it names is gone or has changed, the write
// is Aborted. When that row is current but isn't one of acceptable, or the
// write acts on no row, it's FailedPrecondition.
func checkEtag(rows []attrRow, token *string, acceptable ...*attrRow) error {
	if token == nil {
		return nil
	}
	from, version, err := etag.Decode(*token)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("etag is malformed"))
	}
	var named *attrRow
	for i := range rows {
		if rows[i].startsAt(from) {
			named = &rows[i]
			break
		}
	}
	if named == nil || !named.version.Equal(version) {
		return connect.NewError(connect.CodeAborted,
			fmt.Errorf("the row starting at %s has changed since it was read", describeStart(from)))
	}
	var starts []string
	for _, r := range acceptable {
		if r == nil {
			continue
		}
		if r.id == named.id {
			return nil
		}
		starts = append(starts, describeStart(r.from))
	}
	if len(starts) == 0 {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"the etag names the row starting at %s, but this write acts on no existing row: send no etag",
			describeStart(named.from)))
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"the etag names the row starting at %s, but this write acts on the row starting at %s: read at the write's legal time and send that row's etag",
		describeStart(named.from), strings.Join(starts, " or ")))
}

// loadAttrs reads the stored values of one attribute row, with its
// administrative area's code.
func loadAttrs(ctx context.Context, tx pgx.Tx, rowID int64) (addressAttrs, error) {
	var a addressAttrs
	err := tx.QueryRow(ctx, `
		SELECT aa.formatted_address, aa.address_line_1, aa.address_line_2, aa.address_line_3,
		       aa.locality, aa.sublocality, aa.postal_code,
		       aa.administrative_area_id, aa.country_id, ar.code,
		       extensions.ST_Y(aa.coordinates), extensions.ST_X(aa.coordinates)
		FROM core.address_attributes aa
		LEFT JOIN core.administrative_areas ar ON ar.administrative_area_id = aa.administrative_area_id
		WHERE aa.address_attribute_id = $1`, rowID).Scan(
		&a.formatted, &a.line1, &a.line2, &a.line3, &a.locality, &a.sublocality, &a.postal,
		&a.areaID, &a.countryID, &a.areaCode, &a.lat, &a.lng)
	return a, err
}

// writablePaths are the AddressFields paths a mask may name. Sub-paths, such
// as coordinates.latitude, aren't writable on their own.
var writablePaths = map[string]bool{
	"formatted_address":      true,
	"address_line_1":         true,
	"address_line_2":         true,
	"address_line_3":         true,
	"locality":               true,
	"sublocality":            true,
	"postal_code":            true,
	"administrative_area_id": true,
	"country_id":             true,
	"coordinates":            true,
}

// allPaths is every writable path, for a create, which sets every field.
var allPaths = func() []string {
	var out []string
	for p := range writablePaths {
		out = append(out, p)
	}
	return out
}()

// checkMask validates an update mask: required, non-empty, and naming only
// writable AddressFields paths.
func checkMask(paths []string) error {
	if len(paths) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("update_mask must name at least one field"))
	}
	for _, p := range paths {
		if !writablePaths[p] {
			return connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("update_mask path %q is not an AddressFields field", p))
		}
	}
	return nil
}

// applyFields returns base with each path set from f: a path whose field is
// unset clears it. formatted_address is left to setFormatted. References are
// resolved to internal IDs; an unknown one is InvalidArgument.
func applyFields(ctx context.Context, tx pgx.Tx, base addressAttrs, f *addressesv1.AddressFields, paths []string) (addressAttrs, error) {
	a := base
	for _, p := range paths {
		switch p {
		case "address_line_1":
			a.line1 = f.AddressLine_1
		case "address_line_2":
			a.line2 = f.AddressLine_2
		case "address_line_3":
			a.line3 = f.AddressLine_3
		case "locality":
			a.locality = f.Locality
		case "sublocality":
			a.sublocality = f.Sublocality
		case "postal_code":
			a.postal = f.PostalCode
		case "coordinates":
			a.lat, a.lng = nil, nil
			if c := f.GetCoordinates(); c != nil {
				lat, lng := c.GetLatitude(), c.GetLongitude()
				a.lat, a.lng = &lat, &lng
			}
		case "country_id":
			a.countryID = nil
			if f.CountryId != nil {
				id, err := lookupID(ctx, tx, `SELECT country_id FROM core.countries WHERE public_id = $1::uuid`,
					*f.CountryId, "country_id")
				if err != nil {
					return a, err
				}
				a.countryID = &id
			}
		case "administrative_area_id":
			a.areaID, a.areaCode = nil, nil
			if f.AdministrativeAreaId != nil {
				var id int64
				var code string
				err := tx.QueryRow(ctx,
					`SELECT administrative_area_id, code FROM core.administrative_areas WHERE public_id = $1::uuid`,
					*f.AdministrativeAreaId).Scan(&id, &code)
				if errors.Is(err, pgx.ErrNoRows) {
					return a, connect.NewError(connect.CodeInvalidArgument,
						fmt.Errorf("administrative_area_id %s not found", *f.AdministrativeAreaId))
				}
				if err != nil {
					return a, err
				}
				a.areaID, a.areaCode = &id, &code
			}
		}
	}
	return a, nil
}

// setFormatted sets a's formatted address: built from the parts when rebuild
// is true, the one sent when the write names it (named) with a value, and
// otherwise unchanged. Nothing to build from is InvalidArgument.
func setFormatted(a *addressAttrs, f *addressesv1.AddressFields, named, rebuild bool) error {
	switch {
	case rebuild:
		built, ok := formatAddress(addressParts{a.line1, a.line2, a.line3, a.locality, a.areaCode, a.postal})
		if !ok {
			return connect.NewError(connect.CodeInvalidArgument,
				errors.New("formatted_address is unset and there are no address parts to build it from"))
		}
		a.formatted = built
	case named && f.FormattedAddress != nil:
		a.formatted = *f.FormattedAddress
	}
	return nil
}

// attrColumns and attrValues write an addressAttrs; the coordinates are a
// point built from the two values, or null.
const attrColumns = `formatted_address, address_line_1, address_line_2, address_line_3,
	locality, sublocality, postal_code, administrative_area_id, country_id, coordinates, trace_id`

func attrValues(a addressAttrs, traceID string) []any {
	return []any{a.formatted, a.line1, a.line2, a.line3, a.locality, a.sublocality, a.postal,
		a.areaID, a.countryID, a.lng, a.lat, traceID}
}

// attrPlaceholders are the VALUES / SET expressions for attrValues, numbered
// from first.
func attrPlaceholders(first int) []string {
	n := func(i int) string { return fmt.Sprintf("$%d", first+i) }
	return []string{n(0), n(1), n(2), n(3), n(4), n(5), n(6), n(7), n(8),
		fmt.Sprintf("CASE WHEN %s::float8 IS NULL THEN NULL ELSE extensions.ST_SetSRID(extensions.ST_MakePoint(%s::float8, %s::float8), 4326) END",
			n(9), n(9), n(10)),
		n(11)}
}

// insertRow inserts an attribute row over [from, to) (to nil: open) and
// returns its ID.
func insertRow(ctx context.Context, tx pgx.Tx, addressID int64, a addressAttrs, from time.Time, to *time.Time, traceID string) (int64, error) {
	args := append([]any{addressID, from, to}, attrValues(a, traceID)...)
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO core.address_attributes (address_id, legal_valid_range, `+attrColumns+`)
		VALUES ($1, tstzrange($2, $3, '[)'), `+strings.Join(attrPlaceholders(4), ", ")+`)
		RETURNING address_attribute_id`, args...).Scan(&id)
	return id, err
}

// updateValues rewrites an attribute row's values in place. Its legal range
// is untouched; the history trigger keeps the old version.
func updateValues(ctx context.Context, tx pgx.Tx, rowID int64, a addressAttrs, traceID string) error {
	cols := strings.Split(attrColumns, ",")
	exprs := attrPlaceholders(2)
	set := make([]string, len(cols))
	for i, c := range cols {
		set[i] = strings.TrimSpace(c) + " = " + exprs[i]
	}
	_, err := tx.Exec(ctx, `UPDATE core.address_attributes SET `+strings.Join(set, ", ")+
		` WHERE address_attribute_id = $1`, append([]any{rowID}, attrValues(a, traceID)...)...)
	return err
}

// readAddress reads a written row back as a read would return it.
func readAddress(ctx context.Context, tx pgx.Tx, rowID int64) (*addressesv1.Address, error) {
	return addressrow.Scan(tx.QueryRow(ctx, `
		SELECT `+addressrow.Columns+`
		FROM core.address_attributes aa
		JOIN core.addresses a ON a.address_id = aa.address_id`+addressrow.Joins+`
		WHERE aa.address_attribute_id = $1`, rowID))
}

func legalTime(ts *timestamppb.Timestamp, def time.Time) time.Time {
	if ts == nil {
		return def
	}
	return ts.AsTime()
}

// CreateAddress inserts an address with one open legal row from
// effective_from. Unset fields are null, and the formatted address is built
// when it isn't sent.
func (s *AddressServer) CreateAddress(
	ctx context.Context,
	req *connect.Request[addressesv1.CreateAddressRequest],
) (*connect.Response[addressesv1.CreateAddressResponse], error) {
	m := req.Msg
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	f := m.GetFields()
	if f == nil {
		f = &addressesv1.AddressFields{}
	}
	out, err := s.write(ctx, "CreateAddress", req.Header(), "", func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		a, err := applyFields(ctx, tx, addressAttrs{}, f, allPaths)
		if err != nil {
			return nil, err
		}
		if err := setFormatted(&a, f, true, f.FormattedAddress == nil); err != nil {
			return nil, err
		}

		var addressID int64
		err = tx.QueryRow(ctx,
			`INSERT INTO core.addresses (legacy_id, trace_id) VALUES ($1, $2) RETURNING address_id`,
			m.LegacyId, traceID).Scan(&addressID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == "idx_addresses_legacy_id" {
			return nil, connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("legacy_id %q is already in use", m.GetLegacyId()))
		}
		if err != nil {
			return nil, err
		}
		rowID, err := insertRow(ctx, tx, addressID, a, m.EffectiveFrom.AsTime(), nil, traceID)
		if err != nil {
			return nil, err
		}
		return readAddress(ctx, tx, rowID)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.CreateAddressResponse{Address: out}), nil
}

// CorrectAddress rewrites, in place, the masked fields of the legal row
// containing legal_as_of (default now). Its legal bounds don't change.
func (s *AddressServer) CorrectAddress(
	ctx context.Context,
	req *connect.Request[addressesv1.CorrectAddressRequest],
) (*connect.Response[addressesv1.CorrectAddressResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	if err := checkMask(paths); err != nil {
		return nil, err
	}
	f := m.GetFields()
	if f == nil {
		f = &addressesv1.AddressFields{}
	}
	at := legalTime(m.LegalAsOf, time.Now())
	out, err := s.write(ctx, "CorrectAddress", req.Header(), m.GetAddressId(), func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		addressID, err := lockAddress(ctx, tx, m.GetAddressId())
		if err != nil {
			return nil, err
		}
		rows, err := loadRows(ctx, tx, addressID)
		if err != nil {
			return nil, err
		}
		target := rowAt(rows, at)
		if target == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"address %s has no legal row at %s", m.GetAddressId(), at.UTC().Format(time.RFC3339Nano)))
		}
		if err := checkEtag(rows, m.Etag, target); err != nil {
			return nil, err
		}
		base, err := loadAttrs(ctx, tx, target.id)
		if err != nil {
			return nil, err
		}
		a, err := applyFields(ctx, tx, base, f, paths)
		if err != nil {
			return nil, err
		}
		named := slices.Contains(paths, "formatted_address")
		if err := setFormatted(&a, f, named, needsRebuild(paths, f.FormattedAddress != nil)); err != nil {
			return nil, err
		}
		if err := updateValues(ctx, tx, target.id, a, traceID); err != nil {
			return nil, err
		}
		return readAddress(ctx, tx, target.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.CorrectAddressResponse{Address: out}), nil
}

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
)

// AddressServer implements AddressesWriteService
// (docs/archive/address-writes/spec.md). Every write runs in one transaction that
// first locks the address's identity row, so writes to one address are
// serialized, and sets trace_id on every row it writes.
type AddressServer struct {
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

// write runs fn in a transaction for one address write, through inTx.
func (s *AddressServer) write(
	ctx context.Context,
	rpc string,
	header interface{ Get(string) string },
	addressID string,
	fn func(tx pgx.Tx, traceID string) (*addressesv1.Address, error),
) (*addressesv1.Address, error) {
	return inTx(ctx, s.db, s.logger, "address", rpc, header, "address_id", addressID, fn)
}

// inTx runs fn in a transaction, with the trace ID from the request's
// traceparent, and maps its error to a Connect code: a *connect.Error passes
// through, a check violation or a violation of fkAddressAreaCountry is
// InvalidArgument (constraintError), and anything else is logged and
// Internal (as in UpdateParcel). what names the record in the log lines, and
// idKey and id identify it.
func inTx[T any](
	ctx context.Context,
	db *pgxpool.Pool,
	logger *slog.Logger,
	what, rpc string,
	header interface{ Get(string) string },
	idKey, id string,
	fn func(tx pgx.Tx, traceID string) (T, error),
) (T, error) {
	traceID := traceIDFromTraceparent(header.Get("traceparent"))
	logger = logger.With(slog.String("rpc", rpc), slog.String(idKey, id), slog.String("trace_id", traceID))
	logger.Debug("received " + what + " write")

	var out T
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		out, err = fn(tx, traceID)
		return err
	})
	if err != nil {
		var zero T
		var connectErr *connect.Error
		if errors.As(err, &connectErr) {
			return zero, connectErr
		}
		if cErr := constraintError(err); cErr != nil {
			return zero, cErr
		}
		logger.Error(what+" write failed", slog.Any("error", err))
		return zero, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to %s", strings.ToLower(rpc)))
	}
	logger.Info(what + " written")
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
// (docs/archive/address-writes/spec.md, Concurrency). A malformed token is
// InvalidArgument. When the row it names is gone or has changed, the write
// is Aborted. When that row is current but isn't one of acceptable, or the
// write acts on no row, it's FailedPrecondition.
func checkEtag(rows []attrRow, token *string, acceptable ...*attrRow) error {
	if token == nil {
		return nil
	}
	from, version, err := etag.Decode(etag.KindAddress, *token)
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
				// FOR KEY SHARE: a recode waits for this write, or this read
				// waits for the recode and gets the new code, so the formatted
				// address isn't built from a code the area no longer has
				// (docs/archive/administrative-area-writes/plan.md, finding 3).
				err := tx.QueryRow(ctx,
					`SELECT administrative_area_id, code FROM core.administrative_areas WHERE public_id = $1::uuid FOR KEY SHARE`,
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

// checkAreaCountry fails a write whose administrative area has no country,
// or belongs to a country other than the row's
// (docs/archive/countries-and-administrative-areas/spec.md, "Writer check").
// It runs only when paths name country_id or administrative_area_id. The
// database enforces the same rule
// (docs/archive/address-area-country-constraint/spec.md), and once
// administrative_areas.country_id is NOT NULL an area can't lack a country;
// the check stays so the caller gets an error in its own words first.
func checkAreaCountry(ctx context.Context, tx pgx.Tx, a addressAttrs, paths []string) error {
	if a.areaID == nil || !slices.ContainsFunc(paths, func(p string) bool {
		return p == "country_id" || p == "administrative_area_id"
	}) {
		return nil
	}
	var areaPublicID, areaCode string
	var areaCountry, rowCountry *string
	err := tx.QueryRow(ctx, `
		SELECT ar.public_id::text, ar.code, arc.code, c.code
		FROM core.administrative_areas ar
		LEFT JOIN core.countries arc ON arc.country_id = ar.country_id
		LEFT JOIN core.countries c ON c.country_id = $2
		WHERE ar.administrative_area_id = $1
		  AND (ar.country_id IS NULL OR ar.country_id IS DISTINCT FROM $2)`,
		*a.areaID, a.countryID).Scan(&areaPublicID, &areaCode, &areaCountry, &rowCountry)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the area's country is the row's
	}
	if err != nil {
		return err
	}
	if areaCountry == nil {
		return connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("administrative_area_id %s (%s) has no country", areaPublicID, areaCode))
	}
	not := "no country"
	if rowCountry != nil {
		not = *rowCountry
	}
	return connect.NewError(connect.CodeInvalidArgument,
		fmt.Errorf("administrative_area_id %s (%s) belongs to %s, not %s", areaPublicID, areaCode, *areaCountry, not))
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
		if err := checkAreaCountry(ctx, tx, a, allPaths); err != nil {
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
		if err := checkAreaCountry(ctx, tx, a, paths); err != nil {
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

// setRange moves an attribute row's legal bounds to [from, to) (nil from:
// unbounded below; nil to: open). The history trigger keeps the old range.
func setRange(ctx context.Context, tx pgx.Tx, rowID int64, from, to *time.Time, traceID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE core.address_attributes SET legal_valid_range = tstzrange($2, $3, '[)'), trace_id = $4
		WHERE address_attribute_id = $1`, rowID, from, to, traceID)
	return err
}

// maxReferrers is how many referrers an error names.
const maxReferrers = 10

// referrers returns an error naming the non-voided parcels, improvements and
// parties whose attribute rows refer to the address over any part of
// [from, to) (nil: unbounded), or nil when there are none. what says what the
// write would do, for the message.
func referrers(ctx context.Context, tx pgx.Tx, addressID int64, from, to *time.Time, what string) error {
	rows, err := tx.Query(ctx, `
		SELECT kind, public_id FROM (
			SELECT 'parcel' AS kind, p.public_id::text AS public_id
			FROM core.parcel_attributes x JOIN core.parcels p ON p.parcel_id = x.parcel_id
			WHERE x.address_id = $1 AND NOT p.is_voided AND x.legal_valid_range && tstzrange($2, $3, '[)')
			UNION
			SELECT 'improvement', i.public_id::text
			FROM core.improvement_attributes x JOIN core.improvements i ON i.improvement_id = x.improvement_id
			WHERE x.address_id = $1 AND NOT i.is_voided AND x.legal_valid_range && tstzrange($2, $3, '[)')
			UNION
			SELECT 'party', pt.public_id::text
			FROM core.party_attributes x JOIN core.parties pt ON pt.party_id = x.party_id
			WHERE x.address_id = $1 AND NOT pt.is_voided AND x.legal_valid_range && tstzrange($2, $3, '[)')
		) r
		ORDER BY kind, public_id
		LIMIT $4`, addressID, from, to, maxReferrers+1)
	if err != nil {
		return err
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var kind, id string
		err := r.Scan(&kind, &id)
		return kind + " " + id, err
	})
	if err != nil || len(found) == 0 {
		return err
	}
	more := ""
	if len(found) > maxReferrers {
		found, more = found[:maxReferrers], ", and more"
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"cannot %s: it is referred to by %s%s", what, strings.Join(found, ", "), more))
}

// ChangeAddress records that the masked fields took new values at
// effective_from. It splits the row containing it, or reopens the address
// where no row does (docs/archive/address-writes/spec.md, ChangeAddress).
func (s *AddressServer) ChangeAddress(
	ctx context.Context,
	req *connect.Request[addressesv1.ChangeAddressRequest],
) (*connect.Response[addressesv1.ChangeAddressResponse], error) {
	m := req.Msg
	paths := m.GetUpdateMask().GetPaths()
	if err := checkMask(paths); err != nil {
		return nil, err
	}
	if m.EffectiveFrom == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_from is required"))
	}
	f := m.GetFields()
	if f == nil {
		f = &addressesv1.AddressFields{}
	}
	at := m.EffectiveFrom.AsTime()
	named := slices.Contains(paths, "formatted_address")
	out, err := s.write(ctx, "ChangeAddress", req.Header(), m.GetAddressId(), func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		addressID, err := lockAddress(ctx, tx, m.GetAddressId())
		if err != nil {
			return nil, err
		}
		rows, err := loadRows(ctx, tx, addressID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if err := checkEtag(rows, m.Etag, r); err != nil {
			return nil, err
		}

		var base addressAttrs
		var to *time.Time
		rebuild := needsRebuild(paths, f.FormattedAddress != nil)
		if r != nil {
			if r.startsAt(&at) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
					"a row starts at %s, so nothing would be split: use CorrectAddress to rewrite it",
					describeStart(&at)))
			}
			if base, err = loadAttrs(ctx, tx, r.id); err != nil {
				return nil, err
			}
			to = r.to
			// Shrink R before inserting, so the rows never overlap.
			if err := setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
				return nil, err
			}
		} else {
			// Reopen: a row up to the next one's start, with unmasked fields null.
			for i := range rows {
				if rows[i].from != nil && rows[i].from.After(at) {
					to = rows[i].from
					break
				}
			}
			rebuild = !named || f.FormattedAddress == nil
		}
		a, err := applyFields(ctx, tx, base, f, paths)
		if err != nil {
			return nil, err
		}
		if err := checkAreaCountry(ctx, tx, a, paths); err != nil {
			return nil, err
		}
		if err := setFormatted(&a, f, named, rebuild); err != nil {
			return nil, err
		}
		rowID, err := insertRow(ctx, tx, addressID, a, at, to, traceID)
		if err != nil {
			return nil, err
		}
		return readAddress(ctx, tx, rowID)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.ChangeAddressResponse{Address: out}), nil
}

// RetireAddress records that the address stopped existing at effective_to,
// by ending the row containing it there (docs/archive/address-writes/spec.md,
// RetireAddress).
func (s *AddressServer) RetireAddress(
	ctx context.Context,
	req *connect.Request[addressesv1.RetireAddressRequest],
) (*connect.Response[addressesv1.RetireAddressResponse], error) {
	m := req.Msg
	if m.EffectiveTo == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("effective_to is required"))
	}
	at := m.EffectiveTo.AsTime()
	out, err := s.write(ctx, "RetireAddress", req.Header(), m.GetAddressId(), func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		addressID, err := lockAddress(ctx, tx, m.GetAddressId())
		if err != nil {
			return nil, err
		}
		rows, err := loadRows(ctx, tx, addressID)
		if err != nil {
			return nil, err
		}
		r := rowAt(rows, at)
		if r == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"address %s has no legal row at %s: it is already retired, or hasn't begun",
				m.GetAddressId(), describeStart(&at)))
		}
		if err := checkEtag(rows, m.Etag, r); err != nil {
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
		if err := referrers(ctx, tx, addressID, &at, nil, "retire the address"); err != nil {
			return nil, err
		}
		if err := setRange(ctx, tx, r.id, r.from, &at, traceID); err != nil {
			return nil, err
		}
		return readAddress(ctx, tx, r.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.RetireAddressResponse{Address: out}), nil
}

// VoidAddress marks the address voided: it never existed. The attribute rows
// stay as they are. The etag isn't checked, since voiding acts on the whole
// address (docs/archive/address-writes/spec.md, VoidAddress).
func (s *AddressServer) VoidAddress(
	ctx context.Context,
	req *connect.Request[addressesv1.VoidAddressRequest],
) (*connect.Response[addressesv1.VoidAddressResponse], error) {
	m := req.Msg
	_, err := s.write(ctx, "VoidAddress", req.Header(), m.GetAddressId(), func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		addressID, err := lockAddress(ctx, tx, m.GetAddressId())
		if err != nil {
			return nil, err
		}
		if err := referrers(ctx, tx, addressID, nil, nil, "void the address"); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `
			UPDATE core.addresses SET is_voided = true, voided_at = now(), trace_id = $2
			WHERE address_id = $1`, addressID, traceID)
		return nil, err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.VoidAddressResponse{}), nil
}

// boundaryAt is what meets at a boundary B (docs/archive/address-writes/spec.md,
// MoveAddressBoundary): e is the row ending at B and l the row starting
// there, either of which may be nil. prev and next are the boundaries either
// side of B (nil: unbounded). afterRow is true when prev is the end of a row
// before a gap, rather than e's start or nothing.
type boundaryAt struct {
	e, l       *attrRow
	prev, next *time.Time
	afterRow   bool
}

// classify finds what meets at b. No row starting or ending there is
// FailedPrecondition, naming the nearest boundaries.
func classify(rows []attrRow, b time.Time) (boundaryAt, error) {
	var at boundaryAt
	for i := range rows {
		r := &rows[i]
		if r.to != nil && r.to.Equal(b) {
			at.e = r
		}
		if r.from != nil && r.from.Equal(b) {
			at.l = r
		}
	}
	if at.e == nil && at.l == nil {
		var before, after *time.Time
		for _, r := range rows {
			for _, t := range []*time.Time{r.from, r.to} {
				if t == nil {
					continue
				}
				if t.Before(b) && (before == nil || t.After(*before)) {
					before = t
				}
				if t.After(b) && (after == nil || t.Before(*after)) {
					after = t
				}
			}
		}
		near := []string{}
		for _, t := range []*time.Time{before, after} {
			if t != nil {
				near = append(near, describeStart(t))
			}
		}
		msg := fmt.Sprintf("no row starts or ends at %s", describeStart(&b))
		if len(near) > 0 {
			msg += "; the nearest boundaries are " + strings.Join(near, " and ")
		}
		return at, connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
	}

	if at.e != nil {
		at.prev = at.e.from
	} else {
		// Only l: the end of the last row before the gap, if any.
		for _, r := range rows {
			if r.to != nil && !r.to.After(b) && (at.prev == nil || r.to.After(*at.prev)) {
				at.prev, at.afterRow = r.to, true
			}
		}
	}
	if at.l != nil {
		at.next = at.l.to
	} else {
		// Only e: the start of the first row after the gap, if any.
		for _, r := range rows {
			if r.from != nil && r.from.After(b) && (at.next == nil || r.from.Before(*at.next)) {
				at.next = r.from
			}
		}
	}
	return at, nil
}

// MoveAddressBoundary corrects where a boundary was recorded: every row
// meeting at it moves to move_to (docs/archive/address-writes/spec.md,
// MoveAddressBoundary).
func (s *AddressServer) MoveAddressBoundary(
	ctx context.Context,
	req *connect.Request[addressesv1.MoveAddressBoundaryRequest],
) (*connect.Response[addressesv1.MoveAddressBoundaryResponse], error) {
	m := req.Msg
	if m.Boundary == nil || m.MoveTo == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("boundary and move_to are required"))
	}
	b, to := m.Boundary.AsTime(), m.MoveTo.AsTime()
	if b.Equal(to) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("move_to is the same as boundary"))
	}
	var out []*addressesv1.Address
	_, err := s.write(ctx, "MoveAddressBoundary", req.Header(), m.GetAddressId(), func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		addressID, err := lockAddress(ctx, tx, m.GetAddressId())
		if err != nil {
			return nil, err
		}
		rows, err := loadRows(ctx, tx, addressID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		if at.prev != nil && !to.After(*at.prev) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"moving to %s would empty a row or pass the boundary at %s: remove that boundary first",
				describeStart(&to), describeStart(at.prev)))
		}
		if at.next != nil && !to.Before(*at.next) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"moving to %s would empty a row or pass the boundary at %s: remove that boundary first",
				describeStart(&to), describeStart(at.next)))
		}
		if err := checkEtag(rows, m.Etag, at.e, at.l); err != nil {
			return nil, err
		}

		// A move that uncovers legal time must not strand a referrer there.
		switch {
		case at.e == nil && to.After(b):
			err = referrers(ctx, tx, addressID, &b, &to, "move the address's start later")
		case at.l == nil && to.Before(b):
			err = referrers(ctx, tx, addressID, &to, &b, "move the address's end earlier")
		}
		if err != nil {
			return nil, err
		}

		// The row that loses time moves first, so the rows never overlap.
		moveE := func() error { return setRange(ctx, tx, at.e.id, at.e.from, &to, traceID) }
		moveL := func() error { return setRange(ctx, tx, at.l.id, &to, at.l.to, traceID) }
		var steps []func() error
		switch {
		case at.e != nil && at.l != nil && to.Before(b):
			steps = []func() error{moveE, moveL}
		case at.e != nil && at.l != nil:
			steps = []func() error{moveL, moveE}
		case at.e != nil:
			steps = []func() error{moveE}
		default:
			steps = []func() error{moveL}
		}
		for _, step := range steps {
			if err := step(); err != nil {
				return nil, err
			}
		}
		for _, r := range []*attrRow{at.e, at.l} {
			if r == nil {
				continue
			}
			a, err := readAddress(ctx, tx, r.id)
			if err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.MoveAddressBoundaryResponse{Addresses: out}), nil
}

// RemoveAddressBoundary corrects a boundary that was never real: the rows
// meeting there merge, a retirement is undone, or a gap is closed
// (docs/archive/address-writes/spec.md, RemoveAddressBoundary).
func (s *AddressServer) RemoveAddressBoundary(
	ctx context.Context,
	req *connect.Request[addressesv1.RemoveAddressBoundaryRequest],
) (*connect.Response[addressesv1.RemoveAddressBoundaryResponse], error) {
	m := req.Msg
	if m.Boundary == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("boundary is required"))
	}
	b := m.Boundary.AsTime()
	keep := m.GetKeep()
	if keep != addressesv1.Keep_KEEP_UNSPECIFIED && keep != addressesv1.Keep_KEEP_EARLIER && keep != addressesv1.Keep_KEEP_LATER {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("keep %d is not a Keep value", keep))
	}
	out, err := s.write(ctx, "RemoveAddressBoundary", req.Header(), m.GetAddressId(), func(tx pgx.Tx, traceID string) (*addressesv1.Address, error) {
		addressID, err := lockAddress(ctx, tx, m.GetAddressId())
		if err != nil {
			return nil, err
		}
		rows, err := loadRows(ctx, tx, addressID)
		if err != nil {
			return nil, err
		}
		at, err := classify(rows, b)
		if err != nil {
			return nil, err
		}
		merging := at.e != nil && at.l != nil
		switch {
		case merging && keep == addressesv1.Keep_KEEP_UNSPECIFIED:
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(
				"two rows meet at the boundary: keep must say whose values span the merged range"))
		case !merging && keep != addressesv1.Keep_KEEP_UNSPECIFIED:
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(
				"only one row meets at the boundary: keep must be unspecified"))
		case at.e == nil && !at.afterRow:
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(
				"the boundary is the address's first start, and an address needs a start: move it instead"))
		}

		var kept *attrRow
		var from, until *time.Time
		switch {
		case merging:
			kept, from, until = at.l, at.e.from, at.l.to
			if keep == addressesv1.Keep_KEEP_EARLIER {
				kept = at.e
			}
		case at.e != nil:
			kept, from, until = at.e, at.e.from, at.next
		default:
			kept, from, until = at.l, at.prev, at.l.to
		}
		if err := checkEtag(rows, m.Etag, kept); err != nil {
			return nil, err
		}
		if merging {
			// Delete the row not kept before extending the other; the
			// history trigger keeps it.
			dropped := at.e
			if kept == at.e {
				dropped = at.l
			}
			if _, err := tx.Exec(ctx, `DELETE FROM core.address_attributes WHERE address_attribute_id = $1`, dropped.id); err != nil {
				return nil, err
			}
		}
		if err := setRange(ctx, tx, kept.id, from, until, traceID); err != nil {
			return nil, err
		}
		return readAddress(ctx, tx, kept.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.RemoveAddressBoundaryResponse{Address: out}), nil
}

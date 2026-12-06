package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
)

// Country writes (docs/archive/country-writes/spec.md). Countries have no legal time
// and no history, so these are system-time writes. Every write locks the
// country's row first, with or without an etag, so a rename and a name
// removal can't race (docs/archive/country-writes/plan.md, finding 6). The mesh has
// no protovalidate, so the writer checks the requests itself.

// Limits from the spec, in characters, as varchar counts them.
const (
	maxCountryNameLen = 100
	maxListedNameLen  = 200
)

var countryCodePattern = regexp.MustCompile(`^[A-Z]{2}$`)

// Unique indexes whose violations mean a caller's value is in use.
const (
	idxCountriesCode    = "idx_countries_code"
	idxCountryNamesNorm = "idx_country_names_normalized"
)

// countryWrite runs fn through inTx, logging under the country's ID.
func countryWrite[T any](
	ctx context.Context,
	s *AddressServer,
	rpc string,
	header interface{ Get(string) string },
	idKey, id string,
	fn func(tx pgx.Tx, traceID string) (T, error),
) (T, error) {
	return inTx(ctx, s.db, s.logger, "country", rpc, header, idKey, id, func(tx pgx.Tx, traceID string) (T, error) {
		out, err := fn(tx, traceID)
		return out, inUse(err)
	})
}

// inUse maps a unique violation on a country's code or a normalized name to
// AlreadyExists. The writer checks both first, so this only fires when a
// concurrent write took the value in between. Other errors pass through.
func inUse(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgUniqueViolation {
		return err
	}
	switch pgErr.ConstraintName {
	case idxCountriesCode:
		return connect.NewError(connect.CodeAlreadyExists, errors.New("the country code is already in use"))
	case idxCountryNamesNorm:
		return connect.NewError(connect.CodeAlreadyExists, errors.New("the name already finds a country"))
	}
	return err
}

func invalid(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

func checkUUID(field, value string) error {
	if _, err := uuid.Parse(value); err != nil {
		return invalid("%s %q is not a UUID", field, value)
	}
	return nil
}

// checkCountryFields checks the named fields: each must be set and valid.
func checkCountryFields(f *addressesv1.CountryFields, code, name bool) error {
	if f == nil {
		f = &addressesv1.CountryFields{}
	}
	if code {
		if f.Code == nil {
			return invalid("code is required")
		}
		if !countryCodePattern.MatchString(f.GetCode()) {
			return invalid("code %q is not two capital letters", f.GetCode())
		}
	}
	if name {
		if f.Name == nil {
			return invalid("name is required")
		}
		if err := checkNameLen("name", f.GetName(), maxCountryNameLen); err != nil {
			return err
		}
	}
	return nil
}

func checkNameLen(field, name string, max int) error {
	if n := utf8.RuneCountInString(name); n < 1 || n > max {
		return invalid("%s must be 1 to %d characters, not %d", field, max, n)
	}
	return nil
}

// checkCountryMask returns which of code and name the mask names. It must
// name at least one, and nothing else.
func checkCountryMask(paths []string) (code, name bool, err error) {
	if len(paths) == 0 {
		return false, false, invalid("update_mask is required and must name code, name or both")
	}
	for _, p := range paths {
		switch p {
		case "code":
			code = true
		case "name":
			name = true
		default:
			return false, false, invalid("update_mask path %q is not a writable CountryFields field: use code or name", p)
		}
	}
	return code, name, nil
}

// lockCountry locks a country's row and returns its internal ID, code and
// version. An unknown country is NotFound.
func lockCountry(ctx context.Context, tx pgx.Tx, publicID string) (id int64, code string, version time.Time, err error) {
	err = tx.QueryRow(ctx,
		`SELECT country_id, code, system_updated_at FROM core.countries WHERE public_id = $1::uuid FOR UPDATE`,
		publicID).Scan(&id, &code, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = connect.NewError(connect.CodeNotFound, fmt.Errorf("country %s not found", publicID))
	}
	return id, code, version, err
}

// checkCountryEtag compares a sent etag with the locked row's version. A
// token that isn't a country etag is InvalidArgument; a stale one, Aborted.
func checkCountryEtag(version time.Time, token *string) error {
	if token == nil {
		return nil
	}
	sent, err := etag.DecodeVersion(etag.KindCountry, *token)
	if err != nil {
		return invalid("etag is not a country etag")
	}
	if !sent.Equal(version.Truncate(time.Microsecond)) {
		return connect.NewError(connect.CodeAborted, errors.New("the country has changed since the etag was read"))
	}
	return nil
}

// checkFindable rejects a name that core.search_normalize reduces to "": no
// lookup could find it.
func checkFindable(ctx context.Context, tx pgx.Tx, field, name string) error {
	var empty bool
	if err := tx.QueryRow(ctx, `SELECT core.search_normalize($1) = ''`, name).Scan(&empty); err != nil {
		return err
	}
	if empty {
		return invalid("%s %q has no letters or digits, so no lookup could find it", field, name)
	}
	return nil
}

// nameOwner returns the country a name already finds, by normalized name.
func nameOwner(ctx context.Context, tx pgx.Tx, name string) (id int64, code string, found bool, err error) {
	err = tx.QueryRow(ctx, `
		SELECT c.country_id, c.code
		FROM core.country_names cn JOIN core.countries c ON c.country_id = cn.country_id
		WHERE core.search_normalize(cn.name) = core.search_normalize($1)`, name).Scan(&id, &code)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", false, nil
	}
	return id, code, err == nil, err
}

func nameTaken(name, code string) error {
	return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("the name %q already finds country %s", name, code))
}

// insertName lists a name for a country and returns its internal ID.
func insertName(ctx context.Context, tx pgx.Tx, countryID int64, name, traceID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO core.country_names (country_id, name, trace_id)
		VALUES ($1, $2, $3) RETURNING country_name_id`, countryID, name, traceID).Scan(&id)
	return id, err
}

// readCountry returns a country as the reader builds it.
func readCountry(ctx context.Context, tx pgx.Tx, id int64) (*addressesv1.Country, error) {
	c := &addressesv1.Country{}
	var version time.Time
	if err := tx.QueryRow(ctx, `
		SELECT public_id::text, code, name, system_updated_at
		FROM core.countries WHERE country_id = $1`, id).Scan(&c.Id, &c.Code, &c.Name, &version); err != nil {
		return nil, err
	}
	c.Etag = etag.EncodeVersion(etag.KindCountry, version)
	return c, nil
}

// readCountryName returns a name as the reader builds it, with own computed.
func readCountryName(ctx context.Context, tx pgx.Tx, id int64) (*addressesv1.CountryName, error) {
	n := &addressesv1.CountryName{}
	err := tx.QueryRow(ctx, `
		SELECT cn.public_id::text, cn.name, c.public_id::text,
		       core.search_normalize(cn.name) = core.search_normalize(c.name)
		FROM core.country_names cn JOIN core.countries c ON c.country_id = cn.country_id
		WHERE cn.country_name_id = $1`, id).Scan(&n.Id, &n.Name, &n.CountryId, &n.Own)
	return n, err
}

// CreateCountry inserts a country and lists its own name
// (docs/archive/country-writes/spec.md, CreateCountry).
func (s *AddressServer) CreateCountry(
	ctx context.Context,
	req *connect.Request[addressesv1.CreateCountryRequest],
) (*connect.Response[addressesv1.CreateCountryResponse], error) {
	f := req.Msg.GetFields()
	if err := checkCountryFields(f, true, true); err != nil {
		return nil, err
	}
	out, err := countryWrite(ctx, s, "CreateCountry", req.Header(), "code", f.GetCode(), func(tx pgx.Tx, traceID string) (*addressesv1.Country, error) {
		if err := checkFindable(ctx, tx, "name", f.GetName()); err != nil {
			return nil, err
		}
		if _, code, found, err := nameOwner(ctx, tx, f.GetName()); err != nil || found {
			if err != nil {
				return nil, err
			}
			return nil, nameTaken(f.GetName(), code)
		}
		var id int64
		err := tx.QueryRow(ctx, `
			INSERT INTO core.countries (code, name, trace_id) VALUES ($1, $2, $3)
			RETURNING country_id`, f.GetCode(), f.GetName(), traceID).Scan(&id)
		if isUnique(err, idxCountriesCode) {
			return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("country code %s is already in use", f.GetCode()))
		}
		if err != nil {
			return nil, err
		}
		if _, err := insertName(ctx, tx, id, f.GetName(), traceID); err != nil {
			return nil, err
		}
		return readCountry(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.CreateCountryResponse{Country: out}), nil
}

// CorrectCountry overwrites the masked fields. A rename lists the new name
// unless one of the country's names already normalizes to it ("adopts" it),
// and keeps the old one (docs/archive/country-writes/spec.md, Own name).
func (s *AddressServer) CorrectCountry(
	ctx context.Context,
	req *connect.Request[addressesv1.CorrectCountryRequest],
) (*connect.Response[addressesv1.CorrectCountryResponse], error) {
	m := req.Msg
	if err := checkUUID("country_id", m.GetCountryId()); err != nil {
		return nil, err
	}
	code, name, err := checkCountryMask(m.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	f := m.GetFields()
	if err := checkCountryFields(f, code, name); err != nil {
		return nil, err
	}
	out, err := countryWrite(ctx, s, "CorrectCountry", req.Header(), "country_id", m.GetCountryId(), func(tx pgx.Tx, traceID string) (*addressesv1.Country, error) {
		id, _, version, err := lockCountry(ctx, tx, m.GetCountryId())
		if err != nil {
			return nil, err
		}
		if err := checkCountryEtag(version, m.Etag); err != nil {
			return nil, err
		}
		adopt := false
		if name {
			if err := checkFindable(ctx, tx, "name", f.GetName()); err != nil {
				return nil, err
			}
			owner, ownerCode, found, err := nameOwner(ctx, tx, f.GetName())
			if err != nil {
				return nil, err
			}
			if found && owner != id {
				return nil, nameTaken(f.GetName(), ownerCode)
			}
			adopt = found
		}

		var newCode, newName *string
		if code {
			newCode = f.Code
		}
		if name {
			newName = f.Name
		}
		_, err = tx.Exec(ctx, `
			UPDATE core.countries
			SET code = COALESCE($2, code), name = COALESCE($3, name), trace_id = $4
			WHERE country_id = $1`, id, newCode, newName, traceID)
		if isUnique(err, idxCountriesCode) {
			return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("country code %s is already in use", f.GetCode()))
		}
		if err != nil {
			return nil, err
		}
		if name && !adopt {
			if _, err := insertName(ctx, tx, id, f.GetName(), traceID); err != nil {
				return nil, err
			}
		}
		return readCountry(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.CorrectCountryResponse{Country: out}), nil
}

// DeleteCountry deletes a country, and its names by cascade, while nothing
// refers to it (docs/archive/country-writes/spec.md, DeleteCountry). No index covers
// country_id on the address tables, so a delete that succeeds scans them; the
// owner accepted that (docs/archive/country-writes/plan.md, decision 1).
func (s *AddressServer) DeleteCountry(
	ctx context.Context,
	req *connect.Request[addressesv1.DeleteCountryRequest],
) (*connect.Response[addressesv1.DeleteCountryResponse], error) {
	m := req.Msg
	if err := checkUUID("country_id", m.GetCountryId()); err != nil {
		return nil, err
	}
	_, err := countryWrite(ctx, s, "DeleteCountry", req.Header(), "country_id", m.GetCountryId(), func(tx pgx.Tx, _ string) (struct{}, error) {
		id, code, version, err := lockCountry(ctx, tx, m.GetCountryId())
		if err != nil {
			return struct{}{}, err
		}
		if err := checkCountryEtag(version, m.Etag); err != nil {
			return struct{}{}, err
		}
		if err := countryReferrers(ctx, tx, id, code); err != nil {
			return struct{}{}, err
		}
		_, err = tx.Exec(ctx, `DELETE FROM core.countries WHERE country_id = $1`, id)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation {
			// Something began referring to it after the checks.
			return struct{}{}, connect.NewError(connect.CodeFailedPrecondition,
				fmt.Errorf("cannot delete country %s: a record now refers to it", code))
		}
		return struct{}{}, err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.DeleteCountryResponse{}), nil
}

// referrerGroup is one kind of record that can refer to a row, and the
// query that lists up to $2 of them by the row's ID, $1.
type referrerGroup struct {
	kind, query string
}

// rowReferrers returns FailedPrecondition, "cannot <subject>: it is referred to
// by …", naming up to maxReferrers of each group's records, or nil when none
// refers to id. Shared by the country and administrative area writes.
func rowReferrers(ctx context.Context, tx pgx.Tx, subject string, groups []referrerGroup, id int64) error {
	var found []string
	for _, g := range groups {
		rows, err := tx.Query(ctx, g.query, id, maxReferrers+1)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			continue
		}
		more := ""
		if len(ids) > maxReferrers {
			ids, more = ids[:maxReferrers], " and more"
		}
		found = append(found, fmt.Sprintf("%s %s%s", g.kind, strings.Join(ids, ", "), more))
	}
	if len(found) == 0 {
		return nil
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"cannot %s: it is referred to by %s", subject, strings.Join(found, "; ")))
}

// addressReferrers lists the addresses whose attribute rows, current or
// historical, have column = $1. They probe each address by its address_id
// index and stop at the limit, so a refusal stays quick even without an
// index on column.
func addressReferrers(column string) []referrerGroup {
	return []referrerGroup{
		{"address", `
			SELECT a.public_id::text FROM core.addresses a
			WHERE EXISTS (SELECT 1 FROM core.address_attributes aa
			              WHERE aa.address_id = a.address_id AND aa.` + column + ` = $1)
			LIMIT $2`},
		{"old version of address", `
			SELECT a.public_id::text FROM core.addresses a
			WHERE EXISTS (SELECT 1 FROM core.address_attributes_history h
			              WHERE h.address_id = a.address_id AND h.` + column + ` = $1)
			LIMIT $2`},
	}
}

// countryGroups are the records that can refer to a country.
var countryGroups = append([]referrerGroup{
	{"administrative area", `
		SELECT code FROM core.administrative_areas WHERE country_id = $1 LIMIT $2`},
}, addressReferrers("country_id")...)

// countryReferrers returns FailedPrecondition naming up to maxReferrers of
// each kind of record that refers to the country, or nil when none does.
func countryReferrers(ctx context.Context, tx pgx.Tx, countryID int64, code string) error {
	return rowReferrers(ctx, tx, "delete country "+code, countryGroups, countryID)
}

// AddCountryName lists another name that finds the country
// (docs/archive/country-writes/spec.md, AddCountryName).
func (s *AddressServer) AddCountryName(
	ctx context.Context,
	req *connect.Request[addressesv1.AddCountryNameRequest],
) (*connect.Response[addressesv1.AddCountryNameResponse], error) {
	m := req.Msg
	if err := checkUUID("country_id", m.GetCountryId()); err != nil {
		return nil, err
	}
	if err := checkNameLen("name", m.GetName(), maxListedNameLen); err != nil {
		return nil, err
	}
	out, err := countryWrite(ctx, s, "AddCountryName", req.Header(), "country_id", m.GetCountryId(), func(tx pgx.Tx, traceID string) (*addressesv1.CountryName, error) {
		id, _, _, err := lockCountry(ctx, tx, m.GetCountryId())
		if err != nil {
			return nil, err
		}
		if err := checkFindable(ctx, tx, "name", m.GetName()); err != nil {
			return nil, err
		}
		if _, code, found, err := nameOwner(ctx, tx, m.GetName()); err != nil || found {
			if err != nil {
				return nil, err
			}
			return nil, nameTaken(m.GetName(), code)
		}
		nameID, err := insertName(ctx, tx, id, m.GetName(), traceID)
		if err != nil {
			return nil, err
		}
		return readCountryName(ctx, tx, nameID)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.AddCountryNameResponse{Name: out}), nil
}

// RemoveCountryName deletes a name, unless it's the country's own
// (docs/archive/country-writes/spec.md, RemoveCountryName).
func (s *AddressServer) RemoveCountryName(
	ctx context.Context,
	req *connect.Request[addressesv1.RemoveCountryNameRequest],
) (*connect.Response[addressesv1.RemoveCountryNameResponse], error) {
	nameID := req.Msg.GetCountryNameId()
	if err := checkUUID("country_name_id", nameID); err != nil {
		return nil, err
	}
	_, err := countryWrite(ctx, s, "RemoveCountryName", req.Header(), "country_name_id", nameID, func(tx pgx.Tx, _ string) (struct{}, error) {
		notFound := connect.NewError(connect.CodeNotFound, fmt.Errorf("country name %s not found", nameID))
		var countryID string
		err := tx.QueryRow(ctx, `
			SELECT c.public_id::text
			FROM core.country_names cn JOIN core.countries c ON c.country_id = cn.country_id
			WHERE cn.public_id = $1::uuid`, nameID).Scan(&countryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return struct{}{}, notFound
		}
		if err != nil {
			return struct{}{}, err
		}
		if _, _, _, err := lockCountry(ctx, tx, countryID); err != nil {
			return struct{}{}, err
		}
		// Checked again under the lock: a concurrent rename may have made it
		// the country's own, or a concurrent removal deleted it.
		var name string
		var own bool
		err = tx.QueryRow(ctx, `
			SELECT cn.name, core.search_normalize(cn.name) = core.search_normalize(c.name)
			FROM core.country_names cn JOIN core.countries c ON c.country_id = cn.country_id
			WHERE cn.public_id = $1::uuid`, nameID).Scan(&name, &own)
		if errors.Is(err, pgx.ErrNoRows) {
			return struct{}{}, notFound
		}
		if err != nil {
			return struct{}{}, err
		}
		if own {
			return struct{}{}, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"%q is the country's own name: rename the country first, then remove the old name", name))
		}
		_, err = tx.Exec(ctx, `DELETE FROM core.country_names WHERE public_id = $1::uuid`, nameID)
		return struct{}{}, err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.RemoveCountryNameResponse{}), nil
}

// isUnique reports whether err violates the named unique index.
func isUnique(err error, index string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == index
}

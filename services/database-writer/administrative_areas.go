package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
)

// Administrative area writes (docs/archive/administrative-area-writes/spec.md).
// Like countries, areas have no legal time and no history, so these are
// system-time writes. Every write locks the area's row FOR UPDATE first,
// with or without an etag: that waits for an address write holding the
// row FOR KEY SHARE, and holds off later ones, so the unused check can't
// race an address write (docs/archive/administrative-area-writes/plan.md, finding
// 3). The mesh has no protovalidate, so the writer checks the requests
// itself.

const (
	maxAreaCodeLen = 10
	maxAreaNameLen = 100
)

var areaCodePattern = regexp.MustCompile(`^[A-Z0-9]+(-[A-Z0-9]+)*$`)

const (
	// idxAreasCountryCode makes a code unique within its country.
	idxAreasCountryCode = "idx_administrative_areas_country_id_code"
	// fkAreaCountry is administrative_areas' foreign key to countries. Its
	// name is shared with address_attributes' key, so match the table too.
	fkAreaCountry = "fk_country_id"
)

// areaGroups are the records that make an area in use: any version of any
// address (docs/archive/administrative-area-writes/spec.md, Unused).
var areaGroups = addressReferrers("administrative_area_id")

// areaWrite runs fn through inTx, logging under the area's ID or code.
func areaWrite[T any](
	ctx context.Context,
	s *AddressServer,
	rpc string,
	header interface{ Get(string) string },
	idKey, id string,
	fn func(tx pgx.Tx, traceID string) (T, error),
) (T, error) {
	return inTx(ctx, s.db, s.logger, "administrative area", rpc, header, idKey, id, func(tx pgx.Tx, traceID string) (T, error) {
		out, err := fn(tx, traceID)
		return out, areaConstraintError(err)
	})
}

// areaConstraintError maps a unique violation on a country's area codes to
// AlreadyExists, and a missing country to InvalidArgument. The writer
// checks both first, so these only fire when a concurrent write got in
// between. Other errors pass through.
func areaConstraintError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch {
	case pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == idxAreasCountryCode:
		return connect.NewError(connect.CodeAlreadyExists, errors.New("the code is already in use in the country"))
	case pgErr.Code == pgForeignKeyViolation && pgErr.ConstraintName == fkAreaCountry &&
		pgErr.TableName == "administrative_areas":
		return invalid("country_id names no country")
	}
	return err
}

// checkAreaFields checks the named fields: each must be set and valid.
func checkAreaFields(f *addressesv1.AdministrativeAreaFields, code, name, country bool) error {
	if f == nil {
		f = &addressesv1.AdministrativeAreaFields{}
	}
	if code {
		if f.Code == nil {
			return invalid("code is required")
		}
		if len(f.GetCode()) > maxAreaCodeLen || !areaCodePattern.MatchString(f.GetCode()) {
			return invalid("code %q must be 1 to %d capital letters and digits, in parts joined by single hyphens", f.GetCode(), maxAreaCodeLen)
		}
	}
	if name {
		if f.Name == nil {
			return invalid("name is required")
		}
		if err := checkNameLen("name", f.GetName(), maxAreaNameLen); err != nil {
			return err
		}
	}
	if country {
		if f.CountryId == nil {
			return invalid("country_id is required")
		}
		if err := checkUUID("country_id", f.GetCountryId()); err != nil {
			return err
		}
	}
	return nil
}

// checkAreaMask returns which of code, name and country_id the mask names.
// It must name at least one, and nothing else.
func checkAreaMask(paths []string) (code, name, country bool, err error) {
	if len(paths) == 0 {
		return false, false, false, invalid("update_mask is required and must name any of code, name and country_id")
	}
	for _, p := range paths {
		switch p {
		case "code":
			code = true
		case "name":
			name = true
		case "country_id":
			country = true
		default:
			return false, false, false, invalid(
				"update_mask path %q is not a writable AdministrativeAreaFields field: use code, name or country_id", p)
		}
	}
	return code, name, country, nil
}

// lockedArea is an area's row as locked for a write.
type lockedArea struct {
	id, countryID int64
	code          string
	version       time.Time
}

// lockArea locks an area's row FOR UPDATE and returns it. An unknown area
// is NotFound.
func lockArea(ctx context.Context, tx pgx.Tx, publicID string) (lockedArea, error) {
	var a lockedArea
	err := tx.QueryRow(ctx, `
		SELECT administrative_area_id, country_id, code, system_updated_at
		FROM core.administrative_areas WHERE public_id = $1::uuid FOR UPDATE`,
		publicID).Scan(&a.id, &a.countryID, &a.code, &a.version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = connect.NewError(connect.CodeNotFound, fmt.Errorf("administrative area %s not found", publicID))
	}
	return a, err
}

// checkAreaEtag compares a sent etag with the locked row's version. A token
// that isn't an administrative area's is InvalidArgument; a stale one,
// Aborted.
func checkAreaEtag(version time.Time, token *string) error {
	if token == nil {
		return nil
	}
	sent, err := etag.DecodeVersion(etag.KindAdministrativeArea, *token)
	if err != nil {
		return invalid("etag is not an administrative area etag")
	}
	if !sent.Equal(version.Truncate(time.Microsecond)) {
		return connect.NewError(connect.CodeAborted, errors.New("the administrative area has changed since the etag was read"))
	}
	return nil
}

// areaCountry returns the internal ID and code of the country an area
// write names. An unknown country is InvalidArgument, as the address writes
// treat a referenced record that doesn't exist.
func areaCountry(ctx context.Context, tx pgx.Tx, publicID string) (id int64, code string, err error) {
	err = tx.QueryRow(ctx,
		`SELECT country_id, code FROM core.countries WHERE public_id = $1::uuid`, publicID).Scan(&id, &code)
	if errors.Is(err, pgx.ErrNoRows) {
		err = invalid("country_id %s names no country", publicID)
	}
	return id, code, err
}

func areaCodeTaken(code, countryCode string) error {
	return connect.NewError(connect.CodeAlreadyExists,
		fmt.Errorf("administrative area code %s is already in use in country %s", code, countryCode))
}

// readArea returns an area as the reader builds it.
func readArea(ctx context.Context, tx pgx.Tx, id int64) (*addressesv1.AdministrativeArea, error) {
	a := &addressesv1.AdministrativeArea{}
	var version time.Time
	if err := tx.QueryRow(ctx, `
		SELECT ar.public_id::text, ar.code, ar.name, c.public_id::text, ar.system_updated_at
		FROM core.administrative_areas ar JOIN core.countries c ON c.country_id = ar.country_id
		WHERE ar.administrative_area_id = $1`, id).Scan(&a.Id, &a.Code, &a.Name, &a.CountryId, &version); err != nil {
		return nil, err
	}
	a.Etag = etag.EncodeVersion(etag.KindAdministrativeArea, version)
	return a, nil
}

// CreateAdministrativeArea inserts an area
// (docs/archive/administrative-area-writes/spec.md, CreateAdministrativeArea).
func (s *AddressServer) CreateAdministrativeArea(
	ctx context.Context,
	req *connect.Request[addressesv1.CreateAdministrativeAreaRequest],
) (*connect.Response[addressesv1.CreateAdministrativeAreaResponse], error) {
	f := req.Msg.GetFields()
	if err := checkAreaFields(f, true, true, true); err != nil {
		return nil, err
	}
	out, err := areaWrite(ctx, s, "CreateAdministrativeArea", req.Header(), "code", f.GetCode(), func(tx pgx.Tx, traceID string) (*addressesv1.AdministrativeArea, error) {
		countryID, countryCode, err := areaCountry(ctx, tx, f.GetCountryId())
		if err != nil {
			return nil, err
		}
		var id int64
		err = tx.QueryRow(ctx, `
			INSERT INTO core.administrative_areas (country_id, code, name, trace_id)
			VALUES ($1, $2, $3, $4) RETURNING administrative_area_id`,
			countryID, f.GetCode(), f.GetName(), traceID).Scan(&id)
		if isUnique(err, idxAreasCountryCode) {
			return nil, areaCodeTaken(f.GetCode(), countryCode)
		}
		if err != nil {
			return nil, err
		}
		return readArea(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.CreateAdministrativeAreaResponse{AdministrativeArea: out}), nil
}

// CorrectAdministrativeArea overwrites the masked fields. Changing the code
// or the country of an area in use is refused: stored formatted addresses
// hold the code, and addresses must stay in the area's country
// (docs/archive/administrative-area-writes/spec.md, CorrectAdministrativeArea).
func (s *AddressServer) CorrectAdministrativeArea(
	ctx context.Context,
	req *connect.Request[addressesv1.CorrectAdministrativeAreaRequest],
) (*connect.Response[addressesv1.CorrectAdministrativeAreaResponse], error) {
	m := req.Msg
	if err := checkUUID("administrative_area_id", m.GetAdministrativeAreaId()); err != nil {
		return nil, err
	}
	code, name, country, err := checkAreaMask(m.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	f := m.GetFields()
	if err := checkAreaFields(f, code, name, country); err != nil {
		return nil, err
	}
	out, err := areaWrite(ctx, s, "CorrectAdministrativeArea", req.Header(), "administrative_area_id", m.GetAdministrativeAreaId(), func(tx pgx.Tx, traceID string) (*addressesv1.AdministrativeArea, error) {
		a, err := lockArea(ctx, tx, m.GetAdministrativeAreaId())
		if err != nil {
			return nil, err
		}
		if err := checkAreaEtag(a.version, m.Etag); err != nil {
			return nil, err
		}

		newCountryID := a.countryID
		var newCountryCode string
		if country {
			if newCountryID, newCountryCode, err = areaCountry(ctx, tx, f.GetCountryId()); err != nil {
				return nil, err
			}
		}
		newCode := a.code
		if code {
			newCode = f.GetCode()
		}

		// A masked value equal to the stored one isn't a change.
		var changes []string
		if newCode != a.code {
			changes = append(changes, "code")
		}
		if newCountryID != a.countryID {
			changes = append(changes, "country")
		}
		if len(changes) > 0 {
			subject := fmt.Sprintf("change the %s of administrative area %s", strings.Join(changes, " and "), a.code)
			if err := rowReferrers(ctx, tx, subject, areaGroups, a.id); err != nil {
				return nil, err
			}
		}

		var newName *string
		if name {
			newName = f.Name
		}
		_, err = tx.Exec(ctx, `
			UPDATE core.administrative_areas
			SET code = $2, country_id = $3, name = COALESCE($4, name), trace_id = $5
			WHERE administrative_area_id = $1`, a.id, newCode, newCountryID, newName, traceID)
		if isUnique(err, idxAreasCountryCode) {
			if newCountryCode == "" {
				if err := tx.QueryRow(ctx, `SELECT code FROM core.countries WHERE country_id = $1`, newCountryID).Scan(&newCountryCode); err != nil {
					return nil, err
				}
			}
			return nil, areaCodeTaken(newCode, newCountryCode)
		}
		if err != nil {
			return nil, err
		}
		return readArea(ctx, tx, a.id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.CorrectAdministrativeAreaResponse{AdministrativeArea: out}), nil
}

// DeleteAdministrativeArea deletes an area while no address uses it
// (docs/archive/administrative-area-writes/spec.md, DeleteAdministrativeArea).
func (s *AddressServer) DeleteAdministrativeArea(
	ctx context.Context,
	req *connect.Request[addressesv1.DeleteAdministrativeAreaRequest],
) (*connect.Response[addressesv1.DeleteAdministrativeAreaResponse], error) {
	m := req.Msg
	if err := checkUUID("administrative_area_id", m.GetAdministrativeAreaId()); err != nil {
		return nil, err
	}
	_, err := areaWrite(ctx, s, "DeleteAdministrativeArea", req.Header(), "administrative_area_id", m.GetAdministrativeAreaId(), func(tx pgx.Tx, _ string) (struct{}, error) {
		a, err := lockArea(ctx, tx, m.GetAdministrativeAreaId())
		if err != nil {
			return struct{}{}, err
		}
		if err := checkAreaEtag(a.version, m.Etag); err != nil {
			return struct{}{}, err
		}
		if err := rowReferrers(ctx, tx, "delete administrative area "+a.code, areaGroups, a.id); err != nil {
			return struct{}{}, err
		}
		_, err = tx.Exec(ctx, `DELETE FROM core.administrative_areas WHERE administrative_area_id = $1`, a.id)
		return struct{}{}, err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&addressesv1.DeleteAdministrativeAreaResponse{}), nil
}

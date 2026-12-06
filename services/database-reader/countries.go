package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
)

// Reference reads for countries and administrative areas
// (docs/archive/countries-and-administrative-areas/spec.md, "Read APIs"). Like
// GetLandUses they are unpaginated and keyed by ID.

// countryColumns selects a country c for scanCountry.
const countryColumns = `c.public_id::text, c.code, c.name, c.system_updated_at`

// GetCountries returns every country, keyed by public_id.
func (s *APIServer) GetCountries(
	ctx context.Context,
	_ *connect.Request[addressesv1.GetCountriesRequest],
) (*connect.Response[addressesv1.GetCountriesResponse], error) {
	rows, err := s.db.Query(ctx, `SELECT `+countryColumns+` FROM core.countries c`)
	if err != nil {
		return nil, s.internal("query countries", err)
	}
	countries, err := pgx.CollectRows(rows, scanCountry)
	if err != nil {
		return nil, s.internal("read countries", err)
	}
	out := make(map[string]*addressesv1.Country, len(countries))
	for _, c := range countries {
		out[c.Id] = c
	}
	return connect.NewResponse(&addressesv1.GetCountriesResponse{Countries: out}), nil
}

// GetAdministrativeAreas returns one country's areas, keyed by public_id.
// The mesh has no protovalidate, so it checks country_id itself.
func (s *APIServer) GetAdministrativeAreas(
	ctx context.Context,
	req *connect.Request[addressesv1.GetAdministrativeAreasRequest],
) (*connect.Response[addressesv1.GetAdministrativeAreasResponse], error) {
	countryID := req.Msg.GetCountryId()
	if _, err := uuid.Parse(countryID); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("country_id %q is not a UUID", countryID))
	}

	id, err := s.lookupCountry(ctx, countryID)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(ctx, `SELECT public_id::text, code, name, system_updated_at
		FROM core.administrative_areas WHERE country_id = $1`, id)
	if err != nil {
		return nil, s.internal("query administrative areas", err)
	}
	areas, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*addressesv1.AdministrativeArea, error) {
		a := &addressesv1.AdministrativeArea{CountryId: countryID}
		var version time.Time
		if err := row.Scan(&a.Id, &a.Code, &a.Name, &version); err != nil {
			return nil, err
		}
		a.Etag = etag.EncodeVersion(etag.KindAdministrativeArea, version)
		return a, nil
	})
	if err != nil {
		return nil, s.internal("read administrative areas", err)
	}
	out := make(map[string]*addressesv1.AdministrativeArea, len(areas))
	for _, a := range areas {
		out[a.Id] = a
	}
	return connect.NewResponse(&addressesv1.GetAdministrativeAreasResponse{AdministrativeAreas: out}), nil
}

// GetCountriesByName matches each name through core.country_names, ignoring
// case, punctuation and spacing, and keys the result by the name as sent. The
// unique index on the normalized name means each name finds at most one
// country.
func (s *APIServer) GetCountriesByName(
	ctx context.Context,
	req *connect.Request[addressesv1.GetCountriesByNameRequest],
) (*connect.Response[addressesv1.GetCountriesByNameResponse], error) {
	out := make(map[string]*addressesv1.Country)
	if len(req.Msg.GetNames()) == 0 {
		return connect.NewResponse(&addressesv1.GetCountriesByNameResponse{Countries: out}), nil
	}
	rows, err := s.db.Query(ctx, `
		SELECT n.input, `+countryColumns+`
		FROM unnest($1::text[]) AS n(input)
		JOIN core.country_names cn
		  ON core.search_normalize(cn.name) = core.search_normalize(n.input)
		JOIN core.countries c ON c.country_id = cn.country_id`, req.Msg.GetNames())
	if err != nil {
		return nil, s.internal("query country names", err)
	}
	defer rows.Close()
	for rows.Next() {
		var input string
		var version time.Time
		c := &addressesv1.Country{}
		if err := rows.Scan(&input, &c.Id, &c.Code, &c.Name, &version); err != nil {
			return nil, s.internal("read country names", err)
		}
		c.Etag = etag.EncodeVersion(etag.KindCountry, version)
		out[input] = c
	}
	if err := rows.Err(); err != nil {
		return nil, s.internal("read country names", err)
	}
	return connect.NewResponse(&addressesv1.GetCountriesByNameResponse{Countries: out}), nil
}

// GetCountryNames returns one country's names, keyed by public_id, with own
// computed by comparing normalized names (docs/archive/country-writes/spec.md, Own
// name): no column marks it.
func (s *APIServer) GetCountryNames(
	ctx context.Context,
	req *connect.Request[addressesv1.GetCountryNamesRequest],
) (*connect.Response[addressesv1.GetCountryNamesResponse], error) {
	countryID := req.Msg.GetCountryId()
	if _, err := uuid.Parse(countryID); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("country_id %q is not a UUID", countryID))
	}
	id, err := s.lookupCountry(ctx, countryID)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(ctx, `
		SELECT cn.public_id::text, cn.name,
		       core.search_normalize(cn.name) = core.search_normalize(c.name)
		FROM core.country_names cn
		JOIN core.countries c ON c.country_id = cn.country_id
		WHERE cn.country_id = $1`, id)
	if err != nil {
		return nil, s.internal("query country names", err)
	}
	names, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*addressesv1.CountryName, error) {
		n := &addressesv1.CountryName{CountryId: countryID}
		return n, row.Scan(&n.Id, &n.Name, &n.Own)
	})
	if err != nil {
		return nil, s.internal("read country names", err)
	}
	out := make(map[string]*addressesv1.CountryName, len(names))
	for _, n := range names {
		out[n.Id] = n
	}
	return connect.NewResponse(&addressesv1.GetCountryNamesResponse{Names: out}), nil
}

// lookupCountry returns the internal ID of the country with this public_id,
// which the caller has checked is a UUID. An unknown country is NotFound.
func (s *APIServer) lookupCountry(ctx context.Context, countryID string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `SELECT country_id FROM core.countries WHERE public_id = $1::uuid`, countryID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeNotFound, fmt.Errorf("country_id %s names no country", countryID))
	}
	if err != nil {
		return 0, s.internal("look up country", err)
	}
	return id, nil
}

// scanCountry builds a Country from a row selected with countryColumns.
func scanCountry(row pgx.CollectableRow) (*addressesv1.Country, error) {
	c := &addressesv1.Country{}
	var version time.Time
	if err := row.Scan(&c.Id, &c.Code, &c.Name, &version); err != nil {
		return nil, err
	}
	c.Etag = etag.EncodeVersion(etag.KindCountry, version)
	return c, nil
}

// internal logs a database error and returns a CodeInternal error that
// doesn't leak it.
func (s *APIServer) internal(what string, err error) error {
	s.logger.Error("failed to "+what, slog.Any("error", err))
	return connect.NewError(connect.CodeInternal, fmt.Errorf("database error"))
}

// Package addressrow reads one address as of one legal row, with its legal
// bounds and etag (docs/archive/address-writes/spec.md). The database reader uses it
// for reads and the database writer to return the row it wrote, so a write
// returns exactly what a read would.
package addressrow

import (
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/genproto/googleapis/type/latlng"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
)

// Columns selects one address row for Scan. The query must name the identity
// row a (core.addresses), the attribute row aa (core.address_attributes), and
// LEFT JOIN the administrative area ar, its own country arc, and the
// address's country c, as Joins does. The area's country needn't be the
// address's (docs/archive/countries-and-administrative-areas/spec.md).
// The country and the area carry their own etags
// (docs/archive/country-writes/spec.md and
// docs/archive/administrative-area-writes/spec.md, Etag).
// Extension functions name their schema, so the query doesn't depend on the
// session's search_path.
const Columns = `a.public_id::text, aa.formatted_address,
		       aa.address_line_1, aa.address_line_2, aa.address_line_3,
		       aa.locality, aa.sublocality, aa.postal_code,
		       ar.public_id::text, ar.code, ar.name, arc.public_id::text, ar.system_updated_at,
		       c.public_id::text, c.code, c.name, c.system_updated_at,
		       extensions.ST_Y(aa.coordinates), extensions.ST_X(aa.coordinates),
		       lower(aa.legal_valid_range), upper(aa.legal_valid_range), aa.system_updated_at`

// Joins adds the administrative area, the area's country and the address's
// country to a query over aa.
const Joins = `
		LEFT JOIN core.administrative_areas ar ON ar.administrative_area_id = aa.administrative_area_id
		LEFT JOIN core.countries arc ON arc.country_id = ar.country_id
		LEFT JOIN core.countries c ON c.country_id = aa.country_id`

// Scan builds an Address from a row selected with Columns.
func Scan(row pgx.Row) (*addressesv1.Address, error) {
	a := &addressesv1.Address{}
	var areaID, areaCode, areaName, areaCountryID, countryID, countryCode, countryName *string
	var lat, lng *float64
	var legalFrom, legalTo *time.Time
	var version time.Time
	var areaVersion, countryVersion *time.Time
	if err := row.Scan(&a.AddressId, &a.FormattedAddress,
		&a.AddressLine_1, &a.AddressLine_2, &a.AddressLine_3,
		&a.Locality, &a.Sublocality, &a.PostalCode,
		&areaID, &areaCode, &areaName, &areaCountryID, &areaVersion, &countryID, &countryCode, &countryName, &countryVersion,
		&lat, &lng, &legalFrom, &legalTo, &version); err != nil {
		return nil, err
	}
	if areaCode != nil {
		a.AdministrativeArea = &addressesv1.AdministrativeArea{
			Id: deref(areaID), Code: *areaCode, Name: deref(areaName), CountryId: deref(areaCountryID),
		}
		if areaVersion != nil {
			a.AdministrativeArea.Etag = etag.EncodeVersion(etag.KindAdministrativeArea, *areaVersion)
		}
	}
	if countryCode != nil {
		a.Country = &addressesv1.Country{Id: deref(countryID), Code: *countryCode, Name: deref(countryName)}
		if countryVersion != nil {
			a.Country.Etag = etag.EncodeVersion(etag.KindCountry, *countryVersion)
		}
	}
	if lat != nil && lng != nil {
		a.Coordinates = &latlng.LatLng{Latitude: *lat, Longitude: *lng}
	}
	if legalFrom != nil {
		a.LegalValidFrom = timestamppb.New(*legalFrom)
	}
	if legalTo != nil {
		a.LegalValidTo = timestamppb.New(*legalTo)
	}
	a.Etag = etag.Encode(etag.KindAddress, legalFrom, version)
	return a, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

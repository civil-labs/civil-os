package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"

	"github.com/civil-labs/civil-os/internal/etag"
	affordancesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1"
)

// GetAffordanceTypes returns every affordance type, keyed by public ID
// (docs/archive/affordance-type-writes/spec.md, GetAffordanceTypes). legacy_id isn't
// returned.
func (s *APIServer) GetAffordanceTypes(
	ctx context.Context,
	req *connect.Request[affordancesv1.GetAffordanceTypesRequest],
) (*connect.Response[affordancesv1.GetAffordanceTypesResponse], error) {
	s.logger.Debug("received GetAffordanceTypes request")

	rows, err := s.db.Query(ctx, `
		SELECT public_id::text, name, COALESCE(code, ''), COALESCE(description, ''),
		       requires_zoning, system_updated_at
		FROM core.affordance_types
	`)
	if err != nil {
		s.logger.Error("failed to query affordance types", slog.Any("error", err))
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("database query error"))
	}
	defer rows.Close()

	types := make(map[string]*affordancesv1.AffordanceType)
	for rows.Next() {
		t := &affordancesv1.AffordanceType{}
		var version time.Time
		if err := rows.Scan(&t.Id, &t.Name, &t.Code, &t.Description, &t.RequiresZoning, &version); err != nil {
			s.logger.Error("failed to scan affordance type row", slog.Any("error", err))
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("data scanning error"))
		}
		t.Etag = etag.EncodeVersion(etag.KindAffordanceType, version)
		types[t.Id] = t
	}
	if err := rows.Err(); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("error reading database rows"))
	}

	return connect.NewResponse(&affordancesv1.GetAffordanceTypesResponse{
		AffordanceTypes: types,
	}), nil
}

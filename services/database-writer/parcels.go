package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
)

// Unit conversions are the exact inverses of the reader's (services/database-reader/parcels.go),
// so a value written in feet reads back unchanged.
const (
	feetPerMeter             = 3.28084
	squareFeetPerSquareMeter = 10.7639
)

// ParcelServer implements ParcelsWriteService.
type ParcelServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

// CreateParcel, CorrectParcel and CorrectParcelGeometry are written in the
// next commit (docs/parcel-writes/plan.md, step 2.3).
func (s *ParcelServer) CreateParcel(context.Context, *connect.Request[parcelsv1.CreateParcelRequest]) (*connect.Response[parcelsv1.CreateParcelResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("CreateParcel is not implemented yet"))
}

func (s *ParcelServer) CorrectParcel(context.Context, *connect.Request[parcelsv1.CorrectParcelRequest]) (*connect.Response[parcelsv1.CorrectParcelResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("CorrectParcel is not implemented yet"))
}

func (s *ParcelServer) CorrectParcelGeometry(context.Context, *connect.Request[parcelsv1.CorrectParcelGeometryRequest]) (*connect.Response[parcelsv1.CorrectParcelGeometryResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("CorrectParcelGeometry is not implemented yet"))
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

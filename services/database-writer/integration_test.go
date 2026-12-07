//go:build integration

package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func startWriter(t *testing.T) (parcelsv1connect.ParcelsWriteServiceClient, *pgxpool.Pool) {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return parcelsv1connect.NewParcelsWriteServiceClient(http.DefaultClient, srv.URL), pool
}

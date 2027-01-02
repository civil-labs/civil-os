//go:build integration

package main

import (
	"context"
	"log/slog"
	"testing"

	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// runOn runs the writer as main does, on db, and returns its URL.
func runOn(t *testing.T, db tu.Database) string {
	t.Helper()
	url, _ := tu.RunService(t, func(ctx context.Context, port uint16) error {
		c := &Config{
			Port:         port,
			DatabaseHost: db.Host, DatabasePort: db.Port, DatabaseName: db.Name,
			DatabaseUsername: db.User, DatabasePassword: db.Password,
		}
		return run(ctx, c, slog.New(slog.DiscardHandler))
	})
	return url
}

func TestHealthFollowsTheDatabase(t *testing.T) {
	proxy, db := tu.StartProxy(t, tu.EmptyDatabase(t))
	tu.CheckOutages(t, proxy, runOn(t, db))
}

func TestBusyIsStillReady(t *testing.T) {
	db := tu.FixtureDatabase(t)
	tu.CheckBusy(t, db, runOn(t, db), "core.land_use_types",
		"/civil.mesh.landuses.v1.LandUsesWriteService/CreateLandUseType", `{"fields":{"name":"Busy","code":"BUSY"}}`)
}

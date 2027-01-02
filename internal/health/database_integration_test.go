//go:build integration

package health_test

import (
	"log/slog"
	"net/http"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/civil-labs/civil-os/internal/health"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

func startDatabase(t *testing.T, db tu.Database) *health.Database {
	t.Helper()
	config, err := pgx.ParseConfig(db.URL())
	if err != nil {
		t.Fatal(err)
	}
	d := health.NewDatabase(config)
	t.Cleanup(d.Close)
	return d
}

// The database goes away and comes back, by closing connections and by not
// answering them.
func TestDatabaseOutages(t *testing.T) {
	proxy, db := tu.StartProxy(t, tu.EmptyDatabase(t))
	mux := http.NewServeMux()
	health.New(startDatabase(t, db).Ping, slog.New(slog.DiscardHandler)).Register(mux)
	tu.CheckOutages(t, proxy, tu.Serve(t, mux))
}

// A restart that no check saw doesn't fail the next one.
func TestDatabaseReconnects(t *testing.T) {
	proxy, db := tu.StartProxy(t, tu.EmptyDatabase(t))
	d := startDatabase(t, db)
	if err := d.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	proxy.Cut()
	proxy.Restore()
	if err := d.Ping(t.Context()); err != nil {
		t.Errorf("first ping after a restart: %v", err)
	}
}

// Pings at once share one connection.
func TestDatabaseConcurrentPings(t *testing.T) {
	db := tu.EmptyDatabase(t)
	d := startDatabase(t, db)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := d.Ping(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var n int
	if err := db.Pool(t).QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d connections, %v; want 1", n, err)
	}
}

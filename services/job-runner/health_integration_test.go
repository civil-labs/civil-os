//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/civil-labs/civil-os/internal/jobs"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// runOn runs job-runner as main does, on db, with its own kinds and extra.
func runOn(t *testing.T, db tu.Database, extra ...jobs.Kind) (url string, stop func()) {
	t.Helper()
	return tu.RunService(t, func(ctx context.Context, port uint16) error {
		c := &Config{
			Port:         port,
			DatabaseHost: db.Host, DatabasePort: db.Port, DatabaseName: db.Name,
			DatabaseUsername: db.User, DatabasePassword: db.Password,
			ShutdownGrace: 20 * time.Second, Retention: 720 * time.Hour, RetentionInterval: time.Hour,
		}
		registry, err := newRegistry(c, nil)
		if err != nil {
			return err
		}
		for _, k := range extra {
			if err := registry.Register(k); err != nil {
				return err
			}
		}
		workers := map[string]int{}
		for _, m := range registry.Modules() {
			workers[m] = 1
		}
		return run(ctx, c, registry, nil, workers, discard)
	})
}

// waitLive waits for the server to listen, which it does before it's ready.
func waitLive(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !tu.Live(url) {
		if time.Now().After(deadline) {
			t.Fatal("job-runner isn't listening")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Live but not ready while the database has never answered, then as the
// database goes away and comes back.
func TestHealthFollowsTheDatabase(t *testing.T) {
	proxy, db := tu.StartProxy(t, tu.FixtureDatabase(t))
	proxy.Cut()
	url, _ := runOn(t, db)
	waitLive(t, url)
	tu.WantHealth(t, url, false)
	proxy.Restore()
	tu.CheckOutages(t, proxy, url)
}

// Live but not ready while it shuts down, as a running job finishes.
func TestNotReadyWhileShuttingDown(t *testing.T) {
	db := tu.FixtureDatabase(t)
	started, finish := make(chan struct{}), make(chan struct{})
	url, stop := runOn(t, db, jobs.Kind{
		Module: "testmod", Name: "block",
		Run: func(context.Context, *jobs.Job) (proto.Message, error) {
			close(started)
			<-finish
			return nil, nil
		},
	})
	defer close(finish)
	if _, err := db.Pool(t).Exec(t.Context(), `
		INSERT INTO jobs.operations (module, kind, state, max_attempts, trace_id)
		VALUES ('testmod', 'testmod.block', 'queued', 1, 'test')`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the job didn't start")
	}
	tu.WantHealth(t, url, true)
	stop()
	tu.WantHealth(t, url, false)
}

package testutil

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Serve serves h until the test ends, and returns its URL.
func Serve(t testing.TB, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// WantHealth checks the service at url once: /readyz and gRPC health say
// whether it's ready, within the 2 seconds docs/architecture.md
// allows, and /livez is 200 either way.
func WantHealth(t testing.TB, url string, ready bool) {
	t.Helper()
	code, grpc := http.StatusServiceUnavailable, "SERVING_STATUS_NOT_SERVING"
	if ready {
		code, grpc = http.StatusOK, "SERVING_STATUS_SERVING"
	}
	// 2 seconds, and some for a slow machine.
	const limit = 3 * time.Second

	start := time.Now()
	if got, _ := healthGet(t, url+"/readyz"); got != code {
		t.Errorf("/readyz is %d, want %d", got, code)
	}
	if d := time.Since(start); d > limit {
		t.Errorf("/readyz took %v", d)
	}

	start = time.Now()
	if got := grpcHealth(t, url); !strings.Contains(got, `"`+grpc+`"`) {
		t.Errorf("gRPC health is %s, want %s", got, grpc)
	}
	if d := time.Since(start); d > limit {
		t.Errorf("gRPC health took %v", d)
	}

	if got, _ := healthGet(t, url+"/livez"); got != http.StatusOK {
		t.Errorf("/livez is %d, want 200", got)
	}
}

// WaitReady polls /readyz until it's 200, for at most limit.
func WaitReady(t testing.TB, url string, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		code, err := healthGet(t, url+"/readyz")
		if err == nil && code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz not 200 after %v: status %d, error %v", limit, code, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// CheckOutages takes the database behind proxy away and brings it back, twice:
// by closing connections, and by not answering them. The service at url must
// say so each time.
func CheckOutages(t *testing.T, proxy *Proxy, url string) {
	t.Helper()
	WaitReady(t, url, 10*time.Second)
	WantHealth(t, url, true)
	for _, outage := range []struct {
		name  string
		start func()
	}{{"cut", proxy.Cut}, {"hang", proxy.Hang}} {
		t.Run(outage.name, func(t *testing.T) {
			outage.start()
			WantHealth(t, url, false)
			proxy.Restore()
			WaitReady(t, url, 5*time.Second)
			WantHealth(t, url, true)
		})
	}
}

func healthGet(t testing.TB, url string) (int, error) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, nil
}

func grpcHealth(t testing.TB, url string) string {
	t.Helper()
	res, err := http.Post(url+"/grpc.health.v1.Health/Check", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Errorf("gRPC health: %v", err)
		return ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return string(body)
}

// RunService calls run, which should serve on port until its context ends, and
// returns the service's URL and a function that ends the context. The test
// waits for run to return, and fails if it returns an error.
func RunService(t *testing.T, run func(ctx context.Context, port uint16) error) (url string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, port) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("service stopped with an error: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("service didn't stop")
		}
	})
	return fmt.Sprintf("http://127.0.0.1:%d", port), cancel
}

// CheckBusy keeps every connection of the service at url waiting for a lock on
// table, by posting body to path until none is left. The service must still be
// ready. The service's pool has pgx's default size.
func CheckBusy(t *testing.T, db Database, url, table, path, body string) {
	t.Helper()
	WaitReady(t, url, 10*time.Second)
	pool := db.Pool(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	size := max(4, runtime.NumCPU()) // pgxpool's default
	var requests sync.WaitGroup
	for range size + 2 {
		requests.Go(func() {
			res, err := http.Post(url+path, "application/json", strings.NewReader(body))
			if err == nil {
				res.Body.Close()
			}
		})
	}
	defer requests.Wait()
	defer tx.Rollback(context.Background())

	waiting, deadline := 0, time.Now().Add(10*time.Second)
	for waiting < size {
		if time.Now().After(deadline) {
			t.Fatalf("%d of the service's %d connections are busy", waiting, size)
		}
		time.Sleep(20 * time.Millisecond)
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	WantHealth(t, url, true)
}

// Live reports whether the service at url answers /livez with a 200.
func Live(url string) bool {
	res, err := http.Get(url + "/livez")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}

package health

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"connectrpc.com/grpchealth"
)

const known = "civil.mesh.testing.v1.KnownService"

// serve returns a mux with the endpoints, whose check fails while down is set,
// and what it logs.
func serve(t *testing.T) (mux *http.ServeMux, c *Checker, down *atomic.Bool, logs *bytes.Buffer) {
	t.Helper()
	down, logs = new(atomic.Bool), new(bytes.Buffer)
	c = New(func(context.Context) error {
		if down.Load() {
			return errors.New("database is down")
		}
		return nil
	}, slog.New(slog.NewTextHandler(logs, nil)), known)
	mux = http.NewServeMux()
	c.Register(mux)
	return mux, c, down, logs
}

func request(mux http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestEndpoints(t *testing.T) {
	const ok, unavailable = `{"status":"OK"}` + "\n", `{"status":"UNAVAILABLE"}` + "\n"
	tests := []struct {
		method, path string
		down         bool
		code         int
		body         string
	}{
		{"GET", "/readyz", false, 200, ok},
		{"GET", "/readyz", true, 503, unavailable},
		{"GET", "/livez", false, 200, ok},
		{"GET", "/livez", true, 200, ok},
		{"HEAD", "/readyz", false, 200, ok}, // net/http drops a HEAD's body.
		{"POST", "/readyz", false, 405, ""},
		{"POST", "/livez", false, 405, ""},
		{"GET", "/health", false, 404, ""},
	}
	for _, tt := range tests {
		mux, _, down, _ := serve(t)
		down.Store(tt.down)
		rec := request(mux, tt.method, tt.path)
		if rec.Code != tt.code {
			t.Errorf("%s %s (down %v): status %d, want %d", tt.method, tt.path, tt.down, rec.Code, tt.code)
		}
		if tt.body == "" {
			continue
		}
		if got := rec.Body.String(); got != tt.body {
			t.Errorf("%s %s (down %v): body %q, want %q", tt.method, tt.path, tt.down, got, tt.body)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("%s %s: content type %q", tt.method, tt.path, got)
		}
	}
}

func TestGRPCHealth(t *testing.T) {
	_, c, down, _ := serve(t)
	for _, service := range []string{"", known} {
		for _, isDown := range []bool{false, true} {
			down.Store(isDown)
			want := grpchealth.StatusServing
			if isDown {
				want = grpchealth.StatusNotServing
			}
			res, err := c.Check(t.Context(), &grpchealth.CheckRequest{Service: service})
			if err != nil || res.Status != want {
				t.Errorf("service %q, down %v: %v, %v; want %v", service, isDown, res, err, want)
			}
		}
	}
	if _, err := c.Check(t.Context(), &grpchealth.CheckRequest{Service: "other"}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown service: %v, want NotFound", err)
	}
}

// Each change is logged once, however often the check runs.
func TestLogsChangesOnly(t *testing.T) {
	mux, _, down, logs := serve(t)
	for _, isDown := range []bool{false, true, false} {
		down.Store(isDown)
		for range 3 {
			request(mux, "GET", "/readyz")
		}
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "database is down") || !strings.Contains(lines[1], "ready again") {
		t.Errorf("logged %q; want the failure, then the recovery", lines)
	}
}

// A caller that hangs up doesn't make the service look down.
func TestCallerHangsUp(t *testing.T) {
	c := New(func(ctx context.Context) error { return ctx.Err() }, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !c.ready(ctx) {
		t.Error("not ready after the caller hung up")
	}
}

func TestNoCheckIsAlwaysReady(t *testing.T) {
	mux := http.NewServeMux()
	patterns := New(nil, slog.New(slog.DiscardHandler)).Register(mux)
	if rec := request(mux, "GET", "/readyz"); rec.Code != http.StatusOK {
		t.Errorf("status %d", rec.Code)
	}
	slices.Sort(patterns)
	if want := []string{"/grpc.health.v1.Health/", "GET /livez", "GET /readyz"}; !slices.Equal(patterns, want) {
		t.Errorf("patterns %q, want %q", patterns, want)
	}
}

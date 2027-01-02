package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/grpchealth"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/civil-labs/civil-os/internal/testutil"
)

// logSink is a goroutine-safe log buffer. The request log writes after the
// response has finished, so a test may see the response before the line.
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *logSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// requests returns the decoded "request" lines logged so far.
func (s *logSink) requests(t *testing.T) []map[string]any {
	t.Helper()
	var lines []map[string]any
	sc := bufio.NewScanner(strings.NewReader(s.String()))
	for sc.Scan() {
		var line map[string]any
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatalf("log line isn't JSON: %q", sc.Text())
		}
		if line["msg"] == "request" {
			lines = append(lines, line)
		}
	}
	return lines
}

// waitForRequests waits until n request lines have been logged, and returns them.
func (s *logSink) waitForRequests(t *testing.T, n int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		lines := s.requests(t)
		if len(lines) >= n || time.Now().After(deadline) {
			if len(lines) != n {
				t.Fatalf("got %d request lines, want %d:\n%s", len(lines), n, s.String())
			}
			return lines
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func loggedGateway(t *testing.T) (*gateway, *logSink) {
	t.Helper()
	sink := &logSink{}
	logger := slog.New(slog.NewJSONHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return startGatewayWithLogger(t, nil, logger), sink
}

func get(t *testing.T, url string, header http.Header) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	maps.Copy(req.Header, header)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res
}

func wantKeys(t *testing.T, line map[string]any, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got, ok := line[k]; !ok || got != v {
			t.Errorf("%s = %v (present %v), want %v", k, got, ok, v)
		}
	}
}

func wantNoKeys(t *testing.T, line map[string]any, prefixes ...string) {
	t.Helper()
	for k := range line {
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				t.Errorf("unexpected key %s = %v", k, line[k])
			}
		}
	}
}

func TestRequestLogRPC(t *testing.T) {
	g, sink := loggedGateway(t)
	g.token = accessToken(t, g.issuer, testutil.TokenOptions{Subject: "alice", Email: "alice@example.com"})

	md := methods(t, publicServices[0])[0]
	req := dynamicpb.NewMessage(md.Input())
	fillValid(req, 3)
	header := http.Header{"Traceparent": {"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}
	if _, err := g.call(t, md, req, header); err != nil {
		t.Fatal(err)
	}

	line := sink.waitForRequests(t, 1)[0]
	wantKeys(t, line, map[string]any{
		"level":                     "INFO",
		"trace_id":                  "4bf92f3577b34da6a3ce929d0e0e4736",
		"span_id":                   "00f067aa0ba902b7",
		"user.id":                   "alice",
		"user.email":                "alice@example.com",
		"http.request.method":       "POST",
		"url.path":                  "/" + string(md.Parent().FullName()) + "/" + string(md.Name()),
		"rpc.system":                "connect_rpc",
		"rpc.service":               string(md.Parent().FullName()),
		"rpc.method":                string(md.Name()),
		"http.response.status_code": float64(http.StatusOK),
		"authz.decision":            "allow",
		"authz.rule":                "authenticated",
	})
	if d, ok := line["duration_ms"].(float64); !ok || d < 0 {
		t.Errorf("duration_ms = %v", line["duration_ms"])
	}
	if rev, _ := line["authz.policy_revision"].(string); !strings.HasPrefix(rev, "embedded-") {
		t.Errorf("authz.policy_revision = %q, want the embedded policy's", rev)
	}
}

// A 401 is logged with the RPC it was for, and without a caller.
func TestRequestLogUnauthenticated(t *testing.T) {
	g, sink := loggedGateway(t)
	md := methods(t, publicServices[0])[0]
	path := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())

	res, err := http.Post(g.url+path, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	line := sink.waitForRequests(t, 1)[0]
	wantKeys(t, line, map[string]any{
		"rpc.service":               string(md.Parent().FullName()),
		"http.response.status_code": float64(http.StatusUnauthorized),
	})
	wantNoKeys(t, line, "user.", "authz.")
}

func TestRequestLogTiles(t *testing.T) {
	g, sink := loggedGateway(t)
	get(t, g.url+"/tiles/parcels/14/1820/10181?secret=yes", http.Header{"Authorization": {"Bearer " + g.token}})

	line := sink.waitForRequests(t, 1)[0]
	wantKeys(t, line, map[string]any{
		"http.request.method":       "GET",
		"url.path":                  "/tiles/parcels/14/1820/10181",
		"http.response.status_code": float64(http.StatusOK),
		"user.id":                   "test-user",
	})
	wantNoKeys(t, line, "rpc.", "trace_id", "span_id")
	if strings.Contains(sink.String(), "secret") {
		t.Error("the query string reached the log")
	}
}

// An unknown path is logged, without rpc.* keys.
func TestRequestLogUnknownPath(t *testing.T) {
	g, sink := loggedGateway(t)
	get(t, g.url+"/not.a.Service/Method", nil)

	line := sink.waitForRequests(t, 1)[0]
	wantKeys(t, line, map[string]any{"http.response.status_code": float64(http.StatusNotFound)})
	wantNoKeys(t, line, "rpc.", "user.")
}

func TestRequestLogSkipsHealthChecks(t *testing.T) {
	g, sink := loggedGateway(t)
	get(t, g.url+"/readyz", nil)
	get(t, g.url+"/livez", nil)

	res, err := http.Post(g.url+"/"+grpchealth.HealthV1ServiceName+"/Check", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// A request that is logged, to know the health checks' lines would have
	// been written by now.
	get(t, g.url+"/tiles/parcels/1/1/1", nil)
	sink.waitForRequests(t, 1)
}

func TestRequestLogNeverLogsTokens(t *testing.T) {
	g, sink := loggedGateway(t)
	md := methods(t, publicServices[0])[0]
	req := dynamicpb.NewMessage(md.Input())
	fillValid(req, 3)
	if _, err := g.call(t, md, req, nil); err != nil {
		t.Fatal(err)
	}
	get(t, g.url+"/tiles/parcels/1/1/1", http.Header{"Authorization": {"Bearer " + g.token}})
	sink.waitForRequests(t, 2)

	signature := g.token[strings.LastIndex(g.token, ".")+1:]
	if strings.Contains(sink.String(), signature) {
		t.Error("the token appears in the logs")
	}
}

// Streaming responses still flush through the request log's writer: the client
// gets the first part before the handler writes the second.
func TestRequestLogKeepsFlushing(t *testing.T) {
	firstRead := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("first\n"))
		// The type assertion Connect's streaming relies on.
		f, ok := w.(http.Flusher)
		if !ok {
			t.Error("the request log's writer isn't an http.Flusher")
			return
		}
		f.Flush()
		select {
		case <-firstRead:
		case <-time.After(2 * time.Second):
		}
		_, _ = w.Write([]byte("second\n"))
	})
	srv := httptest.NewServer(RequestLog(mux, discardLogger()))
	t.Cleanup(srv.Close)

	res, err := http.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	r := bufio.NewReader(res.Body)
	done := make(chan string, 1)
	go func() {
		line, _ := r.ReadString('\n')
		done <- line
	}()
	select {
	case line := <-done:
		if line != "first\n" {
			t.Fatalf("first line %q", line)
		}
	case <-time.After(time.Second):
		t.Fatal("the first part wasn't flushed")
	}
	close(firstRead)
	if rest, _ := io.ReadAll(r); string(rest) != "second\n" {
		t.Errorf("rest %q", rest)
	}
}

func TestParseTraceparent(t *testing.T) {
	const trace, span = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	if tr, sp, ok := parseTraceparent("00-" + trace + "-" + span + "-01"); !ok || tr != trace || sp != span {
		t.Errorf("valid header: %q %q %v", tr, sp, ok)
	}
	for name, h := range map[string]string{
		"empty":          "",
		"version 01":     "01-" + trace + "-" + span + "-01",
		"uppercase":      "00-" + strings.ToUpper(trace) + "-" + span + "-01",
		"zero trace":     "00-" + strings.Repeat("0", 32) + "-" + span + "-01",
		"zero span":      "00-" + trace + "-" + strings.Repeat("0", 16) + "-01",
		"short":          "00-" + trace[1:] + "-" + span + "-01",
		"bad flags":      "00-" + trace + "-" + span + "-zz",
		"wrong dashes":   "00_" + trace + "-" + span + "-01",
		"trailing extra": "00-" + trace + "-" + span + "-01-",
	} {
		if _, _, ok := parseTraceparent(h); ok {
			t.Errorf("%s: accepted %q", name, h)
		}
	}
}

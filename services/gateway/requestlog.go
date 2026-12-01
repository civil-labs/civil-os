package main

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

// requestRecord collects what the request log reports about one request. The
// request log puts it in the context before anything else runs; middlewares
// and interceptors further in fill it, because context values set further in
// never reach the outer middleware.
type requestRecord struct {
	userID    string
	userEmail string

	rpcService string
	rpcMethod  string

	authzDecision string
	authzRule     string
	authzRevision string
}

type requestRecordKey struct{}

// recordFrom returns the request's record, or nil outside the request log
// (for example in a handler test that skips it).
func recordFrom(ctx context.Context) *requestRecord {
	rec, _ := ctx.Value(requestRecordKey{}).(*requestRecord)
	return rec
}

// statusWriter records the status code a handler sends. It keeps streaming
// working: Flush passes through, and Unwrap lets http.ResponseController reach
// the underlying writer (the tile proxy and Connect's streaming use both).
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// RequestLog serves mux, logging one line per request, at INFO with the
// message "request", after the response finishes. It never logs headers,
// tokens, bodies or query strings. Requests routed to a pattern in unlogged
// (the health checks) aren't logged.
//
// A request the mux routes to a Connect handler, whose pattern is
// /<package>.<Service>/, is logged with its RPC service and method, even if it
// never reaches the handler (a 401, for example).
//
// Keys follow OpenTelemetry's semantic conventions where one exists, so a
// collector can map them (docs/architecture.md, "Request log").
func RequestLog(mux *http.ServeMux, logger *slog.Logger, unlogged ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if slices.Contains(unlogged, pattern) {
			mux.ServeHTTP(w, r)
			return
		}

		start := time.Now()
		rec := &requestRecord{}
		if isRPCPattern(pattern) {
			rec.rpcService, rec.rpcMethod, _ = rpcFromPath(r.URL.Path)
		}
		sw := &statusWriter{ResponseWriter: w}
		mux.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), requestRecordKey{}, rec)))

		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}

		attrs := make([]slog.Attr, 0, 14)
		if traceID, spanID, ok := parseTraceparent(r.Header.Get("traceparent")); ok {
			attrs = append(attrs, slog.String("trace_id", traceID), slog.String("span_id", spanID))
		}
		if rec.userID != "" {
			attrs = append(attrs, slog.String("user.id", rec.userID))
		}
		if rec.userEmail != "" {
			attrs = append(attrs, slog.String("user.email", rec.userEmail))
		}
		attrs = append(attrs,
			slog.String("http.request.method", r.Method),
			slog.String("url.path", r.URL.Path),
		)
		if rec.rpcService != "" {
			attrs = append(attrs,
				slog.String("rpc.system", "connect_rpc"),
				slog.String("rpc.service", rec.rpcService),
				slog.String("rpc.method", rec.rpcMethod),
			)
		}
		attrs = append(attrs,
			slog.Int("http.response.status_code", status),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
		)
		if rec.authzDecision != "" {
			attrs = append(attrs, slog.String("authz.decision", rec.authzDecision))
			if rec.authzRule != "" {
				attrs = append(attrs, slog.String("authz.rule", rec.authzRule))
			}
			attrs = append(attrs, slog.String("authz.policy_revision", rec.authzRevision))
		}

		logger.LogAttrs(r.Context(), slog.LevelInfo, "request", attrs...)
	})
}

// isRPCPattern reports whether a mux pattern is a Connect handler's:
// /<package>.<Service>/, as returned by the generated New...Handler functions.
func isRPCPattern(pattern string) bool {
	name, ok := strings.CutPrefix(pattern, "/")
	name, ok2 := strings.CutSuffix(name, "/")
	return ok && ok2 && strings.Contains(name, ".") && !strings.Contains(name, "/")
}

// rpcFromPath splits a Connect, gRPC or gRPC-Web path, /<service>/<method>, for
// a request the mux routed to an RPC handler.
func rpcFromPath(path string) (service, method string, ok bool) {
	service, method, ok = strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok || service == "" || method == "" || strings.Contains(method, "/") {
		return "", "", false
	}
	return service, method, true
}

// parseTraceparent returns the trace and span IDs from a W3C traceparent
// header: version 00, lowercase hex, neither ID all zeros. Anything else gives
// ok == false, so a malformed header is never logged.
func parseTraceparent(h string) (traceID, spanID string, ok bool) {
	// 00-<32 hex trace id>-<16 hex span id>-<2 hex flags>
	if len(h) != 55 || h[2] != '-' || h[35] != '-' || h[52] != '-' || h[:2] != "00" {
		return "", "", false
	}
	traceID, spanID = h[3:35], h[36:52]
	if !lowerHex(traceID) || !lowerHex(spanID) || !lowerHex(h[53:]) ||
		strings.Trim(traceID, "0") == "" || strings.Trim(spanID, "0") == "" {
		return "", "", false
	}
	return traceID, spanID, true
}

func lowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

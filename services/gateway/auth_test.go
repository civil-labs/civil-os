package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/civil-labs/civil-os/internal/testutil"
)

// authed wraps a handler that echoes the injected claims' subject, email and
// client. cfg's issuer and audience are filled in.
func authed(t *testing.T, iss *testutil.Issuer, cfg AuthConfig) http.Handler {
	t.Helper()
	cfg.AuthServer, cfg.IDPHost = iss.URL, iss.Host
	if cfg.Audience == "" {
		cfg.Audience = testAudience
	}
	mw, err := RequireAuth(cfg, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	return mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, _ := r.Context().Value(userContextKey).(Claims)
		_, _ = w.Write([]byte(claims.Subject + "|" + claims.Email + "|" + claims.ClientID))
	}))
}

// The spec's table (docs/archive/access-token-authentication/spec.md, Testing).
func TestRequireAuth(t *testing.T) {
	iss := testutil.NewIssuer(t)
	other := testutil.NewIssuer(t)
	limited := authed(t, iss, AuthConfig{AllowedClientIDs: []string{"app", "cli"}})
	anyClient := authed(t, iss, AuthConfig{})
	typed := authed(t, iss, AuthConfig{RequireJWTAccessToken: true})

	tok := func(opts testutil.TokenOptions) string { return iss.Token(t, opts) }
	forAPI := []string{testAudience, "app"}

	tests := []struct {
		name    string
		handler http.Handler
		header  string
		status  int
		body    string
	}{
		{"civil-os and the app in aud, azp allowed", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: forAPI, AuthorizedParty: "app", Subject: "alice", Email: "a@example.com"}),
			200, "alice|a@example.com|app"},
		{"aud is civil-os alone, as a string", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, AuthorizedParty: "cli"}),
			200, "test-user||cli"},
		{"aud is the app only (today's ID token)", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{"app"}, AuthorizedParty: "app"}),
			401, "Token is not for this API"},
		{"aud is another API", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{"billing-api"}, AuthorizedParty: "app"}),
			401, "Token is not for this API"},
		{"azp not allowed", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience, "mobile"}, AuthorizedParty: "mobile"}),
			401, "Unrecognized client"},
		{"no azp, client_id allowed", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, ClientID: "cli"}),
			200, "test-user||cli"},
		{"azp wins over client_id", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, AuthorizedParty: "mobile", ClientID: "cli"}),
			401, "Unrecognized client"},
		{"no azp or client_id, list set", limited,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}}),
			401, "Unrecognized client"},
		{"no azp or client_id, list unset", anyClient,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}}),
			200, "test-user||"},
		{"typ JWT with the setting on", typed,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}}),
			401, "Invalid or expired"},
		{"typ at+jwt with the setting on", typed,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, Type: "at+jwt"}),
			200, "test-user||"},
		{"typ application/AT+JWT with the setting on", typed,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, Type: "application/AT+JWT"}),
			200, "test-user||"},
		{"typ at+jwt, aud wrong, setting on", typed,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{"app"}, Type: "at+jwt"}),
			401, "Token is not for this API"},
		{"no sub", anyClient,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, NoSubject: true}),
			401, "Invalid or expired"},
		{"an act claim", anyClient,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, Actor: map[string]any{"sub": "agent"}}),
			401, "Invalid or expired"},
		{"expired", anyClient,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, Expiry: time.Now().Add(-time.Minute)}),
			401, "Invalid or expired"},
		{"bad signature", anyClient,
			"Bearer " + tok(testutil.TokenOptions{Audience: []string{testAudience}, BadSignature: true}),
			401, "Invalid or expired"},
		{"other issuer", anyClient,
			"Bearer " + other.Token(t, testutil.TokenOptions{Audience: []string{testAudience}}),
			401, "Invalid or expired"},
		{"garbage token", anyClient, "Bearer not.a.jwt", 401, "Invalid or expired"},
		{"missing", anyClient, "", 401, "Missing or invalid"},
		{"not bearer", anyClient, "Basic dXNlcjpwYXNz", 401, "Missing or invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/x", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			tt.handler.ServeHTTP(rec, req)
			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.body) {
				t.Errorf("got %d %q, want %d containing %q", rec.Code, rec.Body.String(), tt.status, tt.body)
			}
		})
	}
}

// A bearer token is a live credential, so it must never reach the logs, even
// at DEBUG and on every rejection path.
func TestRequireAuthNeverLogsTokens(t *testing.T) {
	iss := testutil.NewIssuer(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	mw, err := RequireAuth(AuthConfig{
		AuthServer: iss.URL, IDPHost: iss.Host, Audience: testAudience,
		AllowedClientIDs: []string{"web"}, RequireJWTAccessToken: true,
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	ok := testutil.TokenOptions{Audience: []string{testAudience}, AuthorizedParty: "web", Type: "at+jwt"}
	with := func(change func(*testutil.TokenOptions)) string {
		opts := ok
		change(&opts)
		return iss.Token(t, opts)
	}
	tokens := map[string]string{
		"valid":         iss.Token(t, ok),
		"type":          with(func(o *testutil.TokenOptions) { o.Type = "JWT" }),
		"audience":      with(func(o *testutil.TokenOptions) { o.Audience = []string{"web"} }),
		"client":        with(func(o *testutil.TokenOptions) { o.AuthorizedParty = "mobile" }),
		"subject":       with(func(o *testutil.TokenOptions) { o.NoSubject = true }),
		"actor":         with(func(o *testutil.TokenOptions) { o.Actor = map[string]any{"sub": "agent"} }),
		"roles objects": with(func(o *testutil.TokenOptions) { o.Roles = []any{map[string]any{"value": "admin"}} }),
		"expired":       with(func(o *testutil.TokenOptions) { o.Expiry = time.Now().Add(-time.Minute) }),
		"bad signature": with(func(o *testutil.TokenOptions) { o.BadSignature = true }),
	}
	for _, token := range tokens {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	if logs.Len() == 0 {
		t.Fatal("expected DEBUG output, got none: is the logger wired in?")
	}
	for _, reason := range []string{"type", "audience", "client", "subject", "actor", "invalid"} {
		if !strings.Contains(logs.String(), "reason="+reason) {
			t.Errorf("no DEBUG line with reason=%s", reason)
		}
	}
	for name, token := range tokens {
		// A JWT's signature is its last segment, and identifies it on its own.
		signature := token[strings.LastIndex(token, ".")+1:]
		if strings.Contains(logs.String(), signature) {
			t.Errorf("%s: the token appears in the logs", name)
		}
	}
}

func TestRequireAuthConfig(t *testing.T) {
	log := discardLogger()
	for name, cfg := range map[string]AuthConfig{
		"no auth server": {IDPHost: "idp:5556", Audience: "civil-os"},
		"no IdP host":    {AuthServer: "idp", Audience: "civil-os"},
		"no audience":    {AuthServer: "idp", IDPHost: "idp:5556"},
	} {
		if _, err := RequireAuth(cfg, log); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	// No client list is fine: any client.
	if _, err := RequireAuth(AuthConfig{AuthServer: "idp", IDPHost: "idp:5556", Audience: "civil-os"}, log); err != nil {
		t.Errorf("no client IDs: %v", err)
	}
}

func TestIssuerURL(t *testing.T) {
	for in, want := range map[string]string{
		"auth.example.com":         "https://auth.example.com",
		"auth.example.com/oidc":    "https://auth.example.com/oidc",
		"https://auth.example.com": "https://auth.example.com",
		"http://idp:5556":          "http://idp:5556",
		"http://idp:5556/":         "http://idp:5556",
	} {
		if got := issuerURL(in); got != want {
			t.Errorf("issuerURL(%q) = %q, want %q", in, got, want)
		}
	}
}

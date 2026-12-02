package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

// Define a custom type for context keys to avoid collisions
type contextKey string

const userContextKey contextKey = "userClaims"

// Claims is the caller as the gateway sees it, read from the access token
// (docs/archive/access-token-authentication/spec.md). Missing values are empty: "",
// false, an empty slice or an empty map, never nil, so the policy input is the
// same shape for every caller.
type Claims struct {
	Subject           string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	PreferredUsername string   `json:"preferred_username"`
	Groups            []string `json:"groups"`

	// ClientID is azp, or client_id when there's no azp.
	ClientID string `json:"-"`
	// Scopes is scope split on spaces (an array scope is taken as it is).
	Scopes []string `json:"-"`
	// Roles and Entitlements are RFC 9068's claims, when they're strings.
	Roles        []string `json:"-"`
	Entitlements []string `json:"-"`
	// Extra holds every claim that isn't a named field or a protocol claim.
	Extra map[string]any `json:"-"`
}

// namedClaims are read into Claims' fields, so they aren't repeated in Extra.
var namedClaims = map[string]bool{
	"sub": true, "email": true, "email_verified": true, "preferred_username": true,
	"groups": true, "roles": true, "entitlements": true,
	"scope": true, "azp": true, "client_id": true,
}

// protocolClaims are about the token, not the caller. The gateway checks the
// ones that matter, and the policy never sees them.
var protocolClaims = map[string]bool{
	// RFC 7519
	"iss": true, "aud": true, "exp": true, "nbf": true, "iat": true, "jti": true,
	// OpenID Connect Core
	"nonce": true, "auth_time": true, "at_hash": true, "c_hash": true, "acr": true, "amr": true, "sid": true,
	// RFC 9068 and RFC 8693
	"act": true, "may_act": true, "cnf": true,
}

// AuthConfig is what RequireAuth needs from the gateway's configuration.
type AuthConfig struct {
	AuthServer string // the issuer
	IDPHost    string // where to fetch the issuer's keys
	Audience   string // a token's aud must contain it
	// AllowedClientIDs, when not empty, must contain the token's azp (or
	// client_id).
	AllowedClientIDs []string
	// RequireJWTAccessToken refuses tokens whose JOSE typ isn't at+jwt.
	RequireJWTAccessToken bool
}

// RequireAuth returns middleware that authenticates each request with an
// OAuth 2.0 access token for civil-os's audience, and puts the caller's Claims
// in the request context.
func RequireAuth(cfg AuthConfig, logger *slog.Logger) (func(http.Handler) http.Handler, error) {
	switch {
	case cfg.AuthServer == "":
		return nil, errors.New("auth server is not configured")
	case cfg.IDPHost == "":
		return nil, errors.New("IdP host is not configured")
	case cfg.Audience == "":
		return nil, errors.New("audience is not configured")
	}

	issuer := issuerURL(cfg.AuthServer)
	providerConfig := oidc.ProviderConfig{
		IssuerURL:   issuer,
		AuthURL:     issuer,
		TokenURL:    issuer + "/token",
		UserInfoURL: issuer + "/userinfo",
		JWKSURL:     "http://" + cfg.IDPHost + "/keys",
		Algorithms:  []string{"RS256"}, // the issuer must sign with RS256
	}

	DumpRawJWKS(providerConfig.JWKSURL, logger)

	// Initialize the Provider to securely fetch the issuer's JWKS keys
	provider := providerConfig.NewProvider(context.Background())

	// go-oidc checks the signature, issuer and expiry. Its client-ID check
	// compares aud with one client, which isn't what an API needs, so the
	// audience and client are checked below.
	verifier := provider.Verifier(&oidc.Config{
		SkipClientIDCheck: true,
	})

	allowed := make(map[string]bool, len(cfg.AllowedClientIDs))
	for _, id := range cfg.AllowedClientIDs {
		allowed[id] = true
	}

	// reject answers 401. Never pass the token to it: it's a live credential.
	reject := func(w http.ResponseWriter, body, reason string, attrs ...any) {
		http.Error(w, body, http.StatusUnauthorized)
		logger.Debug(body, append([]any{slog.String("reason", reason)}, attrs...)...)
	}
	const (
		invalidToken  = "Unauthorized: Invalid or expired token"
		wrongAudience = "Unauthorized: Token is not for this API"
		wrongClient   = "Unauthorized: Unrecognized client application"
	)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Extract the token
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				reject(w, "Unauthorized: Missing or invalid Bearer token", "missing")
				return
			}
			// Never log rawToken: it's a live credential for this user.
			rawToken := strings.TrimPrefix(authHeader, "Bearer ")

			// 1. Signature, issuer, expiry and algorithm.
			token, err := verifier.Verify(r.Context(), rawToken)
			if err != nil {
				reject(w, invalidToken, "invalid", slog.Any("error", err))
				return
			}

			// 2. The token's type, when the deployment asks for RFC 9068.
			if cfg.RequireJWTAccessToken && !isJWTAccessToken(rawToken) {
				reject(w, invalidToken, "type")
				return
			}

			// 3. The audience is civil-os.
			if !slices.Contains(token.Audience, cfg.Audience) {
				reject(w, wrongAudience, "audience")
				return
			}

			payload, err := decodePayload(token)
			if err != nil {
				http.Error(w, "Internal Error: Failed to parse identity claims", http.StatusInternalServerError)
				logger.Debug("Failed to parse identity claims", slog.Any("error", err))
				return
			}

			// 4. The client, when the deployment limits them.
			clientID := clientOf(payload)
			if len(allowed) > 0 && !allowed[clientID] {
				reject(w, wrongClient, "client")
				return
			}

			// 5. A subject.
			if sub, _ := payload["sub"].(string); sub == "" {
				reject(w, invalidToken, "subject")
				return
			}

			// 6. No delegation, until docs/agentic-authentication defines it.
			if _, ok := payload["act"]; ok {
				reject(w, invalidToken, "actor")
				return
			}

			claims, err := callerClaims(token, payload, clientID, logger)
			if err != nil {
				http.Error(w, "Internal Error: Failed to parse identity claims", http.StatusInternalServerError)
				logger.Debug("Failed to parse identity claims", slog.Any("error", err))
				return
			}

			// Inject the claims into the request context, and tell the
			// request log who the caller is.
			ctx := context.WithValue(r.Context(), userContextKey, claims)
			if rec := recordFrom(ctx); rec != nil {
				rec.userID = claims.Subject
				rec.userEmail = claims.Email
			}

			slog.Debug("authentication successful")

			// Pass the request down the chain with the newly populated context
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}, nil
}

// isJWTAccessToken reports whether the token's JOSE header says it's an
// RFC 9068 access token. The token has already been verified.
func isJWTAccessToken(raw string) bool {
	jws, err := jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil || len(jws.Signatures) != 1 {
		return false
	}
	typ, _ := jws.Signatures[0].Protected.ExtraHeaders[jose.HeaderType].(string)
	return strings.EqualFold(typ, "at+jwt") || strings.EqualFold(typ, "application/at+jwt")
}

// decodePayload returns the token's claims, keeping numbers exact.
func decodePayload(token *oidc.IDToken) (map[string]any, error) {
	var raw json.RawMessage
	if err := token.Claims(&raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var payload map[string]any
	if err := dec.Decode(&payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// clientOf returns azp, or client_id when there's no azp, or "".
func clientOf(payload map[string]any) string {
	if azp, _ := payload["azp"].(string); azp != "" {
		return azp
	}
	clientID, _ := payload["client_id"].(string)
	return clientID
}

// callerClaims builds the caller from a token that passed every check.
func callerClaims(token *oidc.IDToken, payload map[string]any, clientID string, logger *slog.Logger) (Claims, error) {
	var claims Claims
	if err := token.Claims(&claims); err != nil {
		return Claims{}, err
	}
	if claims.Groups == nil {
		claims.Groups = []string{}
	}
	claims.ClientID = clientID
	claims.Extra = map[string]any{}

	claims.Scopes = []string{}
	switch scope := payload["scope"].(type) {
	case string:
		claims.Scopes = strings.Fields(scope)
	case []any:
		if list, ok := stringList(scope); ok {
			claims.Scopes = list
		} else {
			logger.Debug("ignoring a scope claim that isn't strings")
		}
	}

	claims.Roles = []string{}
	claims.Entitlements = []string{}
	for name, field := range map[string]*[]string{"roles": &claims.Roles, "entitlements": &claims.Entitlements} {
		v, ok := payload[name]
		if !ok {
			continue
		}
		switch v := v.(type) {
		case string:
			*field = []string{v}
			continue
		case []any:
			if list, ok := stringList(v); ok {
				*field = list
				continue
			}
		}
		// SCIM allows objects here. The policy can read them from claims.
		claims.Extra[name] = v
		logger.Debug("passing a claim that isn't strings to the policy as is", slog.String("claim", name))
	}

	for name, v := range payload {
		if !namedClaims[name] && !protocolClaims[name] {
			claims.Extra[name] = v
		}
	}
	return claims, nil
}

// stringList returns v as strings, if every entry is one.
func stringList(v []any) ([]string, bool) {
	out := make([]string, 0, len(v))
	for _, e := range v {
		s, ok := e.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// DumpRawJWKS makes a raw HTTP request to the IDP and prints the exact response body.
func DumpRawJWKS(jwksURL string, logger *slog.Logger) {
	logger.Debug("attempting to fetch raw keys", slog.String("url", jwksURL))

	resp, err := http.Get(jwksURL)
	if err != nil {
		logger.Debug("network request failed", slog.Any("error", err))
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		logger.Debug("failed to read JWKS response body", slog.Any("error", err))
		return
	}

	logger.Debug("JWKS response", slog.Any("status", resp.StatusCode), slog.Any("payload", string(body)))
}

// issuerURL returns the OIDC issuer for the configured auth server. A value
// with an explicit http:// or https:// scheme is used as given (for example a
// local issuer at http://idp:5556); a bare host keeps the historical https://
// default. A trailing slash is removed so the issuer matches token "iss" claims.
func issuerURL(authServer string) string {
	issuer := authServer
	if !strings.HasPrefix(issuer, "http://") && !strings.HasPrefix(issuer, "https://") {
		issuer = "https://" + issuer
	}
	return strings.TrimSuffix(issuer, "/")
}

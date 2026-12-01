package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// Define a custom type for context keys to avoid collisions
type contextKey string

const userContextKey contextKey = "userClaims"

// Claims defines the identity claims the gateway reads from the OIDC issuer's token
type Claims struct {
	Subject           string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	PreferredUsername string   `json:"preferred_username"`
	Groups            []string `json:"groups"`
}

// RequireAuth is the middleware wrapper
func RequireAuth(authServer string, idpHost string, allowedClientIDs []string, logger *slog.Logger) (func(http.Handler) http.Handler, error) {
	switch {
	case authServer == "":
		return nil, errors.New("auth server is not configured")
	case idpHost == "":
		return nil, errors.New("IdP host is not configured")
	case len(allowedClientIDs) == 0:
		return nil, errors.New("no allowed client IDs are configured")
	}

	issuer := issuerURL(authServer)
	providerConfig := oidc.ProviderConfig{
		IssuerURL:   issuer,
		AuthURL:     issuer,
		TokenURL:    issuer + "/token",
		UserInfoURL: issuer + "/userinfo",
		JWKSURL:     "http://" + idpHost + "/keys",
		Algorithms:  []string{"RS256"}, // the issuer must sign with RS256
	}

	DumpRawJWKS(providerConfig.JWKSURL, logger)

	// Initialize the Provider to securely fetch the issuer's JWKS keys
	provider := providerConfig.NewProvider(context.Background())

	// Configure the verifier to not run the clientID check
	// We'll need to do it manually as we'll have a list of acceptable
	// client IDs
	verifier := provider.Verifier(&oidc.Config{
		SkipClientIDCheck: true,
	})

	// Return the actual middleware function
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Extract the token
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				http.Error(w, "Unauthorized: Missing or invalid Bearer token", http.StatusUnauthorized)

				logger.Debug("Unauthorized: Missing or invalid Bearer token")

				return
			}
			// Never log rawIDToken: it's a live credential for this user.
			rawIDToken := strings.TrimPrefix(authHeader, "Bearer ")

			// Verify the cryptographic signature and expiration
			idToken, err := verifier.Verify(r.Context(), rawIDToken)
			if err != nil {
				http.Error(w, "Unauthorized: Invalid or expired token", http.StatusUnauthorized)

				logger.Debug("Unauthorized: Invalid or expired token", slog.Any("error", err))

				return
			}

			// Manually check if the audience is one of the allowed clients
			// We have to iterate over aud, as coreos/oidc normalizes it to
			// an array no matter what to handle an edge case in the spec
			isValidAudience := false
			for _, aud := range idToken.Audience {
				for _, allowed := range allowedClientIDs {
					if aud == allowed {
						isValidAudience = true
						break
					}
				}
			}

			if !isValidAudience {
				http.Error(w, "Unauthorized: Unrecognized client application", http.StatusUnauthorized)

				logger.Debug("Unauthorized: Unrecognized client application")

				return
			}

			// 3. Parse the identity claims
			var claims Claims
			if err := idToken.Claims(&claims); err != nil {
				http.Error(w, "Internal Error: Failed to parse identity claims", http.StatusInternalServerError)

				logger.Debug("Unauthorized: Failed to parse identity claims", slog.Any("error", err))

				return
			}

			// 4. Inject the claims into the request context, and tell the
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

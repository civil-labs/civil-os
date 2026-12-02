package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/open-policy-agent/opa/v1/rego"
)

// errNotAllowed is what a denied caller gets: no rule, no reason.
var errNotAllowed = errors.New("not allowed")

// decision is the outcome of evaluating the policy for one request.
type decision struct {
	allow    bool
	rule     string
	revision string
}

// callerInput is input.caller: the claims RequireAuth put in the context, or
// nil when there are none (the key is then left out of the input).
func callerInput(ctx context.Context) map[string]any {
	claims, ok := ctx.Value(userContextKey).(Claims)
	if !ok {
		return nil
	}
	extra := claims.Extra
	if extra == nil {
		extra = map[string]any{}
	}
	return map[string]any{
		"sub":                claims.Subject,
		"email":              claims.Email,
		"email_verified":     claims.EmailVerified,
		"preferred_username": claims.PreferredUsername,
		"groups":             orEmpty(claims.Groups),
		"roles":              orEmpty(claims.Roles),
		"entitlements":       orEmpty(claims.Entitlements),
		"client_id":          claims.ClientID,
		"scopes":             orEmpty(claims.Scopes),
		"claims":             extra,
	}
}

// orEmpty gives the policy [] rather than null for a missing list.
func orEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// policyInput builds the whole input document (docs/architecture.md,
// "Authorization").
func policyInput(ctx context.Context, request map[string]any) map[string]any {
	input := map[string]any{"request": request}
	if caller := callerInput(ctx); caller != nil {
		input["caller"] = caller
	}
	return input
}

// decide evaluates the current policy. Only a boolean true allow allows; an
// evaluation error, a missing allow or a non-boolean one denies, and the error
// is logged once, without the input. rule is read if it's a string.
func (a *Authorizer) decide(ctx context.Context, input map[string]any) decision {
	p := a.current.Load()
	d := decision{revision: p.revision}

	err := func() error {
		rs, err := p.query.Eval(ctx, rego.EvalInput(input))
		if err != nil {
			return err
		}
		if len(rs) == 0 || len(rs[0].Expressions) == 0 {
			return errors.New("the policy package is undefined")
		}
		doc, ok := rs[0].Expressions[0].Value.(map[string]any)
		if !ok {
			return fmt.Errorf("the policy package is a %T, not an object", rs[0].Expressions[0].Value)
		}
		if rule, ok := doc["rule"].(string); ok {
			d.rule = rule
		}
		switch allow := doc["allow"].(type) {
		case bool:
			d.allow = allow
			return nil
		case nil:
			return errors.New("the policy doesn't define allow")
		default:
			return fmt.Errorf("the policy's allow is a %T, not a boolean", allow)
		}
	}()
	if err != nil {
		d.allow = false
		a.logger.ErrorContext(ctx, "policy evaluation failed, request denied",
			slog.String("authz.policy_revision", d.revision),
			slog.Any("error", err))
	}
	return d
}

// record puts the decision in the request log's record.
func (d decision) record(ctx context.Context) {
	rec := recordFrom(ctx)
	if rec == nil {
		return
	}
	rec.authzDecision = "deny"
	if d.allow {
		rec.authzDecision = "allow"
	}
	rec.authzRule = d.rule
	rec.authzRevision = d.revision
}

// rpcInput is input.request for an RPC. procedure is /<service>/<method>.
func rpcInput(procedure, httpMethod string) map[string]any {
	service, method, _ := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	return map[string]any{
		"kind":        "rpc",
		"service":     service,
		"method":      method,
		"http_method": httpMethod,
		"path":        procedure,
	}
}

// authorizeRPC decides an RPC and records the decision. A deny is
// permission_denied in every protocol the gateway serves.
func (a *Authorizer) authorizeRPC(ctx context.Context, procedure, httpMethod string) error {
	d := a.decide(ctx, policyInput(ctx, rpcInput(procedure, httpMethod)))
	d.record(ctx)
	if !d.allow {
		return connect.NewError(connect.CodePermissionDenied, errNotAllowed)
	}
	return nil
}

// Interceptor authorizes every RPC of a handler. It must be the first
// interceptor, so a denied caller learns nothing from validation errors.
func (a *Authorizer) Interceptor() connect.Interceptor { return authzInterceptor{a} }

type authzInterceptor struct{ a *Authorizer }

func (i authzInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if err := i.a.authorizeRPC(ctx, req.Spec().Procedure, req.HTTPMethod()); err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

func (i authzInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i authzInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		// Streaming RPCs are always POST in every protocol.
		if err := i.a.authorizeRPC(ctx, conn.Spec().Procedure, http.MethodPost); err != nil {
			return err
		}
		return next(ctx, conn)
	}
}

// tileInput is input.request for a tile or TileJSON request under /tiles/.
// source is the first path segment after /tiles/, the Martin source.
func tileInput(r *http.Request) map[string]any {
	source, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/tiles/"), "/")
	return map[string]any{
		"kind":        "tiles",
		"source":      source,
		"http_method": r.Method,
		"path":        r.URL.Path,
	}
}

// Tiles authorizes requests to the tile proxy. A deny is 403.
func (a *Authorizer) Tiles(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		d := a.decide(ctx, policyInput(ctx, tileInput(r)))
		d.record(ctx)
		if !d.allow {
			http.Error(w, errNotAllowed.Error(), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

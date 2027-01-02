package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/civil-labs/civil-os/api/gen/go/civil/public/instance/v1/instancev1connect"
	"github.com/civil-labs/civil-os/internal/testutil"
)

// writePolicy writes files into dir, replacing any with the same names.
func writePolicy(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// policyDir is a new directory holding one authz.rego.
func policyDir(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	writePolicy(t, dir, map[string]string{"authz.rego": src})
	return dir
}

// policyGateway starts the gateway with src as its policy, logging to a sink.
func policyGateway(t *testing.T, src string) (*gateway, *logSink) {
	t.Helper()
	dir := policyDir(t, src)
	sink := &logSink{}
	logger := slog.New(slog.NewJSONHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return startGatewayWithLogger(t, func(c *Config) { c.PolicyDir = dir }, logger), sink
}

var (
	deniedService  = publicServices[0]
	allowedService = publicServices[1]
)

// testPolicy denies deniedService and the "secret" tile source, and allows
// everything else for a caller.
var testPolicy = fmt.Sprintf(`package civil_os.authz

default allow := false

denied if input.request.service == %q
denied if input.request.source == "secret"

allow if {
	input.caller
	not denied
}

rule := "test-deny" if denied
rule := "test-allow" if allow
`, deniedService)

const denyAllPolicy = `package civil_os.authz

allow := false
rule := "deny-all"
`

const allowAllPolicy = `package civil_os.authz

allow := true
rule := "allow-all"
`

// h2cClient speaks HTTP/2 without TLS, which gRPC needs.
func h2cClient() *http.Client {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return &http.Client{Transport: &http.Transport{Protocols: p}}
}

// callWith calls a public RPC with client options, such as a protocol.
func (g *gateway) callWith(t *testing.T, md protoreflect.MethodDescriptor, req *dynamicpb.Message, opts ...connect.ClientOption) error {
	t.Helper()
	procedure := fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
	opts = append(opts, connect.WithResponseInitializer(func(_ connect.Spec, msg any) error {
		*msg.(*dynamicpb.Message) = *dynamicpb.NewMessage(md.Output())
		return nil
	}))
	client := connect.NewClient[dynamicpb.Message, dynamicpb.Message](h2cClient(), g.url+procedure, opts...)
	r := connect.NewRequest(req)
	r.Header().Set("Authorization", "Bearer "+g.token)
	_, err := client.CallUnary(context.Background(), r)
	return err
}

func validRequest(md protoreflect.MethodDescriptor) *dynamicpb.Message {
	req := dynamicpb.NewMessage(md.Input())
	fillValid(req, 3)
	return req
}

// A denied RPC is permission_denied in each protocol, and never reaches the
// mesh. An allowed one goes through.
func TestAuthzRPCProtocols(t *testing.T) {
	g, _ := policyGateway(t, testPolicy)
	denied := methods(t, deniedService)[0]
	allowed := methods(t, allowedService)[0]

	for name, opts := range map[string][]connect.ClientOption{
		"connect":  nil,
		"grpc":     {connect.WithGRPC()},
		"grpc-web": {connect.WithGRPCWeb()},
	} {
		t.Run(name, func(t *testing.T) {
			g.mesh.reset(0)
			err := g.callWith(t, denied, validRequest(denied), opts...)
			if code := connect.CodeOf(err); code != connect.CodePermissionDenied {
				t.Errorf("denied RPC: got %v (%v), want PermissionDenied", code, err)
			}
			if cerr := new(connect.Error); errors.As(err, &cerr) && cerr.Message() != "not allowed" {
				t.Errorf("denied RPC message %q, want %q", cerr.Message(), "not allowed")
			}
			if calls := g.mesh.reset(0); len(calls) != 0 {
				t.Errorf("denied RPC reached the mesh: %v", calls)
			}

			if err := g.callWith(t, allowed, validRequest(allowed), opts...); err != nil {
				t.Errorf("allowed RPC: %v", err)
			}
		})
	}
}

// tileRequest fetches path with the gateway's token and returns the status and
// body.
func (g *gateway) tileRequest(t *testing.T, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, g.url+path, nil)
	req.Header.Set("Authorization", "Bearer "+g.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, strings.TrimSpace(string(body))
}

// Tiles and TileJSON are authorized by source; a deny is 403.
func TestAuthzTiles(t *testing.T) {
	g, _ := policyGateway(t, testPolicy)
	for path, want := range map[string]int{
		"/tiles/parcels/14/1820/10181": http.StatusOK,
		"/tiles/parcels":               http.StatusOK, // TileJSON
		"/tiles/secret/14/1820/10181":  http.StatusForbidden,
		"/tiles/secret":                http.StatusForbidden,
	} {
		status, body := g.tileRequest(t, path)
		if status != want {
			t.Errorf("%s: status %d, want %d", path, status, want)
		}
		if want == http.StatusForbidden && body != "not allowed" {
			t.Errorf("%s: body %q, want %q", path, body, "not allowed")
		}
	}
}

// echoPolicy allows everything and returns its input through rule, which the
// request log records.
const echoPolicy = `package civil_os.authz

allow := true
rule := json.marshal(input)
`

// The policy gets exactly the input the spec describes.
func TestAuthzInput(t *testing.T) {
	g, sink := policyGateway(t, echoPolicy)
	g.token = accessToken(t, g.issuer, testutil.TokenOptions{
		Subject: "alice",
		Email:   "alice@example.com",
		Groups:  []string{"staff"},
		Scope:   "openid email",
		Roles:   []string{"assessor"},
		Extra:   map[string]any{"name": "Alice", "district": map[string]any{"id": 7}},
	})
	caller := map[string]any{
		"sub":                "alice",
		"email":              "alice@example.com",
		"email_verified":     true,
		"preferred_username": "",
		"groups":             []any{"staff"},
		"roles":              []any{"assessor"},
		"entitlements":       []any{},
		"client_id":          testClientID,
		"scopes":             []any{"openid", "email"},
		"claims":             map[string]any{"name": "Alice", "district": map[string]any{"id": float64(7)}},
	}

	md := methods(t, allowedService)[0]
	if err := g.callWith(t, md, validRequest(md)); err != nil {
		t.Fatal(err)
	}
	if status, _ := g.tileRequest(t, "/tiles/parcels/14/1820/10181"); status != http.StatusOK {
		t.Fatalf("tile status %d", status)
	}

	lines := sink.waitForRequests(t, 2)
	procedure := fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
	for i, want := range []map[string]any{
		{"caller": caller, "request": map[string]any{
			"kind":        "rpc",
			"service":     string(md.Parent().FullName()),
			"method":      string(md.Name()),
			"http_method": "POST",
			"path":        procedure,
		}},
		{"caller": caller, "request": map[string]any{
			"kind":        "tiles",
			"source":      "parcels",
			"http_method": "GET",
			"path":        "/tiles/parcels/14/1820/10181",
		}},
	} {
		var got map[string]any
		if err := json.Unmarshal([]byte(lines[i]["authz.rule"].(string)), &got); err != nil {
			t.Fatalf("authz.rule isn't the echoed input: %v", lines[i]["authz.rule"])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("request %d input:\n got %v\nwant %v", i, got, want)
		}
	}
}

// callerInput reads scope, roles, entitlements and the other claims as the
// spec says (docs/archive/access-token-authentication/spec.md, Policy input).
func TestCallerInput(t *testing.T) {
	iss := testutil.NewIssuer(t)
	mw, err := RequireAuth(AuthConfig{AuthServer: iss.URL, IDPHost: iss.Host, Audience: testAudience}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(callerInput(r.Context()))
	}))
	scim := []any{map[string]any{"value": "admin", "primary": true}}

	tests := []struct {
		name string
		opts testutil.TokenOptions
		want map[string]any // fields of the caller to compare
	}{
		{"nothing extra", testutil.TokenOptions{},
			map[string]any{"scopes": []any{}, "roles": []any{}, "entitlements": []any{}, "client_id": "", "claims": map[string]any{}}},
		{"scope string", testutil.TokenOptions{Scope: "openid  email civil-os"},
			map[string]any{"scopes": []any{"openid", "email", "civil-os"}}},
		{"scope array", testutil.TokenOptions{Scope: []string{"openid", "email"}},
			map[string]any{"scopes": []any{"openid", "email"}}},
		{"roles and entitlements arrays", testutil.TokenOptions{Roles: []string{"a", "b"}, Entitlements: []string{"e"}},
			map[string]any{"roles": []any{"a", "b"}, "entitlements": []any{"e"}, "claims": map[string]any{}}},
		{"roles one string", testutil.TokenOptions{Roles: "a"},
			map[string]any{"roles": []any{"a"}}},
		{"roles and entitlements as SCIM objects", testutil.TokenOptions{Roles: scim, Entitlements: scim},
			map[string]any{"roles": []any{}, "entitlements": []any{}, "claims": map[string]any{"roles": scim, "entitlements": scim}}},
		{"client_id without azp", testutil.TokenOptions{ClientID: "cli"},
			map[string]any{"client_id": "cli", "claims": map[string]any{}}},
		{"other claims, without protocol claims or named fields", testutil.TokenOptions{
			AuthorizedParty: "app", ClientID: "cli", Scope: "openid",
			Extra: map[string]any{
				"name": "Alice", "department": map[string]any{"code": "A1", "floor": 2},
				"nonce": "n", "at_hash": "h", "auth_time": 1, "acr": "1", "amr": []string{"pwd"},
				"sid": "s", "jti": "j", "c_hash": "c", "may_act": map[string]any{"sub": "x"}, "cnf": map[string]any{"jkt": "k"},
				"preferred_username": "alice",
			},
		}, map[string]any{
			"client_id":          "app",
			"preferred_username": "alice",
			"claims":             map[string]any{"name": "Alice", "department": map[string]any{"code": "A1", "floor": float64(2)}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.Audience = []string{testAudience}
			req := httptest.NewRequest(http.MethodPost, "/x", nil)
			req.Header.Set("Authorization", "Bearer "+iss.Token(t, tt.opts))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			for field, want := range tt.want {
				if want := normalize(t, want); !reflect.DeepEqual(got[field], want) {
					t.Errorf("%s = %#v, want %#v", field, got[field], want)
				}
			}
		})
	}
}

// normalize round-trips v through JSON, so expectations compare like decoded output.
func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// InstanceService and health checks are public: no policy decides them, even
// one that denies everything.
func TestAuthzSkipsPublicEndpoints(t *testing.T) {
	g, sink := policyGateway(t, denyAllPolicy)

	md := methods(t, instancev1connect.InstanceServiceName)[0]
	token := g.token
	g.token = ""
	if _, err := g.call(t, md, dynamicpb.NewMessage(md.Input()), nil); err != nil {
		t.Errorf("InstanceService under a deny-all policy: %v", err)
	}
	g.token = token
	for _, path := range []string{"/readyz", "/livez"} {
		if res := get(t, g.url+path, nil); res.StatusCode != http.StatusOK {
			t.Errorf("%s status %d", path, res.StatusCode)
		}
	}

	// The same policy does deny an authenticated RPC.
	denied := methods(t, allowedService)[0]
	if code := connect.CodeOf(g.callWith(t, denied, validRequest(denied))); code != connect.CodePermissionDenied {
		t.Errorf("deny-all policy: got %v, want PermissionDenied", code)
	}

	lines := sink.waitForRequests(t, 2)
	wantNoKeys(t, lines[0], "authz.")
	wantKeys(t, lines[1], map[string]any{"authz.decision": "deny", "authz.rule": "deny-all"})
}

// A policy that errors, leaves allow undefined or makes it a non-boolean
// denies, and the error is logged once, without the input.
func TestAuthzBadOutputDenies(t *testing.T) {
	for name, src := range map[string]string{
		"evaluation error": `package civil_os.authz

allow := true if input.caller
allow := false if input.caller
`,
		"no allow": `package civil_os.authz

rule := "no-allow"
`,
		"allow is a string": `package civil_os.authz

allow := "yes"
`,
	} {
		t.Run(name, func(t *testing.T) {
			g, sink := policyGateway(t, src)
			md := methods(t, allowedService)[0]
			if code := connect.CodeOf(g.callWith(t, md, validRequest(md))); code != connect.CodePermissionDenied {
				t.Errorf("got %v, want PermissionDenied", code)
			}
			line := sink.waitForRequests(t, 1)[0]
			wantKeys(t, line, map[string]any{"authz.decision": "deny"})

			logs := sink.String()
			if n := strings.Count(logs, "policy evaluation failed"); n != 1 {
				t.Errorf("logged the evaluation error %d times, want once:\n%s", n, logs)
			}
			if strings.Contains(logs, `"caller"`) {
				t.Errorf("the error log includes the input:\n%s", logs)
			}
		})
	}
}

// Authorization runs before validation: a denied caller gets
// permission_denied even for an invalid request.
func TestAuthzBeforeValidation(t *testing.T) {
	g, _ := policyGateway(t, denyAllPolicy)
	for _, service := range publicServices {
		for _, md := range methods(t, service) {
			req := validRequest(md)
			if !breakIDs(req) {
				continue
			}
			if code := connect.CodeOf(g.callWith(t, md, req)); code != connect.CodePermissionDenied {
				t.Errorf("%s: got %v, want PermissionDenied", md.FullName(), code)
			}
			return
		}
	}
	t.Fatal("no RPC with ID fields found")
}

// The request log carries the decision, the rule and the revision for both
// an allowed and a denied request.
func TestAuthzRequestLog(t *testing.T) {
	g, sink := policyGateway(t, testPolicy)
	allowed := methods(t, allowedService)[0]
	denied := methods(t, deniedService)[0]
	_ = g.callWith(t, allowed, validRequest(allowed))
	_ = g.callWith(t, denied, validRequest(denied))

	lines := sink.waitForRequests(t, 2)
	wantKeys(t, lines[0], map[string]any{"authz.decision": "allow", "authz.rule": "test-allow"})
	wantKeys(t, lines[1], map[string]any{
		"authz.decision":            "deny",
		"authz.rule":                "test-deny",
		"http.response.status_code": float64(http.StatusForbidden),
	})
	for _, line := range lines {
		rev, _ := line["authz.policy_revision"].(string)
		if len(rev) != 12 || strings.HasPrefix(rev, "embedded-") {
			t.Errorf("authz.policy_revision = %q, want the directory's 12-character revision", rev)
		}
	}
}

func TestLoadEmbeddedPolicy(t *testing.T) {
	a, err := NewAuthorizer(t.Context(), "", discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if rev := a.Revision(); !strings.HasPrefix(rev, "embedded-") || len(rev) != len("embedded-")+12 {
		t.Errorf("revision %q, want embedded-<12 hex>", rev)
	}
}

// The gateway refuses to start without a usable policy, and says why.
func TestLoadPolicyErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		files   map[string]string
		missing bool
		wantErr string
	}{
		"missing directory": {missing: true, wantErr: "no such file"},
		"empty directory":   {wantErr: "no .rego files"},
		"only tests":        {files: map[string]string{"authz_test.rego": "package civil_os.authz_test\n"}, wantErr: "no .rego files"},
		"parse error":       {files: map[string]string{"broken.rego": "package civil_os.authz\n\nallow if {\n"}, wantErr: "broken.rego"},
		"compile error":     {files: map[string]string{"broken.rego": "package civil_os.authz\n\nallow if undefined_thing\n"}, wantErr: "broken.rego"},
		"wrong package":     {files: map[string]string{"other.rego": "package something_else\n\nallow := true\n"}, wantErr: "package civil_os.authz"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.missing {
				dir = filepath.Join(dir, "missing")
			}
			writePolicy(t, dir, tc.files)
			_, err := NewAuthorizer(t.Context(), dir, discardLogger())
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want one mentioning %q", err, tc.wantErr)
			}
		})
	}
}

// fastReload shortens the reload debounce for the test.
func fastReload(t *testing.T) {
	old := policyReloadDebounce
	policyReloadDebounce = 50 * time.Millisecond
	t.Cleanup(func() { policyReloadDebounce = old })
}

func allows(a *Authorizer) bool {
	in := policyInput(context.Background(), rpcInput("/x.v1.XService/Get", http.MethodPost))
	return a.decide(context.Background(), in).allow
}

// waitFor polls cond for up to 5 seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A valid edit takes effect; an invalid one is rejected, logged, and the old
// policy keeps deciding.
func TestPolicyReload(t *testing.T) {
	fastReload(t)
	dir := policyDir(t, allowAllPolicy)
	sink := &logSink{}
	a, err := NewAuthorizer(t.Context(), dir, slog.New(slog.NewJSONHandler(sink, nil)))
	if err != nil {
		t.Fatal(err)
	}
	first := a.Revision()
	if !allows(a) {
		t.Fatal("allow-all policy denied")
	}

	writePolicy(t, dir, map[string]string{"authz.rego": denyAllPolicy})
	waitFor(t, "the edit to load", func() bool { return a.Revision() != first })
	second := a.Revision()
	if allows(a) {
		t.Error("deny-all policy allowed after reload")
	}
	if logs := sink.String(); !strings.Contains(logs, `"authz.previous_policy_revision":"`+first+`"`) ||
		!strings.Contains(logs, `"authz.policy_revision":"`+second+`"`) {
		t.Errorf("no policy loaded line with both revisions:\n%s", logs)
	}

	writePolicy(t, dir, map[string]string{"authz.rego": "package civil_os.authz\n\nallow if {\n"})
	waitFor(t, "the bad edit to be rejected", func() bool { return strings.Contains(sink.String(), "policy rejected") })
	if a.Revision() != second || allows(a) {
		t.Errorf("after a rejected edit: revision %s (want %s), allows %v (want false)", a.Revision(), second, allows(a))
	}
	if !strings.Contains(sink.String(), `"level":"ERROR","msg":"policy rejected"`) {
		t.Errorf("policy rejected isn't logged at ERROR:\n%s", sink.String())
	}
}

// A ConfigMap volume updates by pointing ..data at a new timestamped
// directory; the files are symlinks through ..data. The swap is picked up.
func TestPolicyReloadConfigMapSwap(t *testing.T) {
	fastReload(t)
	dir := t.TempDir()
	version := func(name, src string) {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		writePolicy(t, filepath.Join(dir, name), map[string]string{"authz.rego": src})
	}
	version("..2026_12_01_00_00_00.1", allowAllPolicy)
	if err := os.Symlink("..2026_12_01_00_00_00.1", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..data", "authz.rego"), filepath.Join(dir, "authz.rego")); err != nil {
		t.Fatal(err)
	}

	a, err := NewAuthorizer(t.Context(), dir, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	first := a.Revision()
	if !allows(a) {
		t.Fatal("allow-all policy denied")
	}

	version("..2026_12_01_00_01_00.2", denyAllPolicy)
	if err := os.Symlink("..2026_12_01_00_01_00.2", filepath.Join(dir, "..data_tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the swapped policy to load", func() bool { return a.Revision() != first })
	if allows(a) {
		t.Error("deny-all policy allowed after the swap")
	}
}

// The watcher stops with the gateway's context.
func TestPolicyWatcherStops(t *testing.T) {
	fastReload(t)
	dir := policyDir(t, allowAllPolicy)
	ctx, cancel := context.WithCancel(t.Context())
	a, err := NewAuthorizer(ctx, dir, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	first := a.Revision()
	cancel()
	time.Sleep(50 * time.Millisecond)
	writePolicy(t, dir, map[string]string{"authz.rego": denyAllPolicy})
	time.Sleep(300 * time.Millisecond)
	if a.Revision() != first {
		t.Error("the policy reloaded after the context ended")
	}
}

// BenchmarkDecide measures one decision on the default policy.
func BenchmarkDecide(b *testing.B) {
	a, err := NewAuthorizer(b.Context(), "", discardLogger())
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), userContextKey, Claims{Subject: "alice", Groups: []string{"staff"}})
	in := policyInput(ctx, rpcInput("/civil.public.parcels.v1.ParcelsService/GetParcel", http.MethodPost))
	for b.Loop() {
		if !a.decide(ctx, in).allow {
			b.Fatal("denied")
		}
	}
}

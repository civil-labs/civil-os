package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	validate "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"

	publicaddressesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1"
	publicaddressesv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1/addressesv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1/affordancesv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/improvements/v1/improvementsv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/instance/v1/instancev1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1/landusesv1connect"
	publicmodelingv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1/modelingv1connect"
	publicneighborhoodsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1"
	publicneighborhoodsv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1/neighborhoodsv1connect"
	publicoperationsv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1/operationsv1connect"
	publicparcelsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parcels/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/parcels/v1/parcelsv1connect"
	publicpartiesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1"
	publicpartiesv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1/partiesv1connect"
	publictransfersv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/transfers/v1/transfersv1connect"
	publicvaluationsv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/valuations/v1/valuationsv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/zoning/v1/zoningv1connect"
	meshaddressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	meshneighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	meshparcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	meshpartiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
	"github.com/civil-labs/civil-os/internal/testutil"
)

const (
	testClientID = "test-client"
	// testAudience is civil-os's audience in tests, as CIVIL_OS_GATEWAY_AUDIENCE.
	testAudience = "civil-os"
)

// accessToken mints the token an issuer gives testClientID for civil-os, as
// Dex does with the cross-client audience scope: aud holds both, azp the client.
func accessToken(t testing.TB, iss *testutil.Issuer, opts testutil.TokenOptions) string {
	t.Helper()
	opts.Audience = []string{testAudience, testClientID}
	opts.AuthorizedParty = testClientID
	return iss.Token(t, opts)
}

// meshCall is one request the fake mesh received.
type meshCall struct {
	procedure string
	req       *dynamicpb.Message
	header    http.Header
}

// fakeMesh serves every mesh procedure (reader and writer). It records each
// request and answers with a fully populated response, or with errCode.
type fakeMesh struct {
	mu      sync.Mutex
	calls   []meshCall
	resps   map[string]*dynamicpb.Message
	errCode connect.Code // 0: succeed
}

func newFakeMesh(t *testing.T) (*fakeMesh, string) {
	f := &fakeMesh{resps: map[string]*dynamicpb.Message{}}
	mux := http.NewServeMux()
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(fd.Package()), "civil.mesh.") {
			return true
		}
		for i := 0; i < fd.Services().Len(); i++ {
			sd := fd.Services().Get(i)
			for j := 0; j < sd.Methods().Len(); j++ {
				f.register(mux, sd.Methods().Get(j))
			}
		}
		return true
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, strings.TrimPrefix(srv.URL, "http://")
}

func (f *fakeMesh) register(mux *http.ServeMux, md protoreflect.MethodDescriptor) {
	procedure := fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
	resp := dynamicpb.NewMessage(md.Output())
	fillValid(resp, 3)
	f.resps[procedure] = resp

	mux.Handle(procedure, connect.NewUnaryHandler(procedure,
		func(_ context.Context, req *connect.Request[dynamicpb.Message]) (*connect.Response[dynamicpb.Message], error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.calls = append(f.calls, meshCall{procedure, req.Msg, req.Header().Clone()})
			if f.errCode != 0 {
				return nil, connect.NewError(f.errCode, errors.New("fake mesh error"))
			}
			return connect.NewResponse(resp), nil
		},
		connect.WithRequestInitializer(func(_ connect.Spec, msg any) error {
			*msg.(*dynamicpb.Message) = *dynamicpb.NewMessage(md.Input())
			return nil
		}),
	))
}

func (f *fakeMesh) reset(code connect.Code) []meshCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls, f.errCode = nil, code
	return calls
}

// fillValid fills m like fill, then rewrites string fields so they satisfy
// the public protovalidate rules: IDs become UUIDs and money becomes decimals.
func fillValid(m protoreflect.Message, depth int) {
	fill(m, depth)
	fixStrings(m)
}

func fixStrings(m protoreflect.Message) {
	if m.Descriptor().FullName() == "google.protobuf.FieldMask" {
		// The JSON form needs paths that are field names.
		paths := m.Mutable(m.Descriptor().Fields().ByName("paths")).List()
		for i := 0; i < paths.Len(); i++ {
			paths.Set(i, protoreflect.ValueOfString("postal_code"))
		}
		return
	}
	if m.Descriptor().FullName() == "google.protobuf.Any" {
		// The JSON form needs a type it can resolve.
		a, err := anypb.New(&emptypb.Empty{})
		if err != nil {
			panic(err)
		}
		proto.Reset(m.Interface())
		proto.Merge(m.Interface(), a)
		return
	}
	if m.Descriptor().FullName() == "google.type.Interval" {
		// Validation requires start_time < end_time.
		end := m.Descriptor().Fields().ByName("end_time")
		ts := m.Mutable(end).Message()
		ts.Set(ts.Descriptor().Fields().ByName("seconds"), protoreflect.ValueOfInt64(1_000_000))
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			if fd.MapValue().Message() != nil {
				v.Map().Range(func(_ protoreflect.MapKey, mv protoreflect.Value) bool { fixStrings(mv.Message()); return true })
			}
		case fd.IsList():
			for i := 0; i < v.List().Len(); i++ {
				if fd.Message() != nil {
					fixStrings(v.List().Get(i).Message())
				} else if fd.Kind() == protoreflect.StringKind {
					v.List().Set(i, protoreflect.ValueOfString(validString(fd)))
				}
			}
		case fd.Message() != nil:
			fixStrings(v.Message())
		case fd.Kind() == protoreflect.StringKind:
			m.Set(fd, protoreflect.ValueOfString(validString(fd)))
		}
		return true
	})
}

func validString(fd protoreflect.FieldDescriptor) string {
	name := string(fd.Name())
	switch {
	case strings.HasSuffix(string(fd.FullName()), ".storage.v1.Checksum.value"):
		return strings.Repeat("ab", 32)
	case name == "id" || strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "_ids"):
		return testutil.ParcelID(int(fd.Number()))
	case strings.Contains(name, "value") || strings.Contains(name, "price"):
		return "1234.5"
	case name == "code":
		return "ZZ" // fits both the country and the administrative area code patterns
	case strings.Contains(name, "wkt"):
		return "POLYGON((0 0, 1 0, 1 1, 0 1, 0 0))"
	case name == "properties":
		return `{"k":"v"}`
	}
	return name + "-value"
}

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

type gateway struct {
	url    string
	mesh   *fakeMesh
	issuer *testutil.Issuer
	token  string
}

// startGateway runs the real gateway handler against a fake mesh, a fake
// tile server and a fake OIDC issuer. mutate may adjust the config.
func startGateway(t *testing.T, mutate func(*Config)) *gateway {
	t.Helper()
	return startGatewayWithLogger(t, mutate, discardLogger())
}

// startGatewayWithLogger is startGateway, logging to logger.
func startGatewayWithLogger(t *testing.T, mutate func(*Config), logger *slog.Logger) *gateway {
	t.Helper()
	mesh, meshHost := newFakeMesh(t)
	issuer := testutil.NewIssuer(t)

	tiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "https://tile-server.invalid")
		w.Header().Set("X-Tile-Path", r.URL.Path)
		w.Header().Set("X-Seen-Forwarded-Host", r.Header.Get("X-Forwarded-Host"))
		w.Header().Set("X-Seen-Forwarded-Proto", r.Header.Get("X-Forwarded-Proto"))
		w.Header().Set("X-Seen-Real-IP", r.Header.Get("X-Real-IP"))
		w.Header().Set("X-Seen-Authorization", r.Header.Get("Authorization"))
		w.Header().Set("X-Seen-Cookie", r.Header.Get("Cookie"))
		_, _ = w.Write([]byte("tile"))
	}))
	t.Cleanup(tiles.Close)

	metadata := filepath.Join(t.TempDir(), "instance-metadata.json")
	if err := os.WriteFile(metadata, []byte(`{"name":"Fixture County","center":[-140,-40]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{
		Port:                8080,
		AuthServer:          issuer.URL,
		IDPHost:             issuer.Host,
		DBReaderHost:        meshHost,
		DBWriterHost:        meshHost,
		JobRunnerHost:       meshHost,
		TileServerHost:      strings.TrimPrefix(tiles.URL, "http://"),
		Audience:            testAudience,
		AllowedClientsIds:   []string{testClientID},
		InstanceMetadataUrl: metadata,
	}
	if mutate != nil {
		mutate(cfg)
	}
	h, err := newHandler(t.Context(), cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	// Serve HTTP/1 and h2c, as run does, so gRPC clients can call it.
	srv := httptest.NewUnstartedServer(h)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	return &gateway{
		url:    srv.URL,
		mesh:   mesh,
		issuer: issuer,
		token:  accessToken(t, issuer, testutil.TokenOptions{}),
	}
}

// call invokes a public procedure with a dynamic request, authenticated.
func (g *gateway) call(t *testing.T, md protoreflect.MethodDescriptor, req *dynamicpb.Message, header http.Header) (*dynamicpb.Message, error) {
	t.Helper()
	procedure := fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
	client := connect.NewClient[dynamicpb.Message, dynamicpb.Message](http.DefaultClient, g.url+procedure,
		connect.WithResponseInitializer(func(_ connect.Spec, msg any) error {
			*msg.(*dynamicpb.Message) = *dynamicpb.NewMessage(md.Output())
			return nil
		}))
	r := connect.NewRequest(req)
	r.Header().Set("Authorization", "Bearer "+g.token)
	for k, v := range header {
		r.Header()[k] = v
	}
	res, err := client.CallUnary(context.Background(), r)
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// TestMeshServiceNames: every mesh service is a public service's domain plus
// ReadService or WriteService, such as ParcelsService -> ParcelsReadService
// (docs/archive/mesh-plural-service-names/spec.md).
func TestMeshServiceNames(t *testing.T) {
	public := map[string]bool{}
	var mesh []string
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		pkg := string(fd.Package())
		for i := 0; i < fd.Services().Len(); i++ {
			name := string(fd.Services().Get(i).Name())
			switch {
			case strings.HasPrefix(pkg, "civil.public."):
				public[name] = true
			case strings.HasPrefix(pkg, "civil.mesh."):
				mesh = append(mesh, pkg+"."+name)
			}
		}
		return true
	})
	if len(mesh) == 0 || len(public) == 0 {
		t.Fatalf("found %d mesh and %d public services; the registry walk is broken", len(mesh), len(public))
	}
	for _, full := range mesh {
		name := full[strings.LastIndex(full, ".")+1:]
		var domain string
		ok := false
		for _, suffix := range []string{"ReadService", "WriteService", "JobService"} {
			if domain, ok = strings.CutSuffix(name, suffix); ok {
				break
			}
		}
		if !ok {
			t.Errorf("%s: a mesh service name must end in ReadService, WriteService or JobService", full)
			continue
		}
		if !public[domain+"Service"] {
			t.Errorf("%s: no public %sService to match", full, domain)
		}
	}
}

// publicServices are the services the gateway serves from the mesh.
var publicServices = []string{
	parcelsv1connect.ParcelsServiceName,
	improvementsv1connect.ImprovementsServiceName,
	landusesv1connect.LandUsesServiceName,
	zoningv1connect.ZoningServiceName,
	publicvaluationsv1connect.ValuationsServiceName,
	publicneighborhoodsv1connect.NeighborhoodsServiceName,
	publictransfersv1connect.RealPropertyTransfersServiceName,
	publicaddressesv1connect.AddressesServiceName,
	publicpartiesv1connect.PartiesServiceName,
	affordancesv1connect.AffordancesServiceName,
	publicoperationsv1connect.OperationsServiceName,
	publicmodelingv1connect.ModelingDatasetsServiceName,
	publicmodelingv1connect.ModelingRunsServiceName,
}

// localMethods answer without calling the mesh.
var localMethods = map[string]bool{
	"GetNumericalParcelAttributeStatsById":   true, // placeholder data
	"GetCategoricalParcelAttributeStatsById": true, // placeholder data
}

func methods(t *testing.T, service string) []protoreflect.MethodDescriptor {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		t.Fatal(err)
	}
	sd := d.(protoreflect.ServiceDescriptor)
	var out []protoreflect.MethodDescriptor
	for i := 0; i < sd.Methods().Len(); i++ {
		out = append(out, sd.Methods().Get(i))
	}
	return out
}

// TestPublicRPCs checks every public RPC end to end through the gateway:
// the request reaches the mesh method of the same name with every field
// copied, the response comes back with every field copied, and a mesh error
// code reaches the caller unchanged.
func TestPublicRPCs(t *testing.T) {
	g := startGateway(t, nil)
	for _, service := range publicServices {
		for _, md := range methods(t, service) {
			t.Run(string(md.Name()), func(t *testing.T) {
				req := dynamicpb.NewMessage(md.Input())
				fillValid(req, 3)

				g.mesh.reset(0)
				res, err := g.call(t, md, req, nil)
				if err != nil {
					t.Fatalf("call: %v", err)
				}
				calls := g.mesh.reset(connect.CodeNotFound)

				if localMethods[string(md.Name())] {
					if len(calls) != 0 {
						t.Errorf("expected no mesh call, got %d", len(calls))
					}
					return
				}
				if len(calls) != 1 {
					t.Fatalf("expected one mesh call, got %d", len(calls))
				}
				if !strings.HasSuffix(calls[0].procedure, "/"+string(md.Name())) {
					t.Errorf("routed to %s", calls[0].procedure)
				}
				if got, want := asJSON(t, calls[0].req), asJSON(t, req); !reflect.DeepEqual(got, want) {
					t.Errorf("mesh request differs from public request:\n mesh   %v\n public %v", got, want)
				}
				if got, want := asJSON(t, res), asJSON(t, g.mesh.resps[calls[0].procedure]); !reflect.DeepEqual(got, want) {
					t.Errorf("public response differs from mesh response:\n public %v\n mesh   %v", got, want)
				}

				_, err = g.call(t, md, req, nil)
				if code := connect.CodeOf(err); code != connect.CodeNotFound {
					t.Errorf("mesh NotFound reached the caller as %v (%v)", code, err)
				}
				g.mesh.reset(0)
			})
		}
	}
}

// TestPublicRPCValidation sends each RPC that takes IDs a malformed ID and
// expects InvalidArgument from protovalidate before the mesh is called.
func TestPublicRPCValidation(t *testing.T) {
	g := startGateway(t, nil)
	tested := 0
	for _, service := range publicServices {
		for _, md := range methods(t, service) {
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			if !breakIDs(req) {
				continue
			}
			tested++
			t.Run(string(md.Name()), func(t *testing.T) {
				g.mesh.reset(0)
				_, err := g.call(t, md, req, nil)
				if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
					t.Errorf("got %v (%v), want InvalidArgument", code, err)
				}
				if calls := g.mesh.reset(0); len(calls) != 0 {
					t.Errorf("invalid request reached the mesh")
				}
			})
		}
	}
	if tested == 0 {
		t.Fatal("no RPC with ID fields found")
	}
}

// hasUUIDRule reports whether fd (or each item of repeated fd) carries a
// protovalidate string.uuid rule.
func hasUUIDRule(fd protoreflect.FieldDescriptor) bool {
	rules, ok := proto.GetExtension(fd.Options(), validate.E_Field).(*validate.FieldRules)
	if !ok || rules == nil {
		return false
	}
	return rules.GetString().GetUuid() || rules.GetRepeated().GetItems().GetString().GetUuid()
}

// breakIDs replaces each top-level UUID-validated string in req with a
// non-UUID. It reports whether the request has such a field.
func breakIDs(req *dynamicpb.Message) bool {
	broke := false
	req.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.IsMap() || !hasUUIDRule(fd) {
			return true
		}
		if fd.IsList() {
			v.List().Set(0, protoreflect.ValueOfString("not-a-uuid"))
		} else {
			req.Set(fd, protoreflect.ValueOfString("not-a-uuid"))
		}
		broke = true
		return true
	})
	return broke
}

// parcelWrites are the ParcelsService RPCs served by the database writer
// (docs/archive/parcel-writes/plan.md). Later PRs add rows.
var parcelWrites = []string{
	"CreateParcel", "CorrectParcel", "CorrectParcelGeometry",
	"ChangeParcel", "ChangeParcelGeometry", "RetireParcel", "VoidParcel",
	"MoveParcelBoundary", "RemoveParcelBoundary", "MoveParcelGeometryBoundary", "RemoveParcelGeometryBoundary",
}

func parcelMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, parcelsv1connect.ParcelsServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("ParcelsService.%s not found", name)
	return nil
}

// Every ParcelsService RPC that isn't a read is in parcelWrites, so the
// tests below can't miss one. Most parcel reads predate the
// NO_SIDE_EFFECTS option, so a read is known by its name.
func TestParcelWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, parcelsv1connect.ParcelsServiceName) {
		name := string(md.Name())
		if !strings.HasPrefix(name, "Get") && !strings.HasPrefix(name, "Search") {
			writes = append(writes, name)
		}
	}
	slices.Sort(writes)
	want := slices.Sorted(slices.Values(parcelWrites))
	if !slices.Equal(writes, want) {
		t.Errorf("ParcelsService writes = %v, parcelWrites = %v", writes, want)
	}
}

func TestParcelWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range parcelWrites {
		t.Run(name, func(t *testing.T) {
			md := parcelMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.parcels.v1.ParcelsWriteService/"+name {
				t.Fatalf("expected one ParcelsWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestParcelWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range parcelWrites {
		t.Run(name, func(t *testing.T) {
			md := parcelMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			_, err := g.call(t, md, req, nil)
			if code := connect.CodeOf(err); code != connect.CodeUnavailable {
				t.Errorf("got %v (%v), want Unavailable", code, err)
			}
			if calls := g.mesh.reset(0); len(calls) != 0 {
				t.Errorf("mesh was called %d times", len(calls))
			}
		})
	}
}

// addressWrites are the AddressesService RPCs served by the database writer.
// Later PRs add rows (docs/archive/address-writes/plan.md). The country writes
// go to the same writer service (docs/archive/country-writes/spec.md), and so
// do the administrative area writes (docs/archive/administrative-area-writes/spec.md).
var addressWrites = []string{
	"CreateAddress", "CorrectAddress", "ChangeAddress", "RetireAddress", "VoidAddress",
	"MoveAddressBoundary", "RemoveAddressBoundary",
	"CreateCountry", "CorrectCountry", "DeleteCountry", "AddCountryName", "RemoveCountryName",
	"CreateAdministrativeArea", "CorrectAdministrativeArea", "DeleteAdministrativeArea",
}

func addressMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, publicaddressesv1connect.AddressesServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("AddressesService.%s not found", name)
	return nil
}

// Every AddressesService RPC that isn't a read is in addressWrites, so the
// tests below can't miss one.
func TestAddressWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, publicaddressesv1connect.AddressesServiceName) {
		if opts, ok := md.Options().(*descriptorpb.MethodOptions); !ok || opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			writes = append(writes, string(md.Name()))
		}
	}
	if !slices.Equal(writes, addressWrites) {
		t.Errorf("AddressesService writes = %v, addressWrites = %v", writes, addressWrites)
	}
}

// RemoveAddressBoundary maps Keep by number, so the public and mesh enums
// must agree on every value.
func TestKeepValuesMatch(t *testing.T) {
	for _, c := range []struct {
		name      string
		pub, mesh protoreflect.EnumValueDescriptors
	}{
		{"addresses", publicaddressesv1.Keep(0).Descriptor().Values(), meshaddressesv1.Keep(0).Descriptor().Values()},
		{"parcels", publicparcelsv1.Keep(0).Descriptor().Values(), meshparcelsv1.Keep(0).Descriptor().Values()},
		{"parties", publicpartiesv1.Keep(0).Descriptor().Values(), meshpartiesv1.Keep(0).Descriptor().Values()},
		{"neighborhoods", publicneighborhoodsv1.Keep(0).Descriptor().Values(), meshneighborhoodsv1.Keep(0).Descriptor().Values()},
	} {
		if c.pub.Len() != c.mesh.Len() {
			t.Fatalf("%s: public Keep has %d values, mesh %d", c.name, c.pub.Len(), c.mesh.Len())
		}
		for i := 0; i < c.pub.Len(); i++ {
			p := c.pub.Get(i)
			m := c.mesh.ByNumber(p.Number())
			if m == nil || m.Name() != p.Name() {
				t.Errorf("%s: public %s = %d, mesh has %v", c.name, p.Name(), p.Number(), m)
			}
		}
	}
}

func TestAddressWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range addressWrites {
		t.Run(name, func(t *testing.T) {
			md := addressMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.addresses.v1.AddressesWriteService/"+name {
				t.Fatalf("expected one AddressesWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestAddressWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range addressWrites {
		t.Run(name, func(t *testing.T) {
			md := addressMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			_, err := g.call(t, md, req, nil)
			if code := connect.CodeOf(err); code != connect.CodeUnavailable {
				t.Errorf("got %v (%v), want Unavailable", code, err)
			}
			if calls := g.mesh.reset(0); len(calls) != 0 {
				t.Errorf("mesh was called %d times", len(calls))
			}
		})
	}
}

// landUseWrites are the LandUsesService RPCs served by the database writer
// (docs/archive/land-use-writes/spec.md).
var landUseWrites = []string{
	"CreateLandUse", "CorrectLandUse", "DeleteLandUse",
	"CreateLandUseType", "CorrectLandUseType", "DeleteLandUseType",
}

func landUseMethod(t *testing.T, name string) protoreflect.MethodDescriptor {
	t.Helper()
	for _, md := range methods(t, landusesv1connect.LandUsesServiceName) {
		if string(md.Name()) == name {
			return md
		}
	}
	t.Fatalf("LandUsesService.%s not found", name)
	return nil
}

// Every LandUsesService RPC that isn't a read is in landUseWrites.
func TestLandUseWritesListed(t *testing.T) {
	var writes []string
	for _, md := range methods(t, landusesv1connect.LandUsesServiceName) {
		if opts, ok := md.Options().(*descriptorpb.MethodOptions); !ok || opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			writes = append(writes, string(md.Name()))
		}
	}
	if !slices.Equal(writes, landUseWrites) {
		t.Errorf("LandUsesService writes = %v, landUseWrites = %v", writes, landUseWrites)
	}
}

func TestLandUseWritesForwardTraceparent(t *testing.T) {
	g := startGateway(t, nil)
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, name := range landUseWrites {
		t.Run(name, func(t *testing.T) {
			md := landUseMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			g.mesh.reset(0)
			if _, err := g.call(t, md, req, http.Header{"Traceparent": {tp}}); err != nil {
				t.Fatal(err)
			}
			calls := g.mesh.reset(0)
			if len(calls) != 1 || calls[0].procedure != "/civil.mesh.landuses.v1.LandUsesWriteService/"+name {
				t.Fatalf("expected one LandUsesWriteService/%s call, got %+v", name, calls)
			}
			if got := calls[0].header.Get("Traceparent"); got != tp {
				t.Errorf("traceparent = %q, want %q", got, tp)
			}
		})
	}
}

func TestLandUseWritesWithoutWriter(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.DBWriterHost = "" })
	for _, name := range landUseWrites {
		t.Run(name, func(t *testing.T) {
			md := landUseMethod(t, name)
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			_, err := g.call(t, md, req, nil)
			if code := connect.CodeOf(err); code != connect.CodeUnavailable {
				t.Errorf("got %v (%v), want Unavailable", code, err)
			}
			if calls := g.mesh.reset(0); len(calls) != 0 {
				t.Errorf("mesh was called %d times", len(calls))
			}
		})
	}
}

func TestInstanceMetadata(t *testing.T) {
	g := startGateway(t, nil)
	md := methods(t, instancev1connect.InstanceServiceName)[0]

	// No Authorization header: the instance service is public so clients can
	// discover the issuer before signing in.
	g.token = ""
	res, err := g.call(t, md, dynamicpb.NewMessage(md.Input()), nil)
	if err != nil {
		t.Fatal(err)
	}
	j := asJSON(t, res)
	if j["auth_issuer_url"] != g.issuer.URL {
		t.Errorf("auth_issuer_url = %v, want %s", j["auth_issuer_url"], g.issuer.URL)
	}
	if meta, _ := j["metadata"].(map[string]any); meta["name"] != "Fixture County" {
		t.Errorf("metadata = %v", j["metadata"])
	}
}

func TestInstanceMetadataMissingFile(t *testing.T) {
	g := startGateway(t, func(c *Config) { c.InstanceMetadataUrl = filepath.Join(t.TempDir(), "missing.json") })
	md := methods(t, instancev1connect.InstanceServiceName)[0]
	_, err := g.call(t, md, dynamicpb.NewMessage(md.Input()), nil)
	if code := connect.CodeOf(err); code != connect.CodeInternal {
		t.Errorf("got %v, want Internal", code)
	}
}

func TestTileProxy(t *testing.T) {
	g := startGateway(t, nil)

	req, _ := http.NewRequest(http.MethodGet, g.url+"/tiles/parcels/14/1820/10181", nil)
	if res, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	} else if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated tile request: status %d, want 401", res.StatusCode)
	}

	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Cookie", "session=browser-cookie")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != "tile" {
		t.Fatalf("status %d body %q", res.StatusCode, body)
	}
	// The tile server doesn't use credentials, so it never gets them.
	for _, h := range []string{"X-Seen-Authorization", "X-Seen-Cookie"} {
		if res.Header.Get(h) != "" {
			t.Errorf("tile server got a %s header, want none", strings.TrimPrefix(h, "X-Seen-"))
		}
	}
	if got := res.Header.Get("X-Seen-Forwarded-Proto"); got != "https" {
		t.Errorf("X-Forwarded-Proto = %q, want https", got)
	}
	if got := res.Header.Get("X-Seen-Real-IP"); got == "" {
		t.Error("X-Real-IP not set")
	}
	if got := res.Header.Get("X-Tile-Path"); got != "/tiles/parcels/14/1820/10181" {
		t.Errorf("tile server saw path %q", got)
	}
	if got := res.Header.Get("X-Seen-Forwarded-Host"); got == "" {
		t.Error("X-Forwarded-Host not set")
	}
	if got := res.Header.Values("Access-Control-Allow-Origin"); len(got) != 1 || got[0] != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want the gateway's single *", got)
	}
}

// The gateway is ready with nothing behind it. The old /health is gone.
func TestHealth(t *testing.T) {
	g := startGateway(t, func(c *Config) {
		const nothing = "127.0.0.1:1"
		c.DBReaderHost, c.DBWriterHost, c.JobRunnerHost, c.TileServerHost = nothing, nothing, nothing, nothing
		c.IDPHost = nothing
	})
	for path, want := range map[string]int{"/readyz": 200, "/livez": 200, "/health": 404} {
		res, err := http.Get(g.url + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s status %d, want %d", path, res.StatusCode, want)
		}
	}
}

// TestDexServiceRemoved: DexService is no longer served
// (docs/archive/remove-dex-service/spec.md). The path is a string because its
// generated client is gone.
func TestDexServiceRemoved(t *testing.T) {
	g := startGateway(t, nil)
	req, _ := http.NewRequest(http.MethodPost, g.url+"/civil.public.dex.v1.DexService/ListClients", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("status %d, want 404", res.StatusCode)
	}
}

// TestComparablesRequireUUIDs: selected_parcel_ids must be UUIDs on both
// comparables RPCs; a malformed ID is rejected before the mesh is called.
func TestComparablesRequireUUIDs(t *testing.T) {
	g := startGateway(t, nil)
	for _, md := range methods(t, parcelsv1connect.ParcelsServiceName) {
		if md.Name() != "GetEquityComparables" && md.Name() != "GetSalesComparables" {
			continue
		}
		t.Run(string(md.Name()), func(t *testing.T) {
			ids := md.Input().Fields().ByName("selected_parcel_ids")
			for _, tc := range []struct {
				id   string
				want connect.Code
			}{
				{testutil.ParcelID(1), 0},
				{"parcel-1", connect.CodeInvalidArgument},
				{"", connect.CodeInvalidArgument},
			} {
				req := dynamicpb.NewMessage(md.Input())
				fillValid(req, 3)
				list := req.Mutable(ids).List()
				list.Append(protoreflect.ValueOfString(tc.id))

				g.mesh.reset(0)
				_, err := g.call(t, md, req, nil)
				calls := g.mesh.reset(0)
				if code := connect.CodeOf(err); err != nil && code != tc.want || err == nil && tc.want != 0 {
					t.Errorf("id %q: got %v (%v), want %v", tc.id, code, err, tc.want)
				}
				if tc.want != 0 && len(calls) != 0 {
					t.Errorf("id %q reached the mesh", tc.id)
				}
			}
		})
	}
}

// methodRecorder records the HTTP method of every request it sends.
type methodRecorder struct {
	mu      sync.Mutex
	methods []string
}

func (m *methodRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	m.mu.Lock()
	m.methods = append(m.methods, r.Method)
	m.mu.Unlock()
	return http.DefaultTransport.RoundTrip(r)
}

// TestNeighborhoodRPCsOverGET calls each NeighborhoodsService read with
// Connect GET. The handler only accepts GET for NO_SIDE_EFFECTS procedures,
// so a call that reaches the mesh proves the idempotency level reaches it.
func TestNeighborhoodRPCsOverGET(t *testing.T) {
	g := startGateway(t, nil)
	for _, md := range methods(t, publicneighborhoodsv1connect.NeighborhoodsServiceName) {
		if !isRead(md) {
			continue
		}
		t.Run(string(md.Name()), func(t *testing.T) {
			rec := &methodRecorder{}
			procedure := fmt.Sprintf("/%s/%s", md.Parent().FullName(), md.Name())
			client := connect.NewClient[dynamicpb.Message, dynamicpb.Message](&http.Client{Transport: rec}, g.url+procedure,
				connect.WithHTTPGet(),
				connect.WithIdempotency(connect.IdempotencyNoSideEffects),
				connect.WithResponseInitializer(func(_ connect.Spec, msg any) error {
					*msg.(*dynamicpb.Message) = *dynamicpb.NewMessage(md.Output())
					return nil
				}))
			req := dynamicpb.NewMessage(md.Input())
			fillValid(req, 3)
			r := connect.NewRequest(req)
			r.Header().Set("Authorization", "Bearer "+g.token)

			g.mesh.reset(0)
			if _, err := client.CallUnary(context.Background(), r); err != nil {
				t.Fatalf("GET call: %v", err)
			}
			if calls := g.mesh.reset(0); len(calls) != 1 {
				t.Errorf("expected one mesh call, got %d", len(calls))
			}
			if len(rec.methods) != 1 || rec.methods[0] != http.MethodGet {
				t.Errorf("sent %v, want one GET", rec.methods)
			}
		})
	}
}

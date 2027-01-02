//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelingv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1/modelingv1connect"
	operationsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1/operationsv1connect"
	storagev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// storeClient reaches the object store at s3.localhost. Browsers resolve
// *.localhost to loopback, but not every host's resolver does.
var storeClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(addr); err == nil && strings.HasSuffix(host, ".localhost") {
			addr = net.JoinHostPort("127.0.0.1", port)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}},
}

// TestModelingDataset makes a dataset, follows its operation, downloads every
// file with the signed URLs, and reads them with pandas and geopandas
// (docs/archive/modeling-datasets/spec.md, Testing).
func TestModelingDataset(t *testing.T) {
	waitHealthy(t)
	token := login(t)
	ctx := context.Background()
	datasets := modelingv1connect.NewModelingDatasetsServiceClient(httpClient, gatewayURL, connect.WithHTTPGet())

	valuation := tu.FixtureID(tu.ValuationPrefix, 1)
	created, err := datasets.CreateModelingDataset(ctx, authed(token, &modelingv1.CreateModelingDatasetRequest{
		SalesSince:  timestamppb.New(time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)),
		ValuationId: &valuation,
	}))
	if err != nil {
		t.Fatal(err)
	}
	op := follow(t, token, created.Msg.GetOperation())
	var made modelingv1.ModelingDataset
	if err := op.GetResponse().UnmarshalTo(&made); err != nil {
		t.Fatalf("operation %+v: %v", op, err)
	}

	got, err := datasets.GetModelingDataset(ctx, authed(token, &modelingv1.GetModelingDatasetRequest{Id: made.GetId()}))
	if err != nil || !proto.Equal(got.Msg.GetDataset(), &made) {
		t.Fatalf("GetModelingDataset: %v, %v; want the operation's %+v", got, err, &made)
	}
	listed, err := datasets.ListModelingDatasets(ctx, authed(token, &modelingv1.ListModelingDatasetsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(listed.Msg.GetDatasets(), func(d *modelingv1.ModelingDataset) bool { return proto.Equal(d, &made) }) {
		t.Errorf("ListModelingDatasets doesn't have dataset %s", made.GetId())
	}

	urls, err := datasets.GetModelingDatasetDownloadUrls(ctx, authed(token, &modelingv1.GetModelingDatasetDownloadUrlsRequest{Id: made.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	if len(urls.Msg.GetDownloads()) != len(made.GetFiles()) || len(made.GetFiles()) != 22 {
		t.Fatalf("%d downloads of %d files; want 22", len(urls.Msg.GetDownloads()), len(made.GetFiles()))
	}
	dir := t.TempDir()
	for i, d := range urls.Msg.GetDownloads() {
		f := made.GetFiles()[i]
		name := strings.ToLower(strings.TrimPrefix(d.GetName().String(), "MODELING_DATASET_FILE_NAME_"))
		body := download(t, d.GetTarget())
		sum := sha256.Sum256(body)
		if d.GetName() != f.GetName() || int64(len(body)) != f.GetSizeBytes() ||
			hex.EncodeToString(sum[:]) != f.GetChecksum().GetValue() || !proto.Equal(d.GetTarget().GetChecksum(), f.GetChecksum()) {
			t.Errorf("%s: %d bytes don't match %+v", name, len(body), f)
		}
		ext := ".parquet"
		if d.GetName() == modelingv1.ModelingDatasetFileName_MODELING_DATASET_FILE_NAME_MANIFEST {
			ext = ".json"
		}
		if err := os.WriteFile(filepath.Join(dir, name+ext), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	uv, err := exec.LookPath("uv")
	if err != nil {
		t.Fatal("uv isn't on PATH: run the tests with `mise run test:e2e`, or `mise exec -- go test …`")
	}
	out, err := exec.Command(uv, "run", "--script", "read_dataset.py", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("read_dataset.py: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// follow polls an operation until it's done.
func follow(t *testing.T, token string, op *operationsv1.Operation) *operationsv1.Operation {
	t.Helper()
	ops := operationsv1connect.NewOperationsServiceClient(httpClient, gatewayURL, connect.WithHTTPGet())
	for deadline := time.Now().Add(60 * time.Second); !op.GetDone(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the operation isn't done after 60 s: %+v", op)
		}
		res, err := ops.GetOperation(context.Background(), authed(token, &operationsv1.GetOperationRequest{Id: op.GetId()}))
		if err != nil {
			t.Fatal(err)
		}
		op = res.Msg.GetOperation()
	}
	return op
}

// download fetches a file from its signed URL.
func download(t *testing.T, target *storagev1.DownloadTarget) []byte {
	t.Helper()
	return send(t, target.GetRequest(), nil)
}

// send sends a signed request as it's given, and returns the answer's body.
func send(t *testing.T, signed *storagev1.SignedRequest, data []byte) []byte {
	t.Helper()
	req, err := http.NewRequest(signed.GetMethod(), signed.GetUrl(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range signed.GetRequiredHeaders() {
		req.Header.Set(k, v)
	}
	res, err := storeClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s to the store: HTTP %d, %v\n%s", signed.GetMethod(), res.StatusCode, err, body)
	}
	return body
}

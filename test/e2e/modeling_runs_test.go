//go:build e2e

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelingv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1/modelingv1connect"
	operationsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1"
	storagev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
	"github.com/civil-labs/civil-os/internal/testutil/runfiles"
)

func runFileName(name string) modelingv1.ModelingRunFileName {
	return modelingv1.ModelingRunFileName(modelingv1.ModelingRunFileName_value["MODELING_RUN_FILE_NAME_"+strings.ToUpper(name)])
}

// TestModelingRun makes a dataset, uploads a run of it with only the public
// API, finds it in the lists, and downloads every file. A run with mistakes
// gets them all back (docs/archive/modeling-runs/spec.md, Testing).
func TestModelingRun(t *testing.T) {
	waitHealthy(t)
	token := login(t)
	ctx := context.Background()
	datasets := modelingv1connect.NewModelingDatasetsServiceClient(httpClient, gatewayURL)
	runs := modelingv1connect.NewModelingRunsServiceClient(httpClient, gatewayURL, connect.WithHTTPGet())

	created, err := datasets.CreateModelingDataset(ctx, authed(token, &modelingv1.CreateModelingDatasetRequest{
		SalesSince: timestamppb.New(time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	op := follow(t, token, created.Msg.GetOperation())
	var dataset modelingv1.ModelingDataset
	if err := op.GetResponse().UnmarshalTo(&dataset); err != nil {
		t.Fatalf("operation %+v: %v", op, err)
	}

	// register uploads the files and follows the operation to its end.
	register := func(files map[string][]byte) *operationsv1.Operation {
		t.Helper()
		req := &modelingv1.CreateModelingRunUploadUrlsRequest{}
		names := slices.Sorted(maps.Keys(files))
		for _, name := range names {
			sum := sha256.Sum256(files[name])
			contentType := "application/vnd.apache.parquet"
			if name == "manifest" || name == "settings" {
				contentType = "application/json"
			}
			req.Files = append(req.Files, &modelingv1.ModelingRunUploadFile{Name: runFileName(name), File: &storagev1.UploadRequestFields{
				SizeBytes: int64(len(files[name])), ContentType: contentType,
				Checksums: []*storagev1.Checksum{{Algorithm: storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256, Value: hex.EncodeToString(sum[:])}},
			}})
		}
		urls, err := runs.CreateModelingRunUploadUrls(ctx, authed(token, req))
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for i, u := range urls.Msg.GetUploads() {
			send(t, u.GetTarget().GetSingle(), files[names[i]])
			ids = append(ids, u.GetTarget().GetUploadId())
		}
		res, err := runs.CreateModelingRun(ctx, authed(token, &modelingv1.CreateModelingRunRequest{UploadIds: ids}))
		if err != nil {
			t.Fatal(err)
		}
		return follow(t, token, res.Msg.GetOperation())
	}

	files := runfiles.Property(dataset.GetId()).Files(t)
	op = register(files)
	var run modelingv1.ModelingRun
	if err := op.GetResponse().UnmarshalTo(&run); err != nil {
		t.Fatalf("operation %+v: %v", op, err)
	}
	got, err := runs.GetModelingRun(ctx, authed(token, &modelingv1.GetModelingRunRequest{Id: run.GetId()}))
	if err != nil || !proto.Equal(got.Msg.GetRun(), &run) {
		t.Fatalf("GetModelingRun: %v, %v; want the operation's %+v", got, err, &run)
	}

	other := tu.MissingID
	const (
		property = modelingv1.ModelingRunValueKind_MODELING_RUN_VALUE_KIND_PROPERTY
		land     = modelingv1.ModelingRunValueKind_MODELING_RUN_VALUE_KIND_LAND
	)
	for name, tc := range map[string]struct {
		req  *modelingv1.ListModelingRunsRequest
		want bool
	}{
		"no filter":       {&modelingv1.ListModelingRunsRequest{}, true},
		"its dataset":     {&modelingv1.ListModelingRunsRequest{DatasetId: &dataset.Id}, true},
		"its kind":        {&modelingv1.ListModelingRunsRequest{ValueKind: property.Enum()}, true},
		"both":            {&modelingv1.ListModelingRunsRequest{DatasetId: &dataset.Id, ValueKind: property.Enum()}, true},
		"another dataset": {&modelingv1.ListModelingRunsRequest{DatasetId: &other}, false},
		"the other kind":  {&modelingv1.ListModelingRunsRequest{DatasetId: &dataset.Id, ValueKind: land.Enum()}, false},
	} {
		res, err := runs.ListModelingRuns(ctx, authed(token, tc.req))
		if err != nil {
			t.Fatal(err)
		}
		if has := slices.ContainsFunc(res.Msg.GetRuns(), func(r *modelingv1.ModelingRun) bool { return proto.Equal(r, &run) }); has != tc.want {
			t.Errorf("listing by %s has the run: %v, want %v", name, has, tc.want)
		}
	}

	urls, err := runs.GetModelingRunDownloadUrls(ctx, authed(token, &modelingv1.GetModelingRunDownloadUrlsRequest{Id: run.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	if len(urls.Msg.GetDownloads()) != len(files) || len(run.GetFiles()) != len(files) {
		t.Fatalf("%d downloads of %d files; want %d", len(urls.Msg.GetDownloads()), len(run.GetFiles()), len(files))
	}
	for i, d := range urls.Msg.GetDownloads() {
		f := run.GetFiles()[i]
		name := strings.ToLower(strings.TrimPrefix(d.GetName().String(), "MODELING_RUN_FILE_NAME_"))
		sum := sha256.Sum256(download(t, d.GetTarget()))
		want := sha256.Sum256(files[name])
		if d.GetName() != f.GetName() || sum != want || hex.EncodeToString(sum[:]) != f.GetChecksum().GetValue() ||
			!proto.Equal(d.GetTarget().GetChecksum(), f.GetChecksum()) {
			t.Errorf("%s doesn't come back as it was uploaded: %+v", name, f)
		}
	}

	bad := runfiles.Required(dataset.GetId())
	bad.Manifest["revises_id"] = tu.MissingID
	bad.Tables["predictions"].Rows[0]["value"] = nil
	op = register(bad.Files(t))
	var list errdetails.BadRequest
	if details := op.GetError().GetDetails(); connect.Code(op.GetError().GetCode()) != connect.CodeInvalidArgument ||
		len(details) != 1 || details[0].UnmarshalTo(&list) != nil {
		t.Fatalf("a run with mistakes: %+v", op)
	}
	var fields []string
	for _, f := range list.GetFieldViolations() {
		fields = append(fields, f.GetField())
	}
	if !slices.Equal(fields, []string{"manifest.revises_id", "predictions.value"}) {
		t.Errorf("problems with %v; want both mistakes", fields)
	}
}

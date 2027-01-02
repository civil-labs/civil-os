//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1/modelingv1connect"
	storagev1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/storage/v1"
	"github.com/civil-labs/civil-os/internal/jobs"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	tu "github.com/civil-labs/civil-os/internal/testutil"
	"github.com/civil-labs/civil-os/internal/testutil/runfiles"
)

// The job and its RPCs (docs/archive/modeling-runs/spec.md, Testing). Every rule on the
// files is tested in internal/modelingruns; here each run is of a dataset that
// job-runner made.

const countRuns = `SELECT count(*) FROM real_property_assessment.modeling_runs`

// runRig is a datasetRig with a dataset, and the run RPCs.
type runRig struct {
	*datasetRig
	runKind *jobs.Kind
	runs    modelingv1connect.ModelingRunsJobServiceClient
	dataset string
}

func newRunRig(t *testing.T) *runRig {
	t.Helper()
	r := &runRig{datasetRig: newDatasetRig(t)}
	r.runKind, _ = r.registry(t).Kind(modelingRunKindName)
	mux := http.NewServeMux()
	mux.Handle(modelingv1connect.NewModelingRunsJobServiceHandler(
		&ModelingRunServer{db: r.db, store: r.store, kind: r.runKind, logger: discard}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r.runs = modelingv1connect.NewModelingRunsJobServiceClient(http.DefaultClient, srv.URL)
	r.dataset = r.makeDataset(t)
	return r
}

func (r *runRig) makeDataset(t *testing.T) string {
	t.Helper()
	m, err := r.kind.Run(context.Background(), &jobs.Job{ID: uuid.NewString(), Request: datasetRequest(), Attempt: 1, TraceID: datasetTrace, DB: r.db})
	if err != nil {
		t.Fatal(err)
	}
	return m.(*modelingv1.ModelingDataset).Id
}

func uploadFile(name string, size int, sum string) *modelingv1.ModelingRunUploadFile {
	n, _ := modelingruns.FileNameValue(name)
	return &modelingv1.ModelingRunUploadFile{Name: n, File: &storagev1.UploadRequestFields{
		SizeBytes: int64(size), ContentType: modelingruns.ContentType(name),
		Checksums: []*storagev1.Checksum{{Algorithm: storagev1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256, Value: sum}},
	}}
}

// targets asks for an upload URL for each file, by name.
func (r *runRig) targets(t *testing.T, files map[string][]byte) map[string]*storagev1.UploadTarget {
	t.Helper()
	m := &modelingv1.CreateModelingRunUploadUrlsRequest{}
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		m.Files = append(m.Files, uploadFile(name, len(files[name]), hex.EncodeToString(sum[:])))
	}
	req := connect.NewRequest(m)
	req.Header().Set("traceparent", "00-"+datasetTrace+"-00f067aa0ba902b7-01")
	res, err := r.runs.CreateModelingRunUploadUrls(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Uploads) != len(names) {
		t.Fatalf("%d uploads for %d files", len(res.Msg.Uploads), len(names))
	}
	out := map[string]*storagev1.UploadTarget{}
	for i, u := range res.Msg.Uploads {
		if got := modelingruns.FileName(u.Name); got != names[i] {
			t.Fatalf("upload %d is %s, want %s: the order asked", i, got, names[i])
		}
		out[names[i]] = u.Target
	}
	return out
}

// put sends data to an upload's URL, as a client does, and returns the status.
func put(t *testing.T, target *storagev1.UploadTarget, data []byte) int {
	t.Helper()
	signed := target.GetSingle()
	req, err := http.NewRequest(signed.GetMethod(), signed.GetUrl(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range signed.GetRequiredHeaders() {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// upload uploads every file, and returns the upload IDs by file name.
func (r *runRig) upload(t *testing.T, files map[string][]byte) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for name, target := range r.targets(t, files) {
		if code := put(t, target, files[name]); code != http.StatusOK {
			t.Fatalf("uploading %s: HTTP %d", name, code)
		}
		ids[name] = target.UploadId
	}
	return ids
}

func values(ids map[string]string) []string { return slices.Collect(maps.Values(ids)) }

// attempt runs one attempt of an operation for the uploads.
func (r *runRig) attempt(db *pgxpool.Pool, operation string, uploads []string) (*modelingv1.ModelingRun, error) {
	m, err := r.runKind.Run(context.Background(), &jobs.Job{ID: operation, Attempt: 1, TraceID: datasetTrace, DB: db,
		Request: &modelingv1.CreateModelingRunRequest{UploadIds: uploads}})
	if err != nil {
		return nil, err
	}
	return m.(*modelingv1.ModelingRun), nil
}

// record uploads a run and runs its job.
func (r *runRig) record(t *testing.T, run *runfiles.Run) (*modelingv1.ModelingRun, error) {
	t.Helper()
	return r.attempt(r.db, uuid.NewString(), values(r.upload(t, run.Files(t))))
}

func (r *runRig) mustRecord(t *testing.T, run *runfiles.Run) *modelingv1.ModelingRun {
	t.Helper()
	m, err := r.record(t, run)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(violations(err), "\n"))
	}
	return m
}

// violations are the problems an error's BadRequest lists, each as
// "field: description".
func violations(err error) []string {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return nil
	}
	var out []string
	for _, d := range ce.Details() {
		v, err := d.Value()
		if err != nil {
			continue
		}
		if br, ok := v.(*errdetails.BadRequest); ok {
			for _, f := range br.FieldViolations {
				out = append(out, f.Field+": "+f.Description)
			}
		}
	}
	return out
}

func (r *runRig) start(t *testing.T, uploads []string) string {
	t.Helper()
	req := connect.NewRequest(&modelingv1.CreateModelingRunRequest{UploadIds: uploads})
	req.Header().Set("traceparent", "00-"+datasetTrace+"-00f067aa0ba902b7-01")
	res, err := r.runs.CreateModelingRun(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	op := res.Msg.GetOperation()
	if op.GetKind() != modelingRunKindName || op.GetDone() {
		t.Fatalf("created operation: %+v", op)
	}
	return op.GetId()
}

// pending are the bucket's uploads that haven't been recorded or deleted.
func (r *runRig) pending(t *testing.T) []string {
	t.Helper()
	return slices.DeleteFunc(r.objects(t), func(key string) bool { return !strings.HasPrefix(key, "pending/") })
}

func ratioIs(got *float64, want float64) bool {
	return got != nil && *got > want-1e-9 && *got < want+1e-9
}

// A run with every file goes from upload to a succeeded operation.
func TestModelingRunJob(t *testing.T) {
	r := newRunRig(t)
	r.startRunner(t)
	files := runfiles.Property(r.dataset).Files(t)
	uploads := r.upload(t, files)
	op := r.wait(t, r.start(t, values(uploads)), finished)
	m, err := op.Mesh()
	if err != nil {
		t.Fatal(err)
	}
	if op.State != jobs.StateSucceeded {
		t.Fatalf("operation %s: %v", op.State, m.GetError())
	}
	var run modelingv1.ModelingRun
	if err := m.GetResponse().UnmarshalTo(&run); err != nil {
		t.Fatal(err)
	}

	d := run.GetValuationDate()
	if run.GetDatasetId() != r.dataset || run.GetValueKind() != modelingv1.ModelingRunValueKind_MODELING_RUN_VALUE_KIND_PROPERTY ||
		run.LandMethod != nil || run.RevisesId != nil || run.PropertyRunId != nil || run.GetNotes() != "First pass." ||
		d.GetYear() != 2025 || d.GetMonth() != 6 || d.GetDay() != 1 || run.GetFormatVersion() != "1.0" ||
		run.GetTool().GetName() != "Fixture tool" || run.GetTool().GetVersion() != "0.2.0" {
		t.Errorf("run doesn't match its manifest: %+v", &run)
	}
	if len(run.ModelGroups) != 2 {
		t.Fatalf("%d groups, want 2", len(run.ModelGroups))
	}
	houses, condos := run.ModelGroups[0], run.ModelGroups[1]
	if houses.GetKey() != "houses" || houses.GetName() != "Houses" || !slices.Equal(houses.GetModels(), []string{"gbm", "mra"}) ||
		houses.GetEnsemble() != modelingv1.ModelingEnsemble_MODELING_ENSEMBLE_MEDIAN ||
		houses.GetParcelCount() != runfiles.Parcels/2 || houses.GetNegativeValueCount() != 0 || houses.GetSaleCount() != runfiles.Sales-1 ||
		!ratioIs(houses.ParcelLargestGapRatio, runfiles.OffRatio) || houses.GetParcelRowsOffCount() != 1 ||
		!ratioIs(houses.SaleLargestGapRatio, 0) || houses.SaleRowsOffCount == nil || houses.GetSaleRowsOffCount() != 0 {
		t.Errorf("houses = %+v", houses)
	}
	if condos.GetKey() != "condos" || condos.Ensemble != nil || condos.GetParcelCount() != runfiles.Parcels/2 ||
		condos.GetNegativeValueCount() != runfiles.NegativeValues || condos.GetSaleCount() != 1 || condos.GetParcelRowsOffCount() != 0 {
		t.Errorf("condos = %+v", condos)
	}
	if want := int64(len(files) + 1); op.ProgressDone == nil || *op.ProgressDone != want || op.ProgressTotal == nil || *op.ProgressTotal != want {
		t.Errorf("progress %v of %v, want %d of %d", op.ProgressDone, op.ProgressTotal, want, want)
	}
	if got, err := modelingruns.Get(context.Background(), r.db, run.Id); err != nil || !proto.Equal(got, &run) {
		t.Errorf("read back %+v, %v; want the operation's response", got, err)
	}

	// Each file is at its permanent key, as it was uploaded.
	if len(run.Files) != len(files) {
		t.Errorf("%d files, want %d", len(run.Files), len(files))
	}
	wantRows := map[string]int64{"predictions": runfiles.Parcels, "sales": runfiles.Sales, "contributions_parcels": runfiles.Parcels,
		"contributions_sales": runfiles.Sales, "parcel_features": runfiles.Parcels, "sale_features": runfiles.Sales,
		"parcel_model_weights": runfiles.Parcels, "sale_model_weights": runfiles.Sales - 1}
	for _, f := range run.Files {
		name := modelingruns.FileName(f.Name)
		sum := sha256.Sum256(files[name])
		if f.SizeBytes != int64(len(files[name])) || f.GetChecksum().GetValue() != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: the catalog has %d bytes, %s", name, f.SizeBytes, f.GetChecksum().GetValue())
		}
		if want, ok := wantRows[name]; ok != (f.RowCount != nil) || f.GetRowCount() != want {
			t.Errorf("%s: row count %v, want %d", name, f.RowCount, want)
		}
		key := "real_property_assessment/modeling-runs/" + uploads[name] + "." + modelingruns.Extension(name)
		rd, err := r.store.Read(context.Background(), modelingruns.Purpose, key)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rd)
		rd.Close()
		if err != nil || !bytes.Equal(data, files[name]) {
			t.Errorf("%s: the stored file differs, or %v", name, err)
		}
	}
	if left := r.pending(t); len(left) != 0 {
		t.Errorf("pending uploads left: %v", left)
	}
	if n := r.count(t, `SELECT count(*) FROM (
			SELECT trace_id FROM real_property_assessment.modeling_runs
			UNION SELECT trace_id FROM real_property_assessment.modeling_run_files) x WHERE trace_id <> $1`, datasetTrace); n != 0 {
		t.Error("rows don't carry the request's trace ID")
	}

	// The uploads are spent.
	_, err = r.runs.CreateModelingRun(context.Background(), connect.NewRequest(&modelingv1.CreateModelingRunRequest{UploadIds: values(uploads)}))
	if connect.CodeOf(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), run.Id) {
		t.Errorf("registering them again: %v; want AlreadyExists naming the run", err)
	}
}

// What's accepted and refused, on a dataset the exporter made.
func TestModelingRunRules(t *testing.T) {
	r := newRunRig(t)
	other := r.makeDataset(t)
	property := r.mustRecord(t, runfiles.Required(r.dataset)).Id
	otherProperty := r.mustRecord(t, runfiles.Required(other)).Id
	land := r.mustRecord(t, runfiles.Land(r.dataset, "vacant_sales")).Id

	set := func(run *runfiles.Run, pairs ...any) *runfiles.Run {
		for i := 0; i < len(pairs); i += 2 {
			run.Manifest[pairs[i].(string)] = pairs[i+1]
		}
		return run
	}
	full := func() *runfiles.Run { return runfiles.Property(r.dataset) }
	landRun := func(method string, pairs ...any) *runfiles.Run {
		return set(runfiles.Land(r.dataset, method), pairs...)
	}
	ensemble := func(run *runfiles.Run, name string, description any) *runfiles.Run {
		run.Group(0)["ensemble"], run.Group(0)["ensemble_description"] = name, description
		return run
	}
	without := func(run *runfiles.Run, tables ...string) *runfiles.Run {
		for _, name := range tables {
			delete(run.Tables, name)
		}
		return run
	}
	row := func(run *runfiles.Run, table string, i int, column string, v any) *runfiles.Run {
		run.Tables[table].Rows[i][column] = v
		return run
	}

	for name, run := range map[string]*runfiles.Run{
		"every file":                    full(),
		"only the required files":       runfiles.Required(r.dataset),
		"other ensemble, no weights":    ensemble(without(full(), "parcel_model_weights", "sale_model_weights"), "other", "Stacked with a ridge model"),
		"unequal mean":                  row(row(ensemble(full(), "mean", nil), "parcel_model_weights", 0, "weight", 0.9), "parcel_model_weights", 1, "weight", 0.1),
		"land run with a property run":  landRun("vacant_sales", "property_run_id", property),
		"allocation with no sales":      runfiles.Allocation(r.dataset),
		"revises a run":                 set(full(), "revises_id", property),
		"revises a run of another data": set(full(), "revises_id", otherProperty),
	} {
		t.Run(name, func(t *testing.T) {
			got := r.mustRecord(t, run)
			if len(got.ModelGroups) != 2 || len(got.Files) != len(run.Tables)+2 {
				t.Errorf("%d groups and %d files", len(got.ModelGroups), len(got.Files))
			}
			for field, pair := range map[string][2]any{
				"revises_id":      {run.Manifest["revises_id"], got.RevisesId},
				"property_run_id": {run.Manifest["property_run_id"], got.PropertyRunId},
			} {
				stored := pair[1].(*string)
				if want, ok := pair[0].(string); ok != (stored != nil) || ok && *stored != want {
					t.Errorf("%s = %v, want %v", field, stored, pair[0])
				}
			}
		})
	}

	recorded := r.count(t, countRuns)
	mismatched := runfiles.Allocation(r.dataset)
	mismatched.Tables["allocations"].Rows[1]["allocation_area"] = "Elsewhere"
	for name, tc := range map[string]struct {
		run *runfiles.Run
		// want starts each problem.
		want []string
	}{
		"no such dataset": {runfiles.Required(tu.MissingID), []string{"manifest.dataset_id: is " + tu.MissingID}},
		"no such dataset or runs": {set(runfiles.Land(tu.MissingID, "vacant_sales"), "revises_id", tu.MissingID, "property_run_id", tu.MissingID),
			[]string{"manifest.dataset_id: ", "manifest.revises_id: ", "manifest.property_run_id: "}},
		"revises no run":                {set(full(), "revises_id", tu.MissingID), []string{"manifest.revises_id: is " + tu.MissingID}},
		"revises the other kind":        {set(full(), "revises_id", land), []string{"manifest.revises_id: is a land run"}},
		"property run is a land run":    {landRun("vacant_sales", "property_run_id", land), []string{"manifest.property_run_id: is a land run"}},
		"property run of other dataset": {landRun("vacant_sales", "property_run_id", otherProperty), []string{"manifest.property_run_id: is a run of dataset " + other}},
		"property run of other date": {landRun("vacant_sales", "property_run_id", property, "valuation_date", "2025-06-02"),
			[]string{"manifest.property_run_id: has the valuation date 2025-06-01"}},
		"a database problem and a file's": {row(set(runfiles.Required(r.dataset), "revises_id", tu.MissingID), "predictions", 0, "parcel_id", tu.MissingID),
			[]string{"manifest.revises_id: ", "predictions.parcel_id: isn't in the dataset"}},
		"no land method":             {landRun("vacant_sales", "land_method", nil), []string{"manifest.land_method: "}},
		"not a real date":            {set(full(), "valuation_date", "2026-02-30"), []string{"manifest.valuation_date: "}},
		"other ensemble unexplained": {ensemble(without(full(), "parcel_model_weights", "sale_model_weights"), "other", nil), []string{"manifest.model_groups[0].ensemble_description: "}},
		"other method unexplained":   {landRun("other"), []string{"manifest.land_method_description: "}},
		"allocation unexplained":     {set(runfiles.Allocation(r.dataset), "land_method_description", nil), []string{"manifest.land_method_description: "}},
		"vacant sales that aren't": {row(row(landRun("vacant_sales"), "sales", 0, "is_vacant", false), "sales", 0, "in_ratio_study", false),
			[]string{"sales.is_vacant: "}},
		"ratio study of a house": {row(row(landRun("residual"), "sales", 0, "is_vacant", false), "sales", 0, "adjusted_price", 20_000.0),
			[]string{"sales.in_ratio_study: "}},
		"residual with no price": {row(row(landRun("residual"), "sales", 0, "is_vacant", false), "sales", 0, "in_ratio_study", false),
			[]string{"sales.adjusted_price: "}},
		"allocations of other areas": {mismatched, []string{"allocations.allocation_area: ", "allocations.allocation_area: "}},
		"weights that aren't 1":      {row(full(), "parcel_model_weights", 0, "weight", 0.4), []string{"parcel_model_weights.weight: "}},
		"a sale with no weights": {func() *runfiles.Run {
			run := full()
			run.Tables["sale_model_weights"].Rows = run.Tables["sale_model_weights"].Rows[1:]
			return run
		}(), []string{"sale_model_weights.sale_id: "}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.record(t, tc.run)
			got := violations(err)
			ok := connect.CodeOf(err) == connect.CodeInvalidArgument && len(got) == len(tc.want)
			for i := 0; ok && i < len(got); i++ {
				ok = strings.HasPrefix(got[i], tc.want[i])
			}
			if !ok {
				t.Errorf("%v\nproblems:\n  %s\nwant:\n  %s", err, strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
	if n := r.count(t, countRuns); n != recorded {
		t.Errorf("%d runs recorded from refused uploads", n-recorded)
	}
}

// A parcel's retirement before the legal date counts, and its voiding after the
// dataset was made doesn't.
func TestModelingRunParcelsChange(t *testing.T) {
	r := newRunRig(t)
	r.exec(t, `UPDATE core.parcels SET is_voided = true, voided_at = now() WHERE public_id = $1::uuid`, tu.ParcelID(1))
	r.mustRecord(t, runfiles.Required(r.dataset))

	// Parcel 2 was sold in 2022, and is in the dataset only for that sale.
	r.exec(t, `UPDATE core.parcel_attributes SET legal_valid_range = tstzrange(lower(legal_valid_range), '2024-01-01Z')
		WHERE parcel_id = (SELECT parcel_id FROM core.parcels WHERE public_id = $1::uuid)`, tu.ParcelID(2))
	drop := func(run *runfiles.Run, n ...int) *runfiles.Run {
		p := run.Tables["predictions"]
		p.Rows = slices.DeleteFunc(p.Rows, func(row map[string]any) bool {
			return slices.ContainsFunc(n, func(n int) bool { return row["parcel_id"] == tu.ParcelID(n) })
		})
		return run
	}
	later := r.makeDataset(t)
	_, err := r.record(t, drop(runfiles.Required(later), 1))
	if got := violations(err); len(got) != 1 || !strings.HasPrefix(got[0], "predictions.parcel_id: isn't in effect") ||
		!strings.Contains(got[0], tu.ParcelID(2)) {
		t.Errorf("valuing a retired parcel: %v, %q", err, got)
	}
	r.mustRecord(t, drop(runfiles.Required(later), 1, 2)) // with parcel 2's sale
}

// A run with several problems fails at once, with all of them, and leaves no
// run and nothing to download.
func TestModelingRunProblems(t *testing.T) {
	r := newRunRig(t)
	r.startRunner(t)
	run := runfiles.Property(r.dataset)
	run.Settings = `[]`
	run.Tables["predictions"].Rows[3]["value"] = nil
	run.Tables["sales"].Rows[0]["sale_id"] = "SALE-1"
	op := r.wait(t, r.start(t, values(r.upload(t, run.Files(t)))), finished)

	if op.State != jobs.StateFailed || op.Attempt != 1 || connect.Code(op.Error.GetCode()) != connect.CodeInvalidArgument {
		t.Fatalf("operation %s at attempt %d: %v; want failed at once", op.State, op.Attempt, op.Error)
	}
	var list errdetails.BadRequest
	if len(op.Error.Details) != 1 || op.Error.Details[0].UnmarshalTo(&list) != nil {
		t.Fatalf("error details: %v", op.Error.Details)
	}
	var fields []string
	for _, f := range list.FieldViolations {
		fields = append(fields, f.Field)
	}
	for _, want := range []string{"settings", "predictions.value", "sales.sale_id"} {
		if !slices.Contains(fields, want) {
			t.Errorf("no problem with %s in %v", want, fields)
		}
	}
	if n := r.count(t, countRuns); n != 0 {
		t.Errorf("%d runs, want none", n)
	}
	if n := r.count(t, `SELECT count(*) FROM real_property_assessment.modeling_run_files WHERE status <> 'pending'`); n != 0 {
		t.Errorf("%d files recorded, so they could be downloaded", n)
	}
}

// Uploads that aren't what was declared, or never came, are refused by name.
func TestModelingRunUploadsChecked(t *testing.T) {
	r := newRunRig(t)
	files := runfiles.Required(r.dataset).Files(t)
	for name, tc := range map[string]struct {
		// key is where the object goes, and data what's there; nil is nothing.
		data []byte
		want string
	}{
		"other bytes":  {bytes.Repeat([]byte{'x'}, len(files["sales"])), "checksum"},
		"another size": {[]byte("short"), "declared"},
		"no upload":    {nil, "not found in the store"},
	} {
		t.Run(name, func(t *testing.T) {
			uploads := r.upload(t, files)
			// The signed URL takes only the declared bytes, so this goes around it.
			key := aws.String("pending/real_property_assessment/modeling-runs/" + uploads["sales"])
			client := r.weed.Client()
			if _, err := client.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: &r.bucket, Key: key}); err != nil {
				t.Fatal(err)
			}
			if tc.data != nil {
				if _, err := client.PutObject(context.Background(), &s3.PutObjectInput{Bucket: &r.bucket, Key: key, Body: bytes.NewReader(tc.data)}); err != nil {
					t.Fatal(err)
				}
			}
			_, err := r.attempt(r.db, uuid.NewString(), values(uploads))
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "sales: ") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%v; want FailedPrecondition naming sales, with %q", err, tc.want)
			}
		})
	}
	target := r.targets(t, files)["sales"]
	if code := put(t, target, bytes.Repeat([]byte{'x'}, len(files["sales"]))); code < 400 {
		t.Errorf("the signed URL took other bytes: HTTP %d", code)
	}
	if n := r.count(t, countRuns); n != 0 {
		t.Errorf("%d runs, want none", n)
	}
}

// An attempt that stops at any step leaves no run or the whole run, and the
// next one finishes it.
func TestModelingRunStopped(t *testing.T) {
	r := newRunRig(t)
	files := runfiles.Required(r.dataset).Files(t)
	refuse := func(table, when string) (allow func()) {
		r.exec(t, `CREATE OR REPLACE FUNCTION public.refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused'; END $$`)
		r.exec(t, `CREATE TRIGGER refuse BEFORE INSERT OR UPDATE ON real_property_assessment.`+table+`
			FOR EACH ROW WHEN (`+when+`) EXECUTE FUNCTION public.refuse()`)
		return func() { r.exec(t, `DROP TRIGGER refuse ON real_property_assessment.`+table) }
	}

	t.Run("while copying", func(t *testing.T) {
		uploads := r.upload(t, files)
		for _, name := range []string{"manifest", "sales"} { // copied by the attempt that stopped
			if _, err := r.store.VerifyAndCopy(context.Background(), r.db, modelingruns.Purpose, uuid.MustParse(uploads[name]), "", modelingruns.Extension(name)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.attempt(r.db, uuid.NewString(), values(uploads)); err != nil {
			t.Error(err)
		}
	})
	for step, trigger := range map[string][2]string{
		"before recording": {"modeling_runs", "true"},
		"on its groups":    {"modeling_run_model_groups", "NEW.position = 1"},
		"on its files":     {"modeling_run_files", "NEW.status = 'recorded' AND NEW.name = 'settings'"},
	} {
		t.Run(step, func(t *testing.T) {
			before := r.count(t, countRuns)
			uploads, operation := r.upload(t, files), uuid.NewString()
			allow := refuse(trigger[0], trigger[1])
			_, err := r.attempt(r.db, operation, values(uploads))
			allow()
			if err == nil || !strings.Contains(err.Error(), "refused") {
				t.Fatalf("err = %v; want the trigger's", err)
			}
			if n := r.count(t, countRuns); n != before {
				t.Errorf("%d runs from a stopped attempt", n-before)
			}
			if n := r.count(t, `SELECT count(*) FROM real_property_assessment.modeling_run_files
				WHERE public_id = ANY($1::text[]::uuid[]) AND (status <> 'pending' OR modeling_run_id IS NOT NULL)`, values(uploads)); n != 0 {
				t.Errorf("%d files marked by a stopped attempt", n)
			}
			if _, err := r.attempt(r.db, operation, values(uploads)); err != nil {
				t.Errorf("the next attempt: %v", err)
			}
			if n := r.count(t, countRuns); n != before+1 {
				t.Errorf("%d runs, want 1", n-before)
			}
		})
	}
	t.Run("after recording", func(t *testing.T) {
		before := r.count(t, countRuns)
		targets := r.targets(t, files)
		var uploads []string
		send := func() {
			for name, target := range targets {
				if code := put(t, target, files[name]); code != http.StatusOK {
					t.Fatalf("uploading %s: HTTP %d", name, code)
				}
			}
		}
		for _, target := range targets {
			uploads = append(uploads, target.UploadId)
		}
		send()
		operation := uuid.NewString()
		first, err := r.attempt(r.db, operation, uploads)
		if err != nil {
			t.Fatal(err)
		}
		send() // as if it stopped before deleting the pending ones
		again, err := r.attempt(r.db, operation, uploads)
		if err != nil || !proto.Equal(again, first) {
			t.Errorf("the next attempt returned %+v, %v; want the first's run", again, err)
		}
		if n := r.count(t, countRuns); n != before+1 {
			t.Errorf("%d runs, want 1", n-before)
		}
		for _, id := range uploads {
			if slices.Contains(r.pending(t), "pending/real_property_assessment/modeling-runs/"+id) {
				t.Errorf("upload %s is still pending", id)
			}
		}
	})
}

// Operations for the same uploads make one run, whenever they overlap. Ones for
// uploads that are partly another run's fail.
func TestModelingRunSameUploads(t *testing.T) {
	r := newRunRig(t)
	files := runfiles.Required(r.dataset).Files(t)
	const rounds, operations = 8, 4
	for range rounds {
		before := r.count(t, countRuns)
		uploads := r.upload(t, files)
		var got [operations]*modelingv1.ModelingRun
		var errs [operations]error
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				time.Sleep(time.Duration(i) * 5 * time.Millisecond) // so they meet at different steps
				ids := values(uploads)                              // in another order each
				got[i], errs[i] = r.attempt(r.db, uuid.NewString(), ids)
			})
		}
		wg.Wait()
		for i := range got {
			if errs[i] != nil || !proto.Equal(got[i], got[0]) {
				t.Errorf("operation %d returned %v, %v; want the same run as the first", i, got[i], errs[i])
			}
		}
		if n := r.count(t, countRuns); n != before+1 {
			t.Fatalf("%d runs, want 1", n-before)
		}
	}

	first := r.upload(t, files)
	run, err := r.attempt(r.db, uuid.NewString(), values(first))
	if err != nil {
		t.Fatal(err)
	}
	second := r.upload(t, files)
	extra := maps.Clone(first)
	extra["contributions_sales"] = r.upload(t, runfiles.Property(r.dataset).Files(t))["contributions_sales"]
	second["sales"] = first["sales"]
	for name, uploads := range map[string]map[string]string{"one in common": second, "one more": extra} {
		_, err := r.attempt(r.db, uuid.NewString(), values(uploads))
		if connect.CodeOf(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), run.Id) {
			t.Errorf("%s: %v; want AlreadyExists naming run %s", name, err, run.Id)
		}
	}
	// Fewer than the run has: the uploads are all of one run, but not all of it.
	whole := r.upload(t, runfiles.Property(r.dataset).Files(t))
	if run, err = r.attempt(r.db, uuid.NewString(), values(whole)); err != nil {
		t.Fatal(err)
	}
	maps.DeleteFunc(whole, func(name, _ string) bool { return files[name] == nil })
	if _, err := r.attempt(r.db, uuid.NewString(), values(whole)); connect.CodeOf(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), run.Id) {
		t.Errorf("some of a run's uploads: %v; want AlreadyExists naming run %s", err, run.Id)
	}
}

// An operation that finds an upload gone, because another one recorded it and
// deleted it meanwhile, returns that one's run.
func TestModelingRunUploadGoneMeanwhile(t *testing.T) {
	r := newRunRig(t)
	files := runfiles.Required(r.dataset).Files(t)
	store, err := url.Parse(r.weed.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	uploads := values(r.upload(t, files))
	var once sync.Once
	var first *modelingv1.ModelingRun
	var firstErr error
	// The other operation runs when this one asks to read its first upload. The
	// Host header is kept, since the request's signature covers it.
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(store)
		p.Out.Host = p.In.Host
		if p.In.Method == http.MethodGet && strings.Contains(p.In.URL.Path, "/pending/") {
			once.Do(func() { first, firstErr = r.attempt(r.db, uuid.NewString(), uploads) })
		}
	}}
	srv := httptest.NewServer(proxy)
	defer srv.Close()
	weed := r.weed
	weed.Endpoint = srv.URL
	slow := openRigStore(t, weed.BucketURL(r.bucket))
	kind := modelingRunKind(slow)

	got, err := kind.Run(context.Background(), &jobs.Job{ID: uuid.NewString(), Attempt: 1, TraceID: datasetTrace, DB: r.db,
		Request: &modelingv1.CreateModelingRunRequest{UploadIds: uploads}})
	if firstErr != nil || first == nil {
		t.Fatalf("the other operation: %v, %v", first, firstErr)
	}
	if err != nil || !proto.Equal(got, first) {
		t.Errorf("returned %v, %v; want the other operation's run", got, err)
	}
	if n := r.count(t, countRuns); n != 1 {
		t.Errorf("%d runs, want 1", n)
	}
}

// The grants docs/architecture.md lists for job-runner's role (Modeling runs)
// are all the job and its RPCs need.
func TestModelingRunGrants(t *testing.T) {
	r := newRunRig(t)
	const schema = `real_property_assessment.`
	limited := r.withGrants(t,
		`USAGE ON SCHEMA real_property_assessment`,
		`SELECT ON `+schema+`modeling_datasets, `+schema+`modeling_dataset_files`,
		`SELECT, INSERT ON `+schema+`modeling_runs, `+schema+`modeling_run_model_groups, `+schema+`modeling_run_files`,
		`USAGE ON SEQUENCE `+schema+`modeling_runs_modeling_run_id_seq, `+
			schema+`modeling_run_model_groups_modeling_run_model_group_id_seq, `+
			schema+`modeling_run_files_modeling_run_file_id_seq`,
		`UPDATE ON `+schema+`modeling_run_files`,
	)
	mux := http.NewServeMux()
	mux.Handle(modelingv1connect.NewModelingRunsJobServiceHandler(
		&ModelingRunServer{db: limited, store: r.store, kind: r.runKind, logger: discard}))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	r.runs = modelingv1connect.NewModelingRunsJobServiceClient(http.DefaultClient, srv.URL)

	first := values(r.upload(t, runfiles.Property(r.dataset).Files(t)))
	r.start(t, first)
	run, err := r.attempt(limited, uuid.NewString(), first)
	if err != nil {
		t.Fatalf("running: %v", err)
	}
	land := runfiles.Land(r.dataset, "vacant_sales")
	land.Manifest["property_run_id"] = run.Id
	if _, err := r.attempt(limited, uuid.NewString(), values(r.upload(t, land.Files(t)))); err != nil {
		t.Errorf("a run that names another: %v", err)
	}
	if again, err := r.attempt(limited, uuid.NewString(), first); err != nil || again.GetId() != run.Id {
		t.Errorf("the same uploads again: %v, %v", again, err)
	}
}

func TestCreateModelingRunRefuses(t *testing.T) {
	r := newRunRig(t)
	files := runfiles.Required(r.dataset).Files(t)
	a, b := r.upload(t, files), r.targets(t, files)
	all := values(a)
	for name, tc := range map[string]struct {
		ids  []string
		code connect.Code
		want string
	}{
		"none":                  {nil, connect.CodeInvalidArgument, "manifest, settings, predictions, sales"},
		"not a UUID":            {append(slices.Clone(all), "nope"), connect.CodeInvalidArgument, "nope"},
		"one twice":             {append(slices.Clone(all), strings.ToUpper(all[0])), connect.CodeInvalidArgument, all[0]},
		"unknown":               {append(slices.Clone(all), tu.MissingID), connect.CodeNotFound, tu.MissingID},
		"two of a file":         {append(slices.Clone(all), b["sales"].UploadId), connect.CodeInvalidArgument, "both the file sales"},
		"required file missing": {[]string{a["manifest"], a["sales"], a["predictions"]}, connect.CodeInvalidArgument, "settings"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.runs.CreateModelingRun(context.Background(), connect.NewRequest(&modelingv1.CreateModelingRunRequest{UploadIds: tc.ids}))
			if connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v; want %v with %q", err, tc.code, tc.want)
			}
		})
	}
	if n := r.count(t, `SELECT count(*) FROM jobs.operations WHERE kind = $1`, modelingRunKindName); n != 0 {
		t.Errorf("%d operations queued for refused requests", n)
	}

	// One bad file in a request leaves no uploads behind.
	before := r.count(t, `SELECT count(*) FROM real_property_assessment.modeling_run_files`)
	sum := strings.Repeat("0", 64)
	bad := uploadFile("sales", 10, sum)
	bad.File.Checksums = nil
	_, err := r.runs.CreateModelingRunUploadUrls(context.Background(), connect.NewRequest(&modelingv1.CreateModelingRunUploadUrlsRequest{
		Files: []*modelingv1.ModelingRunUploadFile{uploadFile("manifest", 10, sum), bad}}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "sales: ") {
		t.Errorf("no checksum: %v; want InvalidArgument naming the file", err)
	}
	if n := r.count(t, `SELECT count(*) FROM real_property_assessment.modeling_run_files`); n != before {
		t.Errorf("%d uploads left by a refused request", n-before)
	}
}

//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/envconfig"
	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1/modelingv1connect"
	"github.com/civil-labs/civil-os/internal/jobs"
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	"github.com/civil-labs/civil-os/internal/objectstore"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// The job and its starting RPC (docs/archive/modeling-datasets/spec.md, Testing). What
// the files hold is tested in internal/datasetexport.

const datasetTrace = "4bf92f3577b34da6a3ce929d0e0e4736"

// datasetRig is a fixture database in job-runner's query mode, a bucket, and
// the RPC.
type datasetRig struct {
	db     *pgxpool.Pool
	weed   tu.SeaweedFS
	bucket string
	store  *objectstore.Store
	kind   *jobs.Kind
	client modelingv1connect.ModelingDatasetsJobServiceClient
}

func newDatasetRig(t *testing.T) *datasetRig {
	t.Helper()
	tu.SetSeaweedFSCredentials(t)
	r := &datasetRig{weed: tu.StartSeaweedFS(t)}
	r.bucket = r.weed.NewBucket(t)
	cfg, err := pgxpool.ParseConfig(tu.FixtureDatabase(t).URL())
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	if r.db, err = pgxpool.NewWithConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.db.Close)
	r.store = openRigStore(t, r.weed.BucketURL(r.bucket))

	reg := r.registry(t)
	r.kind, _ = reg.Kind(modelingDatasetKindName)
	mux := http.NewServeMux()
	mux.Handle(modelingv1connect.NewModelingDatasetsJobServiceHandler(&ModelingDatasetServer{db: r.db, kind: r.kind, logger: discard}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r.client = modelingv1connect.NewModelingDatasetsJobServiceClient(http.DefaultClient, srv.URL)
	return r
}

// openRigStore opens job-runner's store, with every purpose in one bucket.
func openRigStore(t *testing.T, bucketURL string) *objectstore.Store {
	t.Helper()
	store, err := openStore(context.Background(), envconfig.FromMap(map[string]string{
		objectstore.SettingName(service, modelingdatasets.Purpose): bucketURL,
		objectstore.SettingName(service, modelingruns.Purpose):     bucketURL,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func (r *datasetRig) registry(t *testing.T) *jobs.Registry {
	t.Helper()
	reg := jobs.NewRegistry()
	for _, k := range []jobs.Kind{modelingDatasetKind(r.store), modelingRunKind(r.store)} {
		if err := reg.Register(k); err != nil {
			t.Fatal(err)
		}
	}
	return reg
}

// startRunner runs queued jobs until the test ends.
func (r *datasetRig) startRunner(t *testing.T) {
	t.Helper()
	timings := jobs.DefaultTimings()
	timings.Poll, timings.BackoffBase = 20*time.Millisecond, 500*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	runner := jobs.NewRunner(jobs.Config{DB: r.db, Registry: r.registry(t), ShutdownGrace: 10 * time.Second,
		Timings: timings, Logger: discard})
	go func() { defer close(done); runner.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (r *datasetRig) create(t *testing.T, req *modelingv1.CreateModelingDatasetRequest) string {
	t.Helper()
	creq := connect.NewRequest(req)
	creq.Header().Set("traceparent", "00-"+datasetTrace+"-00f067aa0ba902b7-01")
	res, err := r.client.CreateModelingDataset(context.Background(), creq)
	if err != nil {
		t.Fatal(err)
	}
	op := res.Msg.GetOperation()
	if op.GetKind() != modelingDatasetKindName || op.GetDone() {
		t.Fatalf("created operation: %+v", op)
	}
	return op.GetId()
}

// wait polls the operation until it satisfies ok.
func (r *datasetRig) wait(t *testing.T, id string, ok func(*jobs.Operation) bool) *jobs.Operation {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		op, err := jobs.Get(context.Background(), r.db, id)
		if err != nil {
			t.Fatal(err)
		}
		if ok(op) {
			return op
		}
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for the operation: %+v", op)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func finished(op *jobs.Operation) bool { return op.State.Final() }

// dataset is a succeeded operation's response.
func dataset(t *testing.T, op *jobs.Operation) *modelingv1.ModelingDataset {
	t.Helper()
	m, err := op.Mesh()
	if err != nil {
		t.Fatal(err)
	}
	if op.State != jobs.StateSucceeded {
		t.Fatalf("operation %s: %v", op.State, m.GetError())
	}
	var d modelingv1.ModelingDataset
	if err := m.GetResponse().UnmarshalTo(&d); err != nil {
		t.Fatal(err)
	}
	return &d
}

// objects returns the bucket's keys, sorted.
func (r *datasetRig) objects(t *testing.T) []string {
	t.Helper()
	out, err := r.weed.Client().ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String(r.bucket)})
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToBool(out.IsTruncated) {
		t.Fatal("more than one page of objects")
	}
	var keys []string
	for _, o := range out.Contents {
		keys = append(keys, aws.ToString(o.Key))
	}
	slices.Sort(keys)
	return keys
}

// files reads every file the catalog lists for the dataset, by name.
func (r *datasetRig) files(t *testing.T, id string) map[string][]byte {
	t.Helper()
	rows, err := r.db.Query(context.Background(), `SELECT f.name, f.object_key
		FROM real_property_assessment.modeling_dataset_files f
		JOIN real_property_assessment.modeling_datasets d USING (modeling_dataset_id) WHERE d.public_id = $1::uuid`, id)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	var name, key string
	if _, err := pgx.ForEachRow(rows, []any{&name, &key}, func() error { keys[name] = key; return nil }); err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for name, key := range keys {
		rd, err := r.store.Read(context.Background(), modelingdatasets.Purpose, key)
		if err != nil {
			t.Fatal(err)
		}
		out[name], err = io.ReadAll(rd)
		rd.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func (r *datasetRig) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := r.db.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (r *datasetRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := r.db.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}

const countDatasets = `SELECT count(*) FROM real_property_assessment.modeling_datasets`

func datasetRequest() *modelingv1.CreateModelingDatasetRequest {
	return &modelingv1.CreateModelingDatasetRequest{
		LegalAsOf:  timestamppb.New(time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)),
		SalesSince: timestamppb.New(time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
}

func TestModelingDatasetJob(t *testing.T) {
	r := newDatasetRig(t)
	r.startRunner(t)
	code := tu.FixtureID(tu.TransferCodePrefix, 1)
	valuation := tu.FixtureID(tu.ValuationPrefix, 1)
	req := datasetRequest()
	req.TransferCodeIds = []string{code, code}
	req.ValuationId = &valuation

	id := r.create(t, req)
	op := r.wait(t, id, finished)
	d := dataset(t, op)

	if !proto.Equal(d.LegalAsOf, req.LegalAsOf) || !proto.Equal(d.SalesSince, req.SalesSince) ||
		!slices.Equal(d.TransferCodeIds, []string{code}) || d.GetValuationId() != valuation || d.SchemaVersion != "1.0" {
		t.Errorf("dataset doesn't match its request: %+v", d)
	}
	if d.ReadAt.AsTime().After(d.CreateTime.AsTime()) {
		t.Errorf("read at %v, after it was recorded at %v", d.ReadAt.AsTime(), d.CreateTime.AsTime())
	}
	if len(d.Files) != 22 { // every file, since it names a valuation
		t.Errorf("%d files, want 22", len(d.Files))
	}
	if op.ProgressDone == nil || *op.ProgressDone != 22 || op.ProgressTotal == nil || *op.ProgressTotal != 22 {
		t.Errorf("progress %v of %v, want 22 of 22", op.ProgressDone, op.ProgressTotal)
	}
	got, err := modelingdatasets.Get(context.Background(), r.db, d.Id)
	if err != nil || !proto.Equal(got, d) {
		t.Errorf("read back %+v, %v; want the operation's response", got, err)
	}
	if n := r.count(t, `SELECT count(*) FROM (
			SELECT trace_id FROM real_property_assessment.modeling_datasets
			UNION SELECT trace_id FROM real_property_assessment.modeling_dataset_files) x WHERE trace_id <> $1`, datasetTrace); n != 0 {
		t.Error("rows don't carry the request's trace ID")
	}

	// The stored files are the ones the catalog and manifest describe.
	files := r.files(t, d.Id)
	var manifest struct {
		DatasetID string `json:"dataset_id"`
		Files     []struct {
			Name     string `json:"name"`
			RowCount int64  `json:"row_count"`
			SHA256   string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(files["manifest"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.DatasetID != d.Id || len(manifest.Files) != 21 {
		t.Errorf("manifest of dataset %s with %d files", manifest.DatasetID, len(manifest.Files))
	}
	for _, f := range d.Files {
		name := modelingdatasets.FileName(f.Name)
		sum := sha256.Sum256(files[name])
		if f.SizeBytes != int64(len(files[name])) || f.GetChecksum().GetValue() != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: the catalog has %d bytes, %s", name, f.SizeBytes, f.GetChecksum().GetValue())
		}
		if name == "manifest" {
			if f.RowCount != nil {
				t.Errorf("the manifest has a row count, %d", *f.RowCount)
			}
			continue
		}
		i := slices.IndexFunc(manifest.Files, func(m struct {
			Name     string `json:"name"`
			RowCount int64  `json:"row_count"`
			SHA256   string `json:"sha256"`
		}) bool {
			return m.Name == name
		})
		if i < 0 || f.RowCount == nil || manifest.Files[i].RowCount != *f.RowCount || manifest.Files[i].SHA256 != f.GetChecksum().GetValue() {
			t.Errorf("%s: the manifest and catalog disagree", name)
		}
	}
	for _, key := range r.objects(t) {
		if !strings.HasPrefix(key, "real_property_assessment/datasets/"+d.Id+"/") {
			t.Errorf("object at %s", key)
		}
	}
}

// A dataset's files don't change when a parcel is corrected afterwards, and a
// later dataset has the correction.
func TestModelingDatasetIsImmutable(t *testing.T) {
	r := newDatasetRig(t)
	r.startRunner(t)
	first := dataset(t, r.wait(t, r.create(t, datasetRequest()), finished))
	before := r.files(t, first.Id)

	r.exec(t, `UPDATE core.parcel_attributes a SET land_area_sq_m = land_area_sq_m + 1
		FROM core.parcels p WHERE p.parcel_id = a.parcel_id AND p.public_id = $1::uuid`, tu.ParcelID(5))

	second := dataset(t, r.wait(t, r.create(t, datasetRequest()), finished))
	after := r.files(t, first.Id)
	if len(before) != 20 || len(after) != len(before) { // no valuation, so no prior values
		t.Fatalf("%d files, then %d; want 20", len(before), len(after))
	}
	for name, data := range before {
		if !bytes.Equal(data, after[name]) {
			t.Errorf("%s changed", name)
		}
	}
	if got, err := modelingdatasets.Get(context.Background(), r.db, first.Id); err != nil || !proto.Equal(got, first) {
		t.Errorf("the first dataset now reads %+v, %v", got, err)
	}
	if bytes.Equal(before["parcels"], r.files(t, second.Id)["parcels"]) {
		t.Error("the second dataset doesn't have the correction")
	}
}

// An attempt that fails before recording leaves no dataset, and the retry
// records one with files of its own.
func TestModelingDatasetRetry(t *testing.T) {
	r := newDatasetRig(t)
	r.exec(t, `CREATE FUNCTION public.refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused'; END $$`)
	r.exec(t, `CREATE TRIGGER refuse BEFORE INSERT ON real_property_assessment.modeling_dataset_files
		FOR EACH ROW WHEN (NEW.name = 'manifest') EXECUTE FUNCTION public.refuse()`)
	r.startRunner(t)

	id := r.create(t, datasetRequest())
	r.wait(t, id, func(op *jobs.Operation) bool { return op.Attempt == 1 && op.State == jobs.StateQueued })
	if n := r.count(t, countDatasets); n != 0 {
		t.Errorf("%d datasets after a failed attempt, want none", n)
	}
	orphans := r.objects(t)
	r.exec(t, `DROP TRIGGER refuse ON real_property_assessment.modeling_dataset_files`)

	op := r.wait(t, id, finished)
	d := dataset(t, op)
	if op.Attempt < 2 {
		t.Errorf("succeeded at attempt %d", op.Attempt)
	}
	if n := r.count(t, countDatasets); n != 1 {
		t.Errorf("%d datasets, want 1", n)
	}
	if len(orphans) != 20 {
		t.Errorf("the failed attempt stored %d files, want 20", len(orphans))
	}
	for _, key := range orphans {
		if strings.Contains(key, d.Id) {
			t.Errorf("the retry reused %s", key)
		}
	}
	if got := r.files(t, d.Id); len(got) != 20 {
		t.Errorf("%d files read back, want 20", len(got))
	}
}

// An attempt that runs after the dataset was recorded returns that dataset,
// whether it starts later or overlapped.
func TestModelingDatasetOnePerOperation(t *testing.T) {
	r := newDatasetRig(t)
	run := func(id string) (*modelingv1.ModelingDataset, error) {
		m, err := r.kind.Run(context.Background(), &jobs.Job{ID: id, Request: datasetRequest(), Attempt: 1, TraceID: datasetTrace, DB: r.db})
		if err != nil {
			return nil, err
		}
		return m.(*modelingv1.ModelingDataset), nil
	}

	id := uuid.NewString()
	first, err := run(id)
	if err != nil {
		t.Fatal(err)
	}
	stored := r.objects(t)
	again, err := run(id)
	if err != nil || !proto.Equal(again, first) {
		t.Errorf("a later attempt returned %+v, %v; want the first's dataset", again, err)
	}
	if got := r.objects(t); !slices.Equal(got, stored) {
		t.Errorf("a later attempt stored %d more files", len(got)-len(stored))
	}

	id = uuid.NewString()
	var got [2]*modelingv1.ModelingDataset
	var errs [2]error
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() { got[i], errs[i] = run(id) })
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || !proto.Equal(got[0], got[1]) {
		t.Fatalf("overlapping attempts returned %v, %v and %v, %v; want one dataset", got[0], errs[0], got[1], errs[1])
	}
	if n := len(r.objects(t)); n != 3*len(stored) {
		t.Errorf("%d files stored; want %d, or the attempts didn't overlap", n, 3*len(stored))
	}
	if n := r.count(t, countDatasets); n != 2 {
		t.Errorf("%d datasets, want 2", n)
	}
}

// A dataset that can't be written fails at once, saying why.
func TestModelingDatasetFailsForGood(t *testing.T) {
	r := newDatasetRig(t)
	r.exec(t, `UPDATE core.parcel_attributes SET properties = '{"lot": 1e400}'::jsonb`)
	r.startRunner(t)
	op := r.wait(t, r.create(t, datasetRequest()), finished)
	if op.State != jobs.StateFailed || op.Attempt != 1 ||
		connect.Code(op.Error.GetCode()) != connect.CodeFailedPrecondition || !strings.Contains(op.Error.GetMessage(), "lot") {
		t.Errorf("operation %s at attempt %d: %v; want failed at once, naming the key", op.State, op.Attempt, op.Error)
	}
	if n := r.count(t, countDatasets); n != 0 {
		t.Errorf("%d datasets, want none", n)
	}
}

func TestCreateModelingDatasetRefuses(t *testing.T) {
	r := newDatasetRig(t)
	missing := tu.MissingID
	for name, tc := range map[string]struct {
		change func(*modelingv1.CreateModelingDatasetRequest)
		code   connect.Code
		want   string
	}{
		"window backwards": {func(m *modelingv1.CreateModelingDatasetRequest) {
			m.SalesSince = timestamppb.New(m.LegalAsOf.AsTime().Add(time.Second))
		}, connect.CodeInvalidArgument, "sales_since"},
		"unknown code": {func(m *modelingv1.CreateModelingDatasetRequest) {
			m.TransferCodeIds = []string{tu.FixtureID(tu.TransferCodePrefix, 1), missing}
		}, connect.CodeInvalidArgument, "transfer_code_ids: no transfer code " + missing},
		"unknown valuation": {func(m *modelingv1.CreateModelingDatasetRequest) { m.ValuationId = &missing },
			connect.CodeNotFound, "valuation_id"},
	} {
		t.Run(name, func(t *testing.T) {
			req := datasetRequest()
			tc.change(req)
			_, err := r.client.CreateModelingDataset(context.Background(), connect.NewRequest(req))
			if connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v; want %v with %q", err, tc.code, tc.want)
			}
		})
	}
	if n := r.count(t, `SELECT count(*) FROM jobs.operations WHERE kind = $1`, modelingDatasetKindName); n != 0 {
		t.Errorf("%d operations queued for refused requests", n)
	}
}

// withGrants returns a pool whose role has these grants, and those every job
// needs.
func (r *datasetRig) withGrants(t *testing.T, grants ...string) *pgxpool.Pool {
	t.Helper()
	role := pgx.Identifier{"job_runner_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	r.exec(t, `CREATE ROLE `+role)
	t.Cleanup(func() { r.exec(t, `DROP OWNED BY `+role); r.exec(t, `DROP ROLE `+role) })
	r.exec(t, `REVOKE TEMPORARY ON DATABASE `+r.databaseName()+` FROM PUBLIC`)
	for _, grant := range append([]string{
		`USAGE ON SCHEMA jobs`,
		`SELECT, INSERT, UPDATE, DELETE ON jobs.operations`,
	}, grants...) {
		r.exec(t, `GRANT `+grant+` TO `+role)
	}
	cfg := r.db.Config()
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE `+role)
		return err
	}
	limited, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(limited.Close)
	return limited
}

func (r *datasetRig) databaseName() string {
	return pgx.Identifier{r.db.Config().ConnConfig.Database}.Sanitize()
}

// The grants docs/architecture.md lists for job-runner's role (Modeling
// datasets) are all the job and its RPC need.
func TestModelingDatasetGrants(t *testing.T) {
	r := newDatasetRig(t)
	limited := r.withGrants(t,
		`TEMPORARY ON DATABASE `+r.databaseName(),
		`USAGE ON SCHEMA core, geo, extensions, real_property_assessment`,
		`SELECT ON geo.parcel_geometry, core.parcels, core.parcel_attributes, core.parcel_neighborhoods,
			core.parcel_improvements, core.improvements, core.improvement_attributes, core.improvement_types,
			core.improvement_conditions, core.improvement_condition_attributes, core.improvement_qualities,
			core.improvement_quality_attributes, core.land_uses, core.land_use_types, core.neighborhoods,
			core.neighborhood_definitions, core.addresses, core.address_attributes, core.countries,
			core.administrative_areas, core.real_property_transfers, core.real_property_transfer_party_parcels,
			core.real_property_transfer_party_improvements, core.real_property_transfer_code_assignments,
			core.real_property_transfer_codes, core.real_property_transfer_code_types, core.valuations,
			core.parcel_valuations, core.improvement_valuations`,
		`SELECT, INSERT ON real_property_assessment.modeling_datasets, real_property_assessment.modeling_dataset_files`,
	)

	valuation := tu.FixtureID(tu.ValuationPrefix, 1)
	req := datasetRequest()
	req.TransferCodeIds, req.ValuationId = []string{tu.FixtureID(tu.TransferCodePrefix, 1)}, &valuation
	srv := &ModelingDatasetServer{db: limited, kind: r.kind, logger: discard}
	if _, err := srv.CreateModelingDataset(context.Background(), connect.NewRequest(req)); err != nil {
		t.Errorf("starting: %v", err)
	}
	if _, err := r.kind.Run(context.Background(), &jobs.Job{ID: uuid.NewString(), Request: req, Attempt: 1, TraceID: datasetTrace, DB: limited}); err != nil {
		t.Errorf("running: %v", err)
	}
}

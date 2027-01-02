package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/jobs"
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	"github.com/civil-labs/civil-os/internal/objectstore"
	"github.com/civil-labs/civil-os/internal/tracectx"
)

// modelingRunKindName is the full name of the kind that checks and records an
// uploaded modeling run (docs/archive/modeling-runs/spec.md, The job).
const modelingRunKindName = modelingruns.Module + ".modeling_run"

func modelingRunKind(store *objectstore.Store) jobs.Kind {
	return jobs.Kind{
		Module:      modelingruns.Module,
		Name:        "modeling_run",
		Request:     &modelingv1.CreateModelingRunRequest{},
		Response:    &modelingv1.ModelingRun{},
		MaxAttempts: 3,
		Timeout:     2 * time.Hour,
		Run: func(ctx context.Context, job *jobs.Job) (proto.Message, error) {
			r, err := (&modelingRunJob{job, store}).run(ctx)
			if err != nil {
				return nil, err // not r: a nil *ModelingRun isn't a nil proto.Message
			}
			return r, nil
		},
	}
}

// modelingRunJob is one attempt. It's safe to run twice, and beside another
// operation for the same uploads: an upload's copy has one key, and the
// transaction that records a run locks its uploads.
type modelingRunJob struct {
	*jobs.Job
	store *objectstore.Store
}

func (j *modelingRunJob) run(ctx context.Context) (*modelingv1.ModelingRun, error) {
	ids := j.Request.(*modelingv1.CreateModelingRunRequest).GetUploadIds()
	uploads, err := readRunUploads(ctx, j.DB, ids)
	if err != nil {
		return nil, err
	}
	// An earlier attempt, or another operation, may have recorded them.
	run, err := recordedRun(ctx, j.DB, uploads)
	if err != nil {
		return nil, err
	}
	if run == nil {
		if run, err = j.checkAndRecord(ctx, ids, uploads); err != nil {
			return nil, err
		}
	}
	for _, u := range uploads {
		if err := j.store.DeletePending(ctx, modelingruns.Purpose, u.id); err != nil {
			// The bucket's pending/ rule deletes it later.
			slog.Warn("deleting a recorded modeling run's pending upload", slog.String("operation_id", j.ID),
				slog.String("trace_id", j.TraceID), slog.Any("error", err))
		}
	}
	return run, nil
}

func (j *modelingRunJob) checkAndRecord(ctx context.Context, ids []string, uploads []runUpload) (*modelingv1.ModelingRun, error) {
	// One step for each file, and one to check them all.
	total := int64(len(uploads) + 1)
	keys := map[uuid.UUID]string{}
	files := modelingruns.Files{}
	for i, u := range uploads {
		key, err := j.store.VerifyAndCopy(ctx, j.DB, modelingruns.Purpose, u.id, "", modelingruns.Extension(u.name))
		if err != nil {
			// Another operation that records these uploads deletes the pending
			// ones, maybe while this one reads them.
			if run, err := j.recordedMeanwhile(ctx, ids); run != nil || connect.CodeOf(err) == connect.CodeAlreadyExists {
				return run, err
			}
			return nil, storageError(fmt.Errorf("%s: %w", u.name, err))
		}
		keys[u.id] = key
		if files[u.name], err = j.store.OpenAt(ctx, modelingruns.Purpose, key); err != nil {
			return nil, err
		}
		j.Progress(int64(i+1), total)
	}

	m, result, err := j.check(ctx, files)
	if err != nil {
		return nil, err
	}
	run, err := j.record(ctx, ids, keys, m, result)
	if err != nil {
		return nil, fmt.Errorf("record the run: %w", err)
	}
	j.Progress(total, total)
	return run, nil
}

func (j *modelingRunJob) recordedMeanwhile(ctx context.Context, ids []string) (*modelingv1.ModelingRun, error) {
	uploads, err := readRunUploads(ctx, j.DB, ids)
	if err != nil {
		return nil, err
	}
	return recordedRun(ctx, j.DB, uploads)
}

// check checks the files against the format, the dataset, and the other runs
// the manifest names. What's wrong with them is one InvalidArgument.
func (j *modelingRunJob) check(ctx context.Context, files modelingruns.Files) (*modelingruns.Manifest, *modelingruns.Result, error) {
	f := files[modelingruns.ManifestFile]
	// One byte over the limit is enough for ParseManifest to refuse it.
	data, err := io.ReadAll(io.NewSectionReader(f, 0, min(f.Size(), modelingruns.MaxManifestSize+1)))
	if err != nil {
		return nil, nil, fmt.Errorf("read the manifest: %w", err)
	}
	m, found := modelingruns.ParseManifest(data)
	if len(found) > 0 {
		return nil, nil, runProblems(found)
	}
	found, err = checkRunReferences(ctx, j.DB, m)
	if err != nil {
		return nil, nil, err
	}
	datasetFiles, err := j.openDatasetFiles(ctx, m.DatasetID)
	if err != nil {
		return nil, nil, err
	}
	if datasetFiles == nil {
		// Nothing else can be checked without the dataset.
		return nil, nil, runProblems(append([]modelingruns.Problem{{
			Field: "manifest.dataset_id", Message: fmt.Sprintf("is %s, and there's no such dataset", m.DatasetID),
		}}, found...))
	}
	d, err := modelingruns.OpenDataset(ctx, datasetFiles)
	if err != nil {
		return nil, nil, fmt.Errorf("open dataset %s: %w", m.DatasetID, err)
	}
	result, found, err := modelingruns.Check(ctx, m, files, d, found)
	if err != nil {
		return nil, nil, fmt.Errorf("check the files: %w", err)
	}
	if len(found) > 0 {
		return nil, nil, runProblems(found)
	}
	return m, result, nil
}

// checkRunReferences checks the other runs a manifest names.
func checkRunReferences(ctx context.Context, db modelingruns.Querier, m *modelingruns.Manifest) ([]modelingruns.Problem, error) {
	var found []modelingruns.Problem
	add := func(field, format string, args ...any) {
		found = append(found, modelingruns.Problem{Field: "manifest." + field, Message: fmt.Sprintf(format, args...)})
	}
	type reference struct {
		kind, dataset string
		valuation     time.Time
	}
	// A nil reference means there's no such run.
	get := func(id uuid.UUID) (*reference, error) {
		var r reference
		err := db.QueryRow(ctx, `SELECT r.value_kind, d.public_id::text, r.valuation_date
			FROM real_property_assessment.modeling_runs r
			JOIN real_property_assessment.modeling_datasets d USING (modeling_dataset_id)
			WHERE r.public_id = $1::uuid`, id.String()).Scan(&r.kind, &r.dataset, &r.valuation)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return &r, err
	}
	if m.RevisesID != nil {
		r, err := get(*m.RevisesID)
		switch {
		case err != nil:
			return nil, err
		case r == nil:
			add("revises_id", "is %s, and there's no such run", m.RevisesID)
		case r.kind != m.ValueKind:
			add("revises_id", "is a %s run, but this is a %s run", r.kind, m.ValueKind)
		}
	}
	if m.PropertyRunID != nil {
		r, err := get(*m.PropertyRunID)
		switch {
		case err != nil:
			return nil, err
		case r == nil:
			add("property_run_id", "is %s, and there's no such run", m.PropertyRunID)
		case r.kind != modelingruns.ValueKindProperty:
			add("property_run_id", "is a %s run; it must be a %s run", r.kind, modelingruns.ValueKindProperty)
		default:
			if r.dataset != m.DatasetID.String() {
				add("property_run_id", "is a run of dataset %s, not this run's", r.dataset)
			}
			if got, want := r.valuation.Format(time.DateOnly), m.ValuationDate.Format(time.DateOnly); got != want {
				add("property_run_id", "has the valuation date %s, not this run's %s", got, want)
			}
		}
	}
	return found, nil
}

// openDatasetFiles opens the dataset's files that a run is checked against. It
// returns nil when there's no such dataset.
func (j *modelingRunJob) openDatasetFiles(ctx context.Context, id uuid.UUID) (modelingruns.Files, error) {
	rows, err := j.DB.Query(ctx, `SELECT f.name, f.object_key
		FROM real_property_assessment.modeling_dataset_files f
		JOIN real_property_assessment.modeling_datasets d USING (modeling_dataset_id)
		WHERE d.public_id = $1::uuid AND f.name = ANY($2)`, id.String(), modelingruns.DatasetFiles())
	if err != nil {
		return nil, err
	}
	keys := map[string]string{}
	var name, key string
	if _, err := pgx.ForEachRow(rows, []any{&name, &key}, func() error { keys[name] = key; return nil }); err != nil {
		return nil, err
	}
	if len(keys) == 0 { // every dataset has a manifest
		return nil, nil
	}
	files := modelingruns.Files{}
	for name, key := range keys {
		if files[name], err = j.store.OpenAt(ctx, modelingdatasets.Purpose, key); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// record inserts the run and its groups and marks its files recorded, in one
// transaction, so a run is complete or absent. If another operation has
// recorded the uploads, it returns that run.
func (j *modelingRunJob) record(ctx context.Context, ids []string, keys map[uuid.UUID]string, m *modelingruns.Manifest, result *modelingruns.Result) (*modelingv1.ModelingRun, error) {
	var run *modelingv1.ModelingRun
	err := pgx.BeginFunc(ctx, j.DB, func(tx pgx.Tx) error {
		// In ID order, so that two operations with an upload in common wait
		// rather than deadlock. What they're recorded as is read afterwards: a
		// query that waited for the locks wouldn't see the other's new run.
		if _, err := tx.Exec(ctx, `SELECT FROM real_property_assessment.modeling_run_files
			WHERE public_id = ANY($1::text[]::uuid[]) ORDER BY modeling_run_file_id FOR UPDATE`, ids); err != nil {
			return err
		}
		uploads, err := readRunUploads(ctx, tx, ids)
		if err != nil {
			return err
		}
		if run, err = recordedRun(ctx, tx, uploads); run != nil || err != nil {
			return err
		}

		optionalID := func(id *uuid.UUID) *string {
			if id == nil {
				return nil
			}
			s := id.String()
			return &s
		}
		var runID int64
		var publicID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO real_property_assessment.modeling_runs
				(modeling_dataset_id, revises_id, value_kind, property_run_id, land_method, land_method_description,
				 valuation_date, format_version, tool_name, tool_version, notes, operation_id, trace_id)
			VALUES (
				(SELECT modeling_dataset_id FROM real_property_assessment.modeling_datasets WHERE public_id = $1::uuid),
				(SELECT modeling_run_id FROM real_property_assessment.modeling_runs WHERE public_id = $2::uuid), $3,
				(SELECT modeling_run_id FROM real_property_assessment.modeling_runs WHERE public_id = $4::uuid), $5, $6,
				$7, $8, $9, $10, $11, $12::uuid, $13)
			RETURNING modeling_run_id, public_id::text`,
			m.DatasetID.String(), optionalID(m.RevisesID), m.ValueKind, optionalID(m.PropertyRunID), m.LandMethod,
			m.LandMethodDescription, m.ValuationDate, m.FormatVersion, m.ToolName, m.ToolVersion,
			m.Notes, j.ID, j.TraceID).Scan(&runID, &publicID); err != nil {
			return err
		}

		groups := &pgx.Batch{}
		for i, g := range m.ModelGroups {
			r := result.Groups[i]
			var parcelRatio, saleRatio *float64
			var parcelsOff, salesOff *int64
			if r.ParcelGaps != nil {
				parcelRatio, parcelsOff = &r.ParcelGaps.LargestRatio, &r.ParcelGaps.RowsOff
			}
			if r.SaleGaps != nil {
				saleRatio, salesOff = &r.SaleGaps.LargestRatio, &r.SaleGaps.RowsOff
			}
			groups.Queue(`
				INSERT INTO real_property_assessment.modeling_run_model_groups
					(modeling_run_id, position, group_key, name, models, ensemble, ensemble_description,
					 parcel_count, negative_value_count, sale_count, parcel_largest_gap_ratio, parcel_rows_off_count,
					 sale_largest_gap_ratio, sale_rows_off_count)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
				runID, i, g.Key, g.Name, g.Models, g.Ensemble, g.EnsembleDescription,
				r.Parcels, r.NegativeValues, r.Sales, parcelRatio, parcelsOff, saleRatio, salesOff)
		}
		if err := tx.SendBatch(ctx, groups).Close(); err != nil {
			return err
		}

		for _, u := range uploads {
			var rows *int64 // null for JSON
			if n, ok := result.Rows[u.name]; ok {
				rows = &n
			}
			if _, err := tx.Exec(ctx, `UPDATE real_property_assessment.modeling_run_files
				SET modeling_run_id = $2, row_count = $3 WHERE public_id = $1::uuid`, u.id.String(), runID, rows); err != nil {
				return err
			}
			if err := j.store.MarkRecorded(ctx, tx, modelingruns.Purpose, u.id, keys[u.id], j.TraceID); err != nil {
				return err
			}
		}
		run, err = modelingruns.Get(ctx, tx, publicID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

// runUpload is one file of a run, as its catalog row has it.
type runUpload struct {
	id   uuid.UUID
	name string
	// run is the public ID of the run it's recorded in, or nil.
	run *string
}

// readRunUploads returns the uploads, which must exist, each be of a different
// file, and include the files every run has.
func readRunUploads(ctx context.Context, q modelingruns.Querier, ids []string) ([]runUpload, error) {
	rows, err := q.Query(ctx, `SELECT f.public_id::text, f.name, r.public_id::text
		FROM real_property_assessment.modeling_run_files f
		LEFT JOIN real_property_assessment.modeling_runs r USING (modeling_run_id)
		WHERE f.public_id = ANY($1::text[]::uuid[]) ORDER BY f.modeling_run_file_id`, ids)
	if err != nil {
		return nil, err
	}
	var uploads []runUpload
	var names []string
	byID := map[string]bool{}
	byName := map[string]string{}
	var id, name string
	var run *string
	var repeated error
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &run}, func() error {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return err
		}
		if other, ok := byName[name]; ok && repeated == nil {
			repeated = invalidUploads("%s and %s are both the file %s", other, id, name)
		}
		byID[id], byName[name] = true, id
		names = append(names, name)
		uploads = append(uploads, runUpload{id: parsed, name: name, run: run})
		return nil
	}); err != nil {
		return nil, err
	}
	var missing []string
	for _, id := range ids {
		if !byID[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("upload_ids: no upload %s", strings.Join(missing, ", ")))
	}
	if repeated != nil {
		return nil, repeated
	}
	if missing := modelingruns.MissingFiles(names); len(missing) > 0 {
		return nil, invalidUploads("every run needs the files %s", strings.Join(missing, ", "))
	}
	return uploads, nil
}

func invalidUploads(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("upload_ids: "+format, args...))
}

// recordedRun returns the run that the uploads are exactly the files of, or nil
// when none of them is recorded. Anything between is AlreadyExists.
func recordedRun(ctx context.Context, q modelingruns.Querier, uploads []runUpload) (*modelingv1.ModelingRun, error) {
	taken := uploadsTaken(uploads)
	if taken == nil {
		return nil, nil
	}
	for _, u := range uploads {
		if u.run == nil || *u.run != *uploads[0].run {
			return nil, taken
		}
	}
	run, err := modelingruns.Get(ctx, q, *uploads[0].run)
	if err != nil {
		return nil, err
	}
	if len(run.GetFiles()) != len(uploads) {
		return nil, taken
	}
	return run, nil
}

// uploadsTaken is AlreadyExists, naming the run, when an upload belongs to one.
func uploadsTaken(uploads []runUpload) error {
	for _, u := range uploads {
		if u.run != nil {
			return connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("upload_ids: upload %s (%s) already belongs to modeling run %s", u.id, u.name, *u.run))
		}
	}
	return nil
}

// runProblems is the InvalidArgument for a run that breaks the format's rules,
// with a BadRequest listing how.
func runProblems(found []modelingruns.Problem) error {
	// Protobuf refuses text that isn't UTF-8, and IDs come from the files.
	clean := func(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }
	list := &errdetails.BadRequest{}
	for _, p := range found {
		list.FieldViolations = append(list.FieldViolations, &errdetails.BadRequest_FieldViolation{
			Field: clean(p.Field), Description: clean(p.String()),
		})
	}
	first := list.FieldViolations[0]
	text := fmt.Sprintf("the run breaks the format's rules: %s %s", first.Field, first.Description)
	if n := len(found) - 1; n > 0 {
		text += "; the error's details list everything found"
	}
	cerr := connect.NewError(connect.CodeInvalidArgument, errors.New(text))
	detail, err := connect.NewErrorDetail(list)
	if err != nil {
		return err
	}
	cerr.AddDetail(detail)
	return cerr
}

// storageError gives an object storage error that the client can act on its
// Connect code. Any other error is returned as it is, to be logged and hidden.
func storageError(err error) error {
	switch objectstore.CodeOf(err) {
	case connect.CodeUnknown, connect.CodeInternal:
		return err
	}
	return objectstore.ConnectError(err)
}

// ModelingRunServer serves ModelingRunsJobService: taking a run's files.
type ModelingRunServer struct {
	db     *pgxpool.Pool
	store  *objectstore.Store
	kind   *jobs.Kind
	logger *slog.Logger
}

// fail hides an error that isn't the client's, logging it.
func (s *ModelingRunServer) fail(rpc, traceID string, err error) error {
	err = storageError(err)
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	s.logger.Error(rpc+" failed", slog.String("trace_id", traceID), slog.Any("error", err))
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (s *ModelingRunServer) CreateModelingRunUploadUrls(
	ctx context.Context,
	req *connect.Request[modelingv1.CreateModelingRunUploadUrlsRequest],
) (*connect.Response[modelingv1.CreateModelingRunUploadUrlsResponse], error) {
	traceID := tracectx.FromTraceparent(req.Header().Get("traceparent"))
	res := &modelingv1.CreateModelingRunUploadUrlsResponse{}
	if err := checkRunUploadFiles(req.Msg.GetFiles()); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		for _, f := range req.Msg.GetFiles() {
			name := modelingruns.FileName(f.GetName())
			target, err := s.store.IssueUpload(ctx, tx, modelingruns.Purpose, objectstore.UploadRequestFromMesh(f.GetFile(), traceID))
			if err != nil {
				return fmt.Errorf("files: %s: %w", name, err)
			}
			if _, err := tx.Exec(ctx, `UPDATE real_property_assessment.modeling_run_files SET name = $2
				WHERE modeling_run_file_id = $1`, target.CatalogID, name); err != nil {
				return err
			}
			res.Uploads = append(res.Uploads, &modelingv1.ModelingRunUpload{
				Name: f.GetName(), Target: objectstore.UploadTargetMesh(target),
			})
		}
		return nil
	})
	if err != nil {
		return nil, s.fail("CreateModelingRunUploadUrls", traceID, err)
	}
	return connect.NewResponse(res), nil
}

// checkRunUploadFiles checks what the purpose can't: the limits of each file,
// and that none is asked for twice.
func checkRunUploadFiles(files []*modelingv1.ModelingRunUploadFile) error {
	invalid := func(format string, args ...any) error {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("files: "+format, args...))
	}
	if len(files) == 0 {
		return invalid("at least one is required")
	}
	seen := map[modelingv1.ModelingRunFileName]bool{}
	for _, f := range files {
		name := modelingruns.FileName(f.GetName())
		switch size := f.GetFile().GetSizeBytes(); {
		case name == "":
			return invalid("%s isn't a file of a modeling run", f.GetName())
		case seen[f.GetName()]:
			return invalid("%s is given twice", name)
		case size > modelingruns.MaxUpload(name):
			return invalid("%s: size %d is over the limit, %d bytes", name, size, modelingruns.MaxUpload(name))
		// The purpose takes both types, so the one it's for is checked here.
		case f.GetFile().GetContentType() != modelingruns.ContentType(name):
			return invalid("%s: content type %q must be %s", name, f.GetFile().GetContentType(), modelingruns.ContentType(name))
		}
		seen[f.GetName()] = true
	}
	return nil
}

func (s *ModelingRunServer) CreateModelingRun(
	ctx context.Context,
	req *connect.Request[modelingv1.CreateModelingRunRequest],
) (*connect.Response[modelingv1.CreateModelingRunResponse], error) {
	traceID := tracectx.FromTraceparent(req.Header().Get("traceparent"))
	fail := func(err error) error { return s.fail("CreateModelingRun", traceID, err) }

	stored := &modelingv1.CreateModelingRunRequest{}
	seen := map[uuid.UUID]bool{}
	for _, v := range req.Msg.GetUploadIds() {
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, invalidUploads("%q must be a UUID", v)
		}
		if seen[id] {
			return nil, invalidUploads("%s is given twice", id)
		}
		seen[id] = true
		stored.UploadIds = append(stored.UploadIds, id.String())
	}
	uploads, err := readRunUploads(ctx, s.db, stored.UploadIds)
	if err != nil {
		return nil, fail(err)
	}
	if err := uploadsTaken(uploads); err != nil {
		return nil, err
	}
	op, err := jobs.Enqueue(ctx, s.db, s.kind, stored, traceID)
	if err != nil {
		return nil, fail(err)
	}
	m, err := op.Mesh()
	if err != nil {
		return nil, fail(err)
	}
	s.logger.Info("modeling run queued", slog.String("operation_id", op.ID), slog.String("trace_id", traceID))
	return connect.NewResponse(&modelingv1.CreateModelingRunResponse{Operation: m}), nil
}

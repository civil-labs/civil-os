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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/datasetexport"
	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/jobs"
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/objectstore"
	"github.com/civil-labs/civil-os/internal/tracectx"
)

// modelingDatasetKindName is the full name of the kind that makes a modeling
// dataset (docs/archive/modeling-datasets/spec.md, The job).
const modelingDatasetKindName = modelingdatasets.Module + ".modeling_dataset"

func modelingDatasetKind(store *objectstore.Store) jobs.Kind {
	return jobs.Kind{
		Module:      modelingdatasets.Module,
		Name:        "modeling_dataset",
		Request:     &modelingv1.CreateModelingDatasetRequest{},
		Response:    &modelingv1.ModelingDataset{},
		MaxAttempts: 3,
		Timeout:     4 * time.Hour,
		Run: func(ctx context.Context, job *jobs.Job) (proto.Message, error) {
			d, err := makeModelingDataset(ctx, job, store)
			if err != nil {
				return nil, err // not d: a nil *ModelingDataset isn't a nil proto.Message
			}
			return d, nil
		},
	}
}

// storedFile is where one file was written, for its catalog row.
type storedFile struct {
	id          uuid.UUID
	key         string
	contentType string
}

// makeModelingDataset is one attempt. It's safe to run twice: every attempt
// writes under IDs of its own, and an operation records one dataset.
func makeModelingDataset(ctx context.Context, job *jobs.Job, store *objectstore.Store) (*modelingv1.ModelingDataset, error) {
	// An earlier attempt may have recorded it and stopped before the operation
	// was finished.
	if d, err := modelingdatasets.ByOperation(ctx, job.DB, job.ID); d != nil || err != nil {
		return d, err
	}

	req, err := exportRequest(job.Request.(*modelingv1.CreateModelingDatasetRequest))
	if err != nil {
		return nil, jobs.Permanent(fmt.Errorf("the stored request: %w", err))
	}
	stored := map[string]storedFile{}
	storeFile := func(ctx context.Context, name string, format datasetexport.Format, r io.Reader) error {
		f := storedFile{id: uuid.New(), contentType: format.ContentType()}
		var err error
		f.key, err = objectstore.RecordedKey(modelingdatasets.Purpose, req.DatasetID.String(), f.id, format.Extension())
		if err != nil {
			return err
		}
		stored[name] = f
		return store.Write(ctx, modelingdatasets.Purpose, f.key, f.contentType, r)
	}
	out, err := datasetexport.Export(ctx, job.DB, req, storeFile, datasetexport.Options{
		MaxFileSize: modelingdatasets.Purpose.MaxSize,
		Progress:    func(done, total int) { job.Progress(int64(done), int64(total)) },
	})
	if err != nil {
		return nil, err
	}

	err = recordModelingDataset(ctx, job, req, out, stored)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "idx_modeling_datasets_operation_id" {
		// An attempt that overlapped this one, after a lost lease, was first.
		err = nil
	}
	if err != nil {
		return nil, fmt.Errorf("record the dataset: %w", err)
	}
	d, err := modelingdatasets.ByOperation(ctx, job.DB, job.ID)
	if err == nil && d == nil {
		err = errors.New("the recorded dataset wasn't found")
	}
	return d, err
}

// recordModelingDataset inserts the dataset and its files in one transaction,
// so a dataset is complete or absent.
func recordModelingDataset(ctx context.Context, job *jobs.Job, req datasetexport.Request, out datasetexport.Dataset, stored map[string]storedFile) error {
	var codes []string // null when there's no filter
	for _, id := range req.TransferCodeIDs {
		codes = append(codes, id.String())
	}
	var valuation *string
	if req.ValuationID != nil {
		v := req.ValuationID.String()
		valuation = &v
	}
	return pgx.BeginFunc(ctx, job.DB, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `
			INSERT INTO real_property_assessment.modeling_datasets
				(public_id, legal_as_of, sales_since, transfer_code_ids, valuation_id, read_at, schema_version, operation_id, trace_id)
			VALUES ($1::uuid, $2, $3, $4::text[]::uuid[], $5::uuid, $6, $7, $8::uuid, $9)
			RETURNING modeling_dataset_id`,
			req.DatasetID.String(), req.LegalAsOf, req.SalesSince, codes, valuation, out.ReadAt,
			datasetexport.SchemaVersion, job.ID, job.TraceID).Scan(&id); err != nil {
			return err
		}
		for _, f := range out.Files {
			s, ok := stored[f.Name]
			if !ok {
				return fmt.Errorf("file %s wasn't stored", f.Name)
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO real_property_assessment.modeling_dataset_files
					(public_id, modeling_dataset_id, name, row_count, object_key, status, size_bytes,
					 checksum_algorithm, checksum, content_type, recorded_at, trace_id)
				VALUES ($1::uuid, $2, $3, $4, $5, 'recorded', $6, $7, $8, $9, pg_catalog.now(), $10)`,
				s.id.String(), id, f.Name, f.RowCount, s.key, f.SizeBytes,
				string(objectstore.SHA256), f.SHA256, s.contentType, job.TraceID); err != nil {
				return err
			}
		}
		return nil
	})
}

// exportRequest is the exporter's request for a stored one, with a new
// dataset ID.
func exportRequest(m *modelingv1.CreateModelingDatasetRequest) (datasetexport.Request, error) {
	req := datasetexport.Request{
		DatasetID:  uuid.New(),
		LegalAsOf:  m.GetLegalAsOf().AsTime(),
		SalesSince: m.GetSalesSince().AsTime(),
	}
	for _, s := range m.GetTransferCodeIds() {
		id, err := uuid.Parse(s)
		if err != nil {
			return datasetexport.Request{}, fmt.Errorf("transfer_code_ids: %w", err)
		}
		req.TransferCodeIDs = append(req.TransferCodeIDs, id)
	}
	if m.ValuationId != nil {
		id, err := uuid.Parse(m.GetValuationId())
		if err != nil {
			return datasetexport.Request{}, fmt.Errorf("valuation_id: %w", err)
		}
		req.ValuationID = &id
	}
	return req, nil
}

// ModelingDatasetServer serves ModelingDatasetsJobService: starting a
// dataset.
type ModelingDatasetServer struct {
	db     *pgxpool.Pool
	kind   *jobs.Kind
	logger *slog.Logger
}

func (s *ModelingDatasetServer) CreateModelingDataset(
	ctx context.Context,
	req *connect.Request[modelingv1.CreateModelingDatasetRequest],
) (*connect.Response[modelingv1.CreateModelingDatasetResponse], error) {
	traceID := tracectx.FromTraceparent(req.Header().Get("traceparent"))
	logger := s.logger.With(slog.String("rpc", "CreateModelingDataset"), slog.String("trace_id", traceID))
	fail := func(err error) error {
		var ce *connect.Error
		if errors.As(err, &ce) {
			return ce
		}
		logger.Error("starting a modeling dataset", slog.Any("error", err))
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}

	stored, err := resolveModelingDatasetRequest(req.Msg, time.Now())
	if err != nil {
		return nil, fail(err)
	}
	if err := s.checkReferences(ctx, stored); err != nil {
		return nil, fail(err)
	}
	op, err := jobs.Enqueue(ctx, s.db, s.kind, stored, traceID)
	if err != nil {
		return nil, fail(err)
	}
	m, err := op.Mesh()
	if err != nil {
		return nil, fail(err)
	}
	logger.Info("modeling dataset queued", slog.String("operation_id", op.ID))
	return connect.NewResponse(&modelingv1.CreateModelingDatasetResponse{Operation: m}), nil
}

// resolveModelingDatasetRequest checks a request on its own, and returns the
// one to store: legal_as_of set, times as Postgres keeps them, and each
// transfer code once.
func resolveModelingDatasetRequest(m *modelingv1.CreateModelingDatasetRequest, now time.Time) (*modelingv1.CreateModelingDatasetRequest, error) {
	invalid := func(format string, args ...any) error {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
	}
	legalAsOf := now
	if m.LegalAsOf != nil {
		if err := m.LegalAsOf.CheckValid(); err != nil {
			return nil, invalid("legal_as_of: %w", err)
		}
		legalAsOf = m.LegalAsOf.AsTime()
	}
	if m.SalesSince == nil {
		return nil, invalid("sales_since is required")
	}
	if err := m.SalesSince.CheckValid(); err != nil {
		return nil, invalid("sales_since: %w", err)
	}
	legalAsOf = legalAsOf.Truncate(time.Microsecond)
	salesSince := m.SalesSince.AsTime().Truncate(time.Microsecond)
	if salesSince.After(legalAsOf) {
		return nil, invalid("sales_since must not be after legal_as_of (%s)", legalAsOf.UTC().Format(time.RFC3339Nano))
	}

	out := &modelingv1.CreateModelingDatasetRequest{
		LegalAsOf: timestamppb.New(legalAsOf), SalesSince: timestamppb.New(salesSince),
	}
	seen := map[uuid.UUID]bool{}
	for _, s := range m.GetTransferCodeIds() {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, invalid("transfer_code_ids: %q must be a UUID", s)
		}
		if !seen[id] {
			seen[id] = true
			out.TransferCodeIds = append(out.TransferCodeIds, id.String())
		}
	}
	if m.ValuationId != nil {
		id, err := uuid.Parse(m.GetValuationId())
		if err != nil {
			return nil, invalid("valuation_id must be a UUID")
		}
		v := id.String()
		out.ValuationId = &v
	}
	return out, nil
}

// checkReferences checks that the transfer codes and the valuation exist.
func (s *ModelingDatasetServer) checkReferences(ctx context.Context, m *modelingv1.CreateModelingDatasetRequest) error {
	if ids := m.GetTransferCodeIds(); len(ids) > 0 {
		var unknown []string
		if err := s.db.QueryRow(ctx, `
			SELECT coalesce(array_agg(id ORDER BY id), '{}') FROM unnest($1::text[]) id
			WHERE NOT EXISTS (SELECT 1 FROM core.real_property_transfer_codes c WHERE c.public_id = id::uuid)`,
			ids).Scan(&unknown); err != nil {
			return err
		}
		if len(unknown) > 0 {
			return connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("transfer_code_ids: no transfer code %s", strings.Join(unknown, ", ")))
		}
	}
	if m.ValuationId != nil {
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM core.valuations WHERE public_id = $1::uuid)`,
			m.GetValuationId()).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return connect.NewError(connect.CodeNotFound, fmt.Errorf("valuation_id: valuation %s not found", m.GetValuationId()))
		}
	}
	return nil
}

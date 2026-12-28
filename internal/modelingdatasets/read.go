package modelingdatasets

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

// Querier reads from a pool, connection or transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ErrCursorGone is returned by List when the dataset a page continues after
// doesn't exist.
var ErrCursorGone = errors.New("the cursor's dataset doesn't exist")

// Get returns the dataset. An ID that isn't a UUID is InvalidArgument, and an
// unknown one NotFound.
func Get(ctx context.Context, q Querier, id string) (*modelingv1.ModelingDataset, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	found, err := read(ctx, q, `WHERE public_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, notFound(id)
	}
	return found[0], nil
}

// ByOperation returns the dataset an operation made, or nil when it has made
// none.
func ByOperation(ctx context.Context, q Querier, operationID string) (*modelingv1.ModelingDataset, error) {
	found, err := read(ctx, q, `WHERE operation_id = $1::uuid`, operationID)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// List returns up to limit datasets, newest first (by created_at, then
// modeling_dataset_id), after the one with public ID afterID when it's set.
// That one is looked up for its position, so the internal ID never leaves the
// database.
func List(ctx context.Context, q Querier, afterID *string, limit int) ([]*modelingv1.ModelingDataset, error) {
	const order = ` ORDER BY created_at DESC, modeling_dataset_id DESC LIMIT `
	if afterID == nil {
		return read(ctx, q, order+`$1`, limit)
	}
	var created time.Time
	var id int64
	err := q.QueryRow(ctx, `SELECT created_at, modeling_dataset_id
		FROM real_property_assessment.modeling_datasets WHERE public_id = $1::uuid`, *afterID).Scan(&created, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCursorGone
	}
	if err != nil {
		return nil, err
	}
	return read(ctx, q, `WHERE (created_at, modeling_dataset_id) < ($1, $2)`+order+`$3`, created, id, limit)
}

// read returns the datasets the clause selects, in its order, with their
// files. A dataset and its files are inserted together and never change, so
// reading them one after the other misses none.
func read(ctx context.Context, q Querier, clause string, args ...any) ([]*modelingv1.ModelingDataset, error) {
	rows, err := q.Query(ctx, `SELECT modeling_dataset_id, public_id::text, legal_as_of, sales_since,
			transfer_code_ids::text[], valuation_id::text, read_at, schema_version, created_at
		FROM real_property_assessment.modeling_datasets `+clause, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	byID := map[int64]*modelingv1.ModelingDataset{}
	datasets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*modelingv1.ModelingDataset, error) {
		var id int64
		var legalAsOf, salesSince, readAt, created time.Time
		d := &modelingv1.ModelingDataset{}
		if err := row.Scan(&id, &d.Id, &legalAsOf, &salesSince, &d.TransferCodeIds, &d.ValuationId,
			&readAt, &d.SchemaVersion, &created); err != nil {
			return nil, err
		}
		d.LegalAsOf, d.SalesSince = timestamppb.New(legalAsOf), timestamppb.New(salesSince)
		d.ReadAt, d.CreateTime = timestamppb.New(readAt), timestamppb.New(created)
		ids = append(ids, id)
		byID[id] = d
		return d, nil
	})
	if err != nil || len(datasets) == 0 {
		return nil, err
	}

	rows, err = q.Query(ctx, `SELECT modeling_dataset_id, name, row_count, size_bytes, checksum_algorithm, checksum
		FROM real_property_assessment.modeling_dataset_files WHERE modeling_dataset_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	var (
		id       int64
		name     string
		rowCount *int64
		size     int64
		alg      string
		sum      []byte
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &rowCount, &size, &alg, &sum}, func() error {
		n, ok := FileNameValue(name)
		if !ok {
			return fmt.Errorf("modeling dataset %s has a file the API doesn't name: %q", byID[id].Id, name)
		}
		byID[id].Files = append(byID[id].Files, &modelingv1.ModelingDatasetFile{
			Name: n, RowCount: rowCount, SizeBytes: size, Checksum: objectstore.ChecksumMesh(
				objectstore.Checksum{Algorithm: objectstore.Algorithm(alg), Value: sum}),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, d := range datasets {
		slices.SortFunc(d.Files, func(a, b *modelingv1.ModelingDatasetFile) int { return cmp.Compare(a.Name, b.Name) })
	}
	return datasets, nil
}

// File is one of a dataset's files, for issuing its download.
type File struct {
	Name     modelingv1.ModelingDatasetFileName
	UploadID uuid.UUID
}

// Files returns the dataset's files asked for, in that order, or every file in
// the enum's order when names is empty. A name the dataset doesn't hold is
// InvalidArgument. The ID's errors are Get's.
func Files(ctx context.Context, q Querier, id string, names []modelingv1.ModelingDatasetFileName) ([]File, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT f.name, f.public_id::text
		FROM real_property_assessment.modeling_dataset_files f
		JOIN real_property_assessment.modeling_datasets d USING (modeling_dataset_id)
		WHERE d.public_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	held := map[string]uuid.UUID{}
	var name, uploadID string
	if _, err := pgx.ForEachRow(rows, []any{&name, &uploadID}, func() error {
		u, err := uuid.Parse(uploadID)
		held[name] = u
		return err
	}); err != nil {
		return nil, err
	}
	if len(held) == 0 { // every dataset has a manifest
		return nil, notFound(id)
	}
	if len(names) == 0 {
		for name := range held {
			n, ok := FileNameValue(name)
			if !ok {
				return nil, fmt.Errorf("modeling dataset %s has a file the API doesn't name: %q", id, name)
			}
			names = append(names, n)
		}
		slices.Sort(names)
	}
	files := make([]File, len(names))
	for i, n := range names {
		u, ok := held[FileName(n)]
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("names: modeling dataset %s has no file %s", id, n))
		}
		files[i] = File{Name: n, UploadID: u}
	}
	return files, nil
}

func checkID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the dataset ID must be a UUID"))
	}
	return nil
}

func notFound(id string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("modeling dataset %s not found", id))
}

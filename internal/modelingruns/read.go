package modelingruns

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
	"google.golang.org/genproto/googleapis/type/date"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

// Querier reads from a pool, connection or transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ErrCursorGone is returned by List when the run a page continues after doesn't
// exist.
var ErrCursorGone = errors.New("the cursor's run doesn't exist")

// Get returns the run. An ID that isn't a UUID is InvalidArgument, and an
// unknown one NotFound.
func Get(ctx context.Context, q Querier, id string) (*modelingv1.ModelingRun, error) {
	if err := checkID("the run ID", id); err != nil {
		return nil, err
	}
	found, err := read(ctx, q, `WHERE r.public_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, notFound(id)
	}
	return found[0], nil
}

// Filter picks runs. A nil field picks every run.
type Filter struct {
	// DatasetID is the public ID of the dataset they were made from.
	DatasetID *string
	ValueKind *modelingv1.ModelingRunValueKind
}

// List returns up to limit runs the filter picks, newest first (by created_at,
// then modeling_run_id), after the one with public ID afterID when it's set.
// That one is looked up for its position, so the internal ID never leaves the
// database.
func List(ctx context.Context, q Querier, filter Filter, afterID *string, limit int) ([]*modelingv1.ModelingRun, error) {
	where, args := "WHERE true", []any{}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if filter.DatasetID != nil {
		if err := checkID("dataset_id", *filter.DatasetID); err != nil {
			return nil, err
		}
		where += ` AND r.modeling_dataset_id = (SELECT modeling_dataset_id
			FROM real_property_assessment.modeling_datasets WHERE public_id = ` + arg(*filter.DatasetID) + `::uuid)`
	}
	if filter.ValueKind != nil {
		kind := ValueKindText(*filter.ValueKind)
		if kind == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("value_kind: %s isn't a value kind", *filter.ValueKind))
		}
		where += ` AND r.value_kind = ` + arg(kind)
	}
	if afterID != nil {
		var created time.Time
		var id int64
		err := q.QueryRow(ctx, `SELECT created_at, modeling_run_id
			FROM real_property_assessment.modeling_runs WHERE public_id = $1::uuid`, *afterID).Scan(&created, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCursorGone
		}
		if err != nil {
			return nil, err
		}
		where += ` AND (r.created_at, r.modeling_run_id) < (` + arg(created) + `, ` + arg(id) + `)`
	}
	return read(ctx, q, where+` ORDER BY r.created_at DESC, r.modeling_run_id DESC LIMIT `+arg(limit), args...)
}

// read returns the runs the clause selects, in its order, with their groups and
// files. All three are inserted together and never change, so reading them one
// after the other misses none.
func read(ctx context.Context, q Querier, clause string, args ...any) ([]*modelingv1.ModelingRun, error) {
	rows, err := q.Query(ctx, `SELECT r.modeling_run_id, r.public_id::text, d.public_id::text, v.public_id::text,
			r.value_kind, p.public_id::text, r.land_method, r.land_method_description, r.valuation_date,
			r.format_version, r.tool_name, r.tool_version, r.notes, r.created_at
		FROM real_property_assessment.modeling_runs r
		JOIN real_property_assessment.modeling_datasets d ON d.modeling_dataset_id = r.modeling_dataset_id
		LEFT JOIN real_property_assessment.modeling_runs v ON v.modeling_run_id = r.revises_id
		LEFT JOIN real_property_assessment.modeling_runs p ON p.modeling_run_id = r.property_run_id
		`+clause, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	byID := map[int64]*modelingv1.ModelingRun{}
	runs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*modelingv1.ModelingRun, error) {
		var id int64
		var kind string
		var method *string
		var valuation, created time.Time
		r := &modelingv1.ModelingRun{Tool: &modelingv1.ModelingTool{}}
		if err := row.Scan(&id, &r.Id, &r.DatasetId, &r.RevisesId, &kind, &r.PropertyRunId, &method,
			&r.LandMethodDescription, &valuation, &r.FormatVersion, &r.Tool.Name, &r.Tool.Version, &r.Notes, &created); err != nil {
			return nil, err
		}
		n, ok := enumValue(r.ValueKind, valueKindPrefix, kind)
		if !ok {
			return nil, unnamed(r.Id, "value kind", kind)
		}
		r.ValueKind = modelingv1.ModelingRunValueKind(n)
		if method != nil {
			n, ok := enumValue(modelingv1.ModelingLandMethod(0), landMethodPrefix, *method)
			if !ok {
				return nil, unnamed(r.Id, "land method", *method)
			}
			r.LandMethod = modelingv1.ModelingLandMethod(n).Enum()
		}
		r.ValuationDate = &date.Date{Year: int32(valuation.Year()), Month: int32(valuation.Month()), Day: int32(valuation.Day())}
		r.CreateTime = timestamppb.New(created)
		ids = append(ids, id)
		byID[id] = r
		return r, nil
	})
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	if err := readGroups(ctx, q, ids, byID); err != nil {
		return nil, err
	}
	if err := readFiles(ctx, q, ids, byID); err != nil {
		return nil, err
	}
	return runs, nil
}

func readGroups(ctx context.Context, q Querier, ids []int64, byID map[int64]*modelingv1.ModelingRun) error {
	rows, err := q.Query(ctx, `SELECT modeling_run_id, public_id::text, group_key, name, models, ensemble, ensemble_description,
			parcel_count, negative_value_count, sale_count, parcel_largest_gap_ratio, parcel_rows_off_count,
			sale_largest_gap_ratio, sale_rows_off_count
		FROM real_property_assessment.modeling_run_model_groups WHERE modeling_run_id = ANY($1)
		ORDER BY modeling_run_id, position`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var run int64
		var ensemble *string
		g := &modelingv1.ModelingRunModelGroup{}
		if err := rows.Scan(&run, &g.Id, &g.Key, &g.Name, &g.Models, &ensemble, &g.EnsembleDescription,
			&g.ParcelCount, &g.NegativeValueCount, &g.SaleCount, &g.ParcelLargestGapRatio, &g.ParcelRowsOffCount,
			&g.SaleLargestGapRatio, &g.SaleRowsOffCount); err != nil {
			return err
		}
		if ensemble != nil {
			n, ok := enumValue(modelingv1.ModelingEnsemble(0), ensemblePrefix, *ensemble)
			if !ok {
				return unnamed(byID[run].Id, "ensemble", *ensemble)
			}
			g.Ensemble = modelingv1.ModelingEnsemble(n).Enum()
		}
		byID[run].ModelGroups = append(byID[run].ModelGroups, g)
	}
	return rows.Err()
}

func readFiles(ctx context.Context, q Querier, ids []int64, byID map[int64]*modelingv1.ModelingRun) error {
	rows, err := q.Query(ctx, `SELECT modeling_run_id, name, row_count, size_bytes, checksum_algorithm, checksum
		FROM real_property_assessment.modeling_run_files WHERE modeling_run_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var run int64
		var name, alg string
		var sum []byte
		f := &modelingv1.ModelingRunFile{}
		if err := rows.Scan(&run, &name, &f.RowCount, &f.SizeBytes, &alg, &sum); err != nil {
			return err
		}
		var ok bool
		if f.Name, ok = FileNameValue(name); !ok {
			return unnamed(byID[run].Id, "file", name)
		}
		f.Checksum = objectstore.ChecksumMesh(objectstore.Checksum{Algorithm: objectstore.Algorithm(alg), Value: sum})
		byID[run].Files = append(byID[run].Files, f)
	}
	for _, r := range byID {
		slices.SortFunc(r.Files, func(a, b *modelingv1.ModelingRunFile) int { return cmp.Compare(a.Name, b.Name) })
	}
	return rows.Err()
}

// RunFile is one of a run's files, for issuing its download.
type RunFile struct {
	Name     modelingv1.ModelingRunFileName
	UploadID uuid.UUID
}

// RunFiles returns the run's files asked for, in that order, or every file in
// the enum's order when names is empty. A name the run doesn't hold is
// InvalidArgument. The ID's errors are Get's.
func RunFiles(ctx context.Context, q Querier, id string, names []modelingv1.ModelingRunFileName) ([]RunFile, error) {
	if err := checkID("the run ID", id); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT f.name, f.public_id::text
		FROM real_property_assessment.modeling_run_files f
		JOIN real_property_assessment.modeling_runs r USING (modeling_run_id)
		WHERE r.public_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	held := map[modelingv1.ModelingRunFileName]uuid.UUID{}
	var name, uploadID string
	if _, err := pgx.ForEachRow(rows, []any{&name, &uploadID}, func() error {
		n, ok := FileNameValue(name)
		if !ok {
			return unnamed(id, "file", name)
		}
		u, err := uuid.Parse(uploadID)
		held[n] = u
		return err
	}); err != nil {
		return nil, err
	}
	if len(held) == 0 { // every run has a manifest
		return nil, notFound(id)
	}
	if len(names) == 0 {
		for n := range held {
			names = append(names, n)
		}
		slices.Sort(names)
	}
	files := make([]RunFile, len(names))
	for i, n := range names {
		u, ok := held[n]
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("names: modeling run %s has no file %s", id, n))
		}
		files[i] = RunFile{Name: n, UploadID: u}
	}
	return files, nil
}

func checkID(what, id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%s must be a UUID", what))
	}
	return nil
}

func notFound(id string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("modeling run %s not found", id))
}

func unnamed(id, what, value string) error {
	return fmt.Errorf("modeling run %s has a %s the API doesn't name: %q", id, what, value)
}

package objectstore

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The package runs the catalog SQL against the columns every catalog table
// has (docs/archive/object-storage/spec.md#catalog-rows), inside the caller's
// transaction. A feature fills its own extra columns in the same
// transaction, by the catalog ID the package returns.

// Querier runs SQL: a pgx.Tx, *pgx.Conn or *pgxpool.Pool.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const (
	statusPending  = "pending"
	statusRecorded = "recorded"
)

// catalogRow is the required columns of one catalog row.
type catalogRow struct {
	id          int64
	uploadID    uuid.UUID
	status      string
	objectKey   string // "" until recorded
	size        int64
	checksum    Checksum
	contentType string
}

// table returns the purpose's catalog table and ID column, quoted.
func table(p Purpose) (tbl, id string) {
	schema, name, _ := strings.Cut(p.CatalogTable, ".")
	return pgx.Identifier{schema, name}.Sanitize(), pgx.Identifier{p.CatalogID}.Sanitize()
}

// insertPending inserts a pending row and returns its ID and upload ID.
func insertPending(ctx context.Context, q Querier, p Purpose, size int64, c Checksum, contentType, traceID string) (int64, uuid.UUID, error) {
	tbl, idCol := table(p)
	var (
		id       int64
		uploadID uuid.UUID
	)
	err := q.QueryRow(ctx, `
		INSERT INTO `+tbl+` (status, size_bytes, checksum_algorithm, checksum, content_type, trace_id)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))
		RETURNING `+idCol+`, public_id`,
		statusPending, size, string(c.Algorithm), c.Value, contentType, traceID).Scan(&id, &uploadID)
	if err != nil {
		return 0, uuid.Nil, wrapError(connect.CodeInternal, err, "insert pending upload into %s", p.CatalogTable)
	}
	return id, uploadID, nil
}

// getRow reads a row by its upload ID. A missing row is NotFound.
func getRow(ctx context.Context, q Querier, p Purpose, uploadID uuid.UUID) (catalogRow, error) {
	tbl, idCol := table(p)
	var (
		r         catalogRow
		alg       string
		objectKey *string
	)
	err := q.QueryRow(ctx, `
		SELECT `+idCol+`, public_id, status, object_key, size_bytes, checksum_algorithm, checksum, content_type
		FROM `+tbl+` WHERE public_id = $1`, uploadID).
		Scan(&r.id, &r.uploadID, &r.status, &objectKey, &r.size, &alg, &r.checksum.Value, &r.contentType)
	if errors.Is(err, pgx.ErrNoRows) {
		return catalogRow{}, newError(connect.CodeNotFound, "upload %s not found", uploadID)
	}
	if err != nil {
		return catalogRow{}, wrapError(connect.CodeInternal, err, "read upload %s from %s", uploadID, p.CatalogTable)
	}
	r.checksum.Algorithm = Algorithm(alg)
	if objectKey != nil {
		r.objectKey = *objectKey
	}
	if !r.checksum.Algorithm.known() || len(r.checksum.Value) != r.checksum.Algorithm.size() {
		return catalogRow{}, newError(connect.CodeInternal, "upload %s has an unusable %q checksum", uploadID, alg)
	}
	return r, nil
}

// markRecorded records a pending row under its permanent key and reports
// whether it changed the row. recorded_at is set here and never again.
func markRecorded(ctx context.Context, q Querier, p Purpose, uploadID uuid.UUID, key, traceID string) (bool, error) {
	tbl, _ := table(p)
	tag, err := q.Exec(ctx, `
		UPDATE `+tbl+`
		SET status = $2, object_key = $3, recorded_at = pg_catalog.now(), trace_id = NULLIF($4, '')
		WHERE public_id = $1 AND status = $5`,
		uploadID, statusRecorded, key, traceID, statusPending)
	if err != nil {
		return false, wrapError(connect.CodeInternal, err, "record upload %s in %s", uploadID, p.CatalogTable)
	}
	return tag.RowsAffected() == 1, nil
}

package datasetexport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// Conn begins the export's transaction: a *pgx.Conn or a pooled one. The
// export holds it for its whole run.
type Conn interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// Options are the export's limits and its progress callback.
type Options struct {
	// MaxFileSize is the largest file allowed, in bytes.
	MaxFileSize int64
	// Progress, if set, is called before the first file and after each one
	// with the files stored and the files there will be.
	Progress func(done, total int)
}

// Export writes the dataset's files through store, one after another, the
// manifest last. Everything is read in one REPEATABLE READ transaction, so
// the files agree with each other whatever changes meanwhile, and its start
// is the dataset's ReadAt.
//
// An unknown valuation is NotFound. A file over the size limit, or a
// properties key that can't be a column, is FailedPrecondition. Files stored
// before an error stay stored; the caller discards them.
func Export(ctx context.Context, conn Conn, req Request, store StoreFunc, opts Options) (Dataset, error) {
	// As Postgres stores them, so the manifest states what was compared.
	req.LegalAsOf = req.LegalAsOf.Truncate(time.Microsecond)
	req.SalesSince = req.SalesSince.Truncate(time.Microsecond)

	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return Dataset{}, fmt.Errorf("begin the snapshot: %w", err)
	}
	// Nothing to commit: the temporary tables go with the transaction.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	s := snapshot{tx: tx, args: queryArgs(req)}
	readAt, err := s.open(ctx)
	if err != nil {
		return Dataset{}, err
	}
	var valuationDate time.Time
	if req.ValuationID != nil {
		err := tx.QueryRow(ctx, `SELECT valuation_date FROM core.valuations WHERE public_id = @valuation_id::uuid`, s.args).
			Scan(&valuationDate)
		if errors.Is(err, pgx.ErrNoRows) {
			return Dataset{}, connect.NewError(connect.CodeNotFound, fmt.Errorf("valuation %s not found", *req.ValuationID))
		}
		if err != nil {
			return Dataset{}, fmt.Errorf("read the valuation: %w", err)
		}
	}

	var defs []fileDef
	for _, f := range files {
		if !f.valuation || req.ValuationID != nil {
			defs = append(defs, f)
		}
	}
	progress := func(done int) {
		if opts.Progress != nil {
			opts.Progress(done, len(defs)+1)
		}
	}
	progress(0)

	out := Dataset{ReadAt: readAt}
	for i, f := range defs {
		file, err := s.writeFile(ctx, f, store, opts.MaxFileSize)
		if err != nil {
			return Dataset{}, err
		}
		out.Files = append(out.Files, file)
		progress(i + 1)
	}

	data, err := encodeManifest(req, readAt, valuationDate, out.Files)
	if err != nil {
		return Dataset{}, fmt.Errorf("encode the manifest: %w", err)
	}
	st, err := storeStream(ctx, store, ManifestName, JSON, opts.MaxFileSize, func(w io.Writer) error {
		_, err := io.Copy(w, bytes.NewReader(data))
		return err
	})
	if err != nil {
		return Dataset{}, err
	}
	out.Files = append(out.Files, File{Name: ManifestName, Format: JSON, SizeBytes: st.size, SHA256: st.sha256})
	progress(len(defs) + 1)
	return out, nil
}

// writeFile queries, encodes and stores one Parquet file.
func (s snapshot) writeFile(ctx context.Context, f fileDef, store StoreFunc, maxSize int64) (File, error) {
	if f.properties != "" {
		keys, err := s.propertyKeys(ctx, f)
		if err != nil {
			return File{}, fmt.Errorf("find the properties of %s: %w", f.name, err)
		}
		if f, err = f.withProperties(keys); err != nil {
			return File{}, err
		}
	}
	var rowCount int64
	st, err := storeStream(ctx, store, f.name, f.format, maxSize, func(w io.Writer) error {
		// Binary results whatever the pool's query mode: the writer reads them
		// raw, and geometry as hex is double the size. pgx ignores
		// QueryResultFormats in Exec mode, which returns text, so the mode is
		// named too.
		rows, err := s.tx.Query(ctx, f.selectSQL(),
			pgx.QueryExecModeDescribeExec, pgx.QueryResultFormats{pgx.BinaryFormatCode}, s.args)
		if err != nil {
			return fmt.Errorf("query %s: %w", f.name, err)
		}
		defer rows.Close()
		rowCount, err = writeParquet(w, f, rows, batchLimits{maxBatchRows, maxBatchBytes})
		if err != nil {
			return fmt.Errorf("write %s: %w", f.name, err)
		}
		return nil
	})
	if err != nil {
		return File{}, err
	}
	return File{
		Name: f.name, Format: f.format, RowCount: &rowCount,
		SizeBytes: st.size, SHA256: st.sha256, columns: f.columns,
	}, nil
}

// selectSQL reads the file's rows, in the order writeParquet expects.
func (f fileDef) selectSQL() string {
	var exprs []string
	for _, c := range f.columns {
		if !c.isProperty {
			exprs = append(exprs, c.expr)
		}
	}
	if f.properties != "" {
		exprs = append(exprs, f.properties)
	}
	if f.format == GeoParquet {
		for _, fn := range []string{"ST_XMin", "ST_YMin", "ST_XMax", "ST_YMax"} {
			exprs = append(exprs, "extensions."+fn+"(pg.geom_web::extensions.box3d)")
		}
	}
	return "SELECT " + strings.Join(exprs, ", ") + " FROM " + f.from + " ORDER BY " + f.orderBy
}

// propertyKeys finds the top-level keys in the rows the file will hold, and
// the JSON types of their values. The server does it, so nothing here grows
// with the rows.
func (s snapshot) propertyKeys(ctx context.Context, f fileDef) ([]propertyKey, error) {
	rows, err := s.tx.Query(ctx, `SELECT k.key, array_agg(DISTINCT jsonb_typeof(k.value))
		FROM `+f.from+`
		CROSS JOIN LATERAL jsonb_each(
			CASE WHEN jsonb_typeof(`+f.properties+`) = 'object' THEN `+f.properties+` END) k
		GROUP BY k.key
		ORDER BY k.key COLLATE "C"`, s.args)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (propertyKey, error) {
		var k propertyKey
		err := row.Scan(&k.key, &k.types)
		return k, err
	})
}

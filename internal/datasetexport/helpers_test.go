//go:build integration || perf

package datasetexport

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/objectstore"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// openPool opens a one-connection pool in the query mode job-runner uses,
// which returns text unless asked otherwise.
func openPool(t *testing.T, db tu.Database) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(db.URL())
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// openStore opens a bucket of a SeaweedFS container, for a purpose like the
// one dataset files will have.
func openStore(t *testing.T) (store *objectstore.Store, purpose objectstore.Purpose) {
	t.Helper()
	tu.SetSeaweedFSCredentials(t)
	weed := tu.StartSeaweedFS(t)
	purpose = objectstore.Purpose{
		Module: "test", Name: "datasets", MaxSize: 1 << 30,
		ContentTypes: []string{Parquet.ContentType(), JSON.ContentType()},
		Checksums:    []objectstore.Algorithm{objectstore.SHA256},
		CatalogTable: "real_property_assessment.modeling_dataset_files", CatalogID: "modeling_dataset_file_id",
	}
	var registry objectstore.Registry
	if err := registry.Register(purpose); err != nil {
		t.Fatal(err)
	}
	var err error
	store, err = objectstore.OpenAll(context.Background(), envconfig.FromMap(map[string]string{
		objectstore.SettingName(envconfig.JobRunner, purpose): weed.BucketURL(weed.NewBucket(t)),
	}), envconfig.JobRunner, &registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store, purpose
}

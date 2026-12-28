// Package datasetexport writes a snapshot of the jurisdiction's parcels,
// improvements, sales and prior values as Parquet files with a JSON manifest
// (docs/archive/modeling-datasets/spec.md). It knows nothing of jobs, buckets or
// catalog rows: the caller gives it a connection and a function that stores
// one file.
package datasetexport

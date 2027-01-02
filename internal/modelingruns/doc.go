// Package modelingruns checks the files of an uploaded modeling run against
// the run format and the dataset the run was made from
// (docs/modeling-runs/spec.md). It knows nothing of jobs or buckets: it's given
// files it can read at any offset.
package modelingruns

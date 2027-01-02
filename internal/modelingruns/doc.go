// Package modelingruns is the modeling run format and what job-runner, which
// takes runs, and the database reader, which serves them, share
// (docs/archive/modeling-runs/spec.md).
//
// The checks on a run's files know nothing of jobs or buckets: they're given
// files they can read at any offset.
package modelingruns

// Package objectstore stores civil-os's files in buckets: it issues signed
// upload and download URLs, records verified uploads in a module's catalog
// table, and keeps every purpose under its own reserved key prefix. See
// docs/archive/object-storage/spec.md.
package objectstore

package main

import (
	"context"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/civil-labs/civil-os/internal/jobs"
)

// retentionBatch is how many operations one retention transaction deletes.
const retentionBatch = 1000

// retentionKind is core.operation_retention: a periodic job that deletes
// operations that ended longer than retention ago, in batches, each its own
// transaction (spec, Operation retention).
func retentionKind(retention, interval time.Duration, batch int) jobs.Kind {
	return jobs.Kind{
		Module:   "core",
		Name:     "operation_retention",
		Interval: interval,
		Run: func(ctx context.Context, job *jobs.Job) (proto.Message, error) {
			// One cutoff for the whole run, so the total stays true.
			var cutoff time.Time
			var total int64
			if err := job.DB.QueryRow(ctx, `
				WITH c AS (SELECT now() - $1::interval AS cutoff)
				SELECT c.cutoff, (SELECT count(*) FROM jobs.operations WHERE ended_at < c.cutoff) FROM c`,
				retention).Scan(&cutoff, &total); err != nil {
				return nil, err
			}
			job.Progress(0, total)
			var done int64
			for {
				tag, err := job.DB.Exec(ctx, `
					DELETE FROM jobs.operations WHERE operation_id IN (
					  SELECT operation_id FROM jobs.operations
					  WHERE ended_at < $1 ORDER BY ended_at LIMIT $2)`,
					cutoff, batch)
				if err != nil {
					return nil, err
				}
				done += tag.RowsAffected()
				job.Progress(done, max(total, done))
				if tag.RowsAffected() < int64(batch) {
					return nil, nil
				}
			}
		},
	}
}

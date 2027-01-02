package health

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Database checks that a database answers, on one connection of its own. On
// the service's pool, a ping would wait behind slow queries, and a busy
// service would look broken.
//
// It isn't a pool of one either. When a database stops answering, pgxpool
// keeps the dead connection's place for up to 15 seconds while it cleans up,
// and the service would look down after its database was back.
type Database struct {
	config *pgx.ConnConfig
	// turn is held by the one Ping using conn.
	turn chan struct{}
	conn *pgx.Conn
}

// NewDatabase returns a Database that connects with config when first pinged.
func NewDatabase(config *pgx.ConnConfig) *Database {
	return &Database{config: config.Copy(), turn: make(chan struct{}, 1)}
}

// Ping returns nil if the database answers before ctx ends.
func (d *Database) Ping(ctx context.Context) error {
	select {
	case d.turn <- struct{}{}:
		defer func() { <-d.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}

	if d.conn != nil {
		if d.conn.Ping(ctx) == nil {
			return nil
		}
		// The connection may be from before a restart, so try a new one.
		d.drop(ctx)
	}
	conn, err := pgx.ConnectConfig(ctx, d.config)
	if err != nil {
		return err
	}
	d.conn = conn
	if err := conn.Ping(ctx); err != nil {
		d.drop(ctx)
		return err
	}
	return nil
}

// Close closes the connection, if there is one.
func (d *Database) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	d.turn <- struct{}{}
	defer func() { <-d.turn }()
	if d.conn != nil {
		d.drop(ctx)
	}
}

func (d *Database) drop(ctx context.Context) {
	_ = d.conn.Close(ctx)
	d.conn = nil
}

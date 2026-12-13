package store

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// forwarderLock is the advisory lock id held by the forwarder leader.
const forwarderLock = 7_310_002

// TryLeadership tries to take the forwarder lock on a dedicated connection.
// On success the caller owns conn and keeps leadership until the connection
// is released or dies; Postgres then frees the lock for another instance.
func (s *Store) TryLeadership(ctx context.Context, instance string) (*pgxpool.Conn, bool, error) {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", forwarderLock).Scan(&ok); err != nil {
		conn.Release()
		return nil, false, err
	}
	if !ok {
		conn.Release()
		return nil, false, nil
	}
	_, err = conn.Exec(ctx, `UPDATE cluster_state SET forwarder_leader = $1,
		leader_since = now(), leader_heartbeat = now()`, instance)
	if err != nil {
		conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", forwarderLock)
		conn.Release()
		return nil, false, err
	}
	return conn, true, nil
}

// Heartbeat confirms leadership over the lock-holding connection.
func (s *Store) Heartbeat(ctx context.Context, conn *pgxpool.Conn, instance string) error {
	_, err := conn.Exec(ctx, `UPDATE cluster_state SET leader_heartbeat = now() WHERE forwarder_leader = $1`, instance)
	return err
}

// ReleaseLeadership frees the lock and returns the connection to the pool.
// If the connection is broken it is destroyed instead, which also frees the lock.
func (s *Store) ReleaseLeadership(conn *pgxpool.Conn) {
	ctx := context.Background()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", forwarderLock); err != nil {
		conn.Conn().Close(ctx)
	}
	conn.Release()
}

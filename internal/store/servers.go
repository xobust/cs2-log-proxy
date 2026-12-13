package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Server is a CS2 game server, identified by its X-Server-Unique-Token (a
// hash of its logaddress_token_secret), which stays the same across
// restarts. Servers are added automatically on their first log, or ahead of
// time by a person.
type Server struct {
	ID          int64      `json:"id"`
	UniqueToken string     `json:"unique_token"`
	Name        string     `json:"name"`
	AutoAdded   bool       `json:"auto_added"`
	CreatedAt   time.Time  `json:"created_at"`
	LastSeen    *time.Time `json:"last_seen"`
	ServerAddr  string     `json:"server_addr"`
	LogCount    int64      `json:"log_count"`
}

// ServerInput is the editable part of a server.
type ServerInput struct {
	UniqueToken string `json:"unique_token"` // only used when adding
	Name        string `json:"name"`
}

const serverColumns = `sv.id, sv.unique_token, sv.name, sv.auto_added, sv.created_at,
	(SELECT max(last_seen) FROM instances WHERE server_id = sv.id),
	coalesce((SELECT server_addr FROM instances WHERE server_id = sv.id ORDER BY last_seen DESC LIMIT 1), ''),
	(SELECT count(*) FROM logs WHERE server_id = sv.id)`

func scanServer(row pgx.Row) (Server, error) {
	var x Server
	err := row.Scan(&x.ID, &x.UniqueToken, &x.Name, &x.AutoAdded, &x.CreatedAt, &x.LastSeen, &x.ServerAddr, &x.LogCount)
	return x, err
}

// ListServers returns all servers, most recently seen first.
func (s *Store) ListServers(ctx context.Context) ([]Server, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+serverColumns+` FROM servers sv ORDER BY 6 DESC NULLS LAST, sv.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Server, error) { return scanServer(r) })
}

// GetServer returns one server.
func (s *Store) GetServer(ctx context.Context, id int64) (Server, error) {
	x, err := scanServer(s.Pool.QueryRow(ctx, `SELECT `+serverColumns+` FROM servers sv WHERE sv.id = $1`, id))
	return x, notFound(err)
}

// CreateServer adds a server before it has sent any logs. It returns
// ErrConflict if a server with that token already exists.
func (s *Store) CreateServer(ctx context.Context, in ServerInput) (Server, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO servers (unique_token, name, auto_added) VALUES ($1, $2, false) RETURNING id`,
		in.UniqueToken, in.Name).Scan(&id)
	if isUniqueViolation(err) {
		return Server{}, ErrConflict
	}
	if err != nil {
		return Server{}, err
	}
	return s.GetServer(ctx, id)
}

// RenameServer sets a server's name.
func (s *Store) RenameServer(ctx context.Context, id int64, name string) (Server, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE servers SET name = $2 WHERE id = $1`, id, name)
	if err != nil {
		return Server{}, err
	}
	if tag.RowsAffected() == 0 {
		return Server{}, ErrNotFound
	}
	return s.GetServer(ctx, id)
}

// DeleteServer removes a server that has never sent logs. Servers with logs
// return ErrConflict: their logs belong to them.
func (s *Store) DeleteServer(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM servers sv WHERE id = $1
			AND NOT EXISTS (SELECT 1 FROM instances WHERE server_id = sv.id)`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.GetServer(ctx, id); err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

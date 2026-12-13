package store

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
)

// LogSummary is a log's metadata and latest game state. A log is one game.
type LogSummary struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	ServerID      int64     `json:"server_id"`
	ServerName    string    `json:"server_name"`
	InstanceToken string    `json:"instance_token"`
	GameMap       string    `json:"game_map"`
	ServerAddr    string    `json:"server_addr"`
	SteamID       string    `json:"steam_id"`
	StartedAt     string    `json:"started_at"`
	StartOffset   int64     `json:"start_offset"`
	LastOffset    int64     `json:"last_offset"`
	GapBytes      int64     `json:"gap_bytes"`
	ChunkCount    int64     `json:"chunk_count"`
	GameState     string    `json:"game_state"`
	TeamCT        string    `json:"team_ct"`
	TeamT         string    `json:"team_t"`
	ScoreCT       int       `json:"score_ct"`
	ScoreT        int       `json:"score_t"`
	CreatedAt     time.Time `json:"created_at"`
	LastActivity  time.Time `json:"last_activity"`
}

// summaryColumns selects a LogSummary from logs l, instances i and servers sv.
const summaryColumns = `l.id, l.name, l.server_id, sv.name, l.instance_token, l.game_map, i.server_addr, i.steam_id, l.started_at,
	l.start_offset, l.last_offset, l.gap_bytes, l.chunk_count, l.game_state, l.team_ct, l.team_t,
	l.score_ct, l.score_t, l.created_at, l.last_activity`

func scanSummary(row pgx.Row) (LogSummary, error) {
	var l LogSummary
	err := row.Scan(&l.ID, &l.Name, &l.ServerID, &l.ServerName, &l.InstanceToken, &l.GameMap, &l.ServerAddr, &l.SteamID, &l.StartedAt,
		&l.StartOffset, &l.LastOffset, &l.GapBytes, &l.ChunkCount, &l.GameState, &l.TeamCT, &l.TeamT,
		&l.ScoreCT, &l.ScoreT, &l.CreatedAt, &l.LastActivity)
	return l, err
}

// summaryFrom joins what summaryColumns needs.
const summaryFrom = ` FROM logs l JOIN instances i ON i.token = l.instance_token JOIN servers sv ON sv.id = l.server_id `

func collectSummaries(rows pgx.Rows) ([]LogSummary, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LogSummary, error) { return scanSummary(r) })
}

// ListLogs returns the most recently active logs.
func (s *Store) ListLogs(ctx context.Context, limit int) ([]LogSummary, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+summaryColumns+summaryFrom+`
		ORDER BY l.last_activity DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return collectSummaries(rows)
}

// InstanceLogs returns the logs one server process (instance token) sent, in
// creation order.
func (s *Store) InstanceLogs(ctx context.Context, token string) ([]LogSummary, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+summaryColumns+summaryFrom+`
		WHERE l.instance_token = $1 ORDER BY l.id`, token)
	if err != nil {
		return nil, err
	}
	return collectSummaries(rows)
}

// ServerLogs returns a server's logs, newest first.
func (s *Store) ServerLogs(ctx context.Context, serverID int64, limit int) ([]LogSummary, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+summaryColumns+summaryFrom+`
		WHERE l.server_id = $1 ORDER BY l.id DESC LIMIT $2`, serverID, limit)
	if err != nil {
		return nil, err
	}
	return collectSummaries(rows)
}

// RenameLog sets a game's name and tells live clients.
func (s *Store) RenameLog(ctx context.Context, id int64, name string) (LogSummary, error) {
	var l LogSummary
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var err error
		l, err = scanSummary(tx.QueryRow(ctx, `
			UPDATE logs l SET name = $2 FROM instances i, servers sv
			WHERE l.id = $1 AND i.token = l.instance_token AND sv.id = l.server_id
			RETURNING `+summaryColumns, id, name))
		if err != nil {
			return notFound(err)
		}
		payload, err := json.Marshal(Event{Type: "log_renamed", Log: l})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "SELECT pg_notify($1, $2)", EventChannel, string(payload))
		return err
	})
	return l, err
}

// GetLog returns one log's summary.
func (s *Store) GetLog(ctx context.Context, id int64) (LogSummary, error) {
	l, err := scanSummary(s.Pool.QueryRow(ctx, `SELECT `+summaryColumns+summaryFrom+`WHERE l.id = $1`, id))
	return l, notFound(err)
}

// WriteRaw streams a log's bytes from offset `from` to w, chunk by chunk.
func (s *Store) WriteRaw(ctx context.Context, id, from int64, w io.Writer) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT begin_offset, data FROM chunks
		WHERE log_id = $1 AND end_offset > $2 ORDER BY begin_offset`, id, from)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var begin int64
		var data []byte
		if err := rows.Scan(&begin, &data); err != nil {
			return err
		}
		if from > begin {
			data = data[from-begin:]
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ChunkText returns the stored chunk of a log starting at begin.
func (s *Store) ChunkText(ctx context.Context, logID, begin int64) ([]byte, error) {
	var data []byte
	err := s.Pool.QueryRow(ctx, `SELECT data FROM chunks WHERE log_id = $1 AND begin_offset = $2`,
		logID, begin).Scan(&data)
	return data, notFound(err)
}

// Stats are cluster-wide counters for the dashboard.
type Stats struct {
	TotalLogs       int64      `json:"total_logs"`
	ActiveLogs      int64      `json:"active_logs"`
	ActiveServers   int64      `json:"active_servers"`
	ChunksPerMinute int64      `json:"chunks_per_minute"`
	BytesPerMinute  int64      `json:"bytes_per_minute"`
	TotalBytes      int64      `json:"total_bytes"`
	Leader          string     `json:"forwarder_leader"`
	LeaderSince     *time.Time `json:"leader_since"`
	LeaderHeartbeat *time.Time `json:"leader_heartbeat"`
}

// Stats computes dashboard counters. Active means seen in the last 5 minutes.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.Pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM logs),
			(SELECT count(*) FROM logs WHERE last_activity > now() - interval '5 minutes'),
			(SELECT count(DISTINCT server_id) FROM instances WHERE last_seen > now() - interval '5 minutes'),
			(SELECT count(*) FROM chunks WHERE received_at > now() - interval '1 minute'),
			(SELECT coalesce(sum(end_offset - begin_offset), 0) FROM chunks WHERE received_at > now() - interval '1 minute'),
			(SELECT coalesce(sum(last_offset - start_offset), 0) FROM logs),
			c.forwarder_leader, c.leader_since, c.leader_heartbeat
		FROM cluster_state c`).Scan(&st.TotalLogs, &st.ActiveLogs, &st.ActiveServers,
		&st.ChunksPerMinute, &st.BytesPerMinute, &st.TotalBytes, &st.Leader, &st.LeaderSince, &st.LeaderHeartbeat)
	return st, err
}

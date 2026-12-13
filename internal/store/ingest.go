package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"cs2-log-proxy/internal/cs2"
	"cs2-log-proxy/internal/ingest"
)

// EventChannel is the Postgres NOTIFY channel for live events.
const EventChannel = "cs2_events"

// Event is published (via NOTIFY, on commit) whenever a log changes.
type Event struct {
	Type  string     `json:"type"` // "log_created" or "chunk"
	Log   LogSummary `json:"log"`
	Begin int64      `json:"begin"`
	End   int64      `json:"end"`
}

// IngestResult reports what happened to a chunk.
type IngestResult struct {
	Action ingest.Action
	LogID  int64
	Gap    int64
}

// Ingest stores a chunk in a single transaction and returns only after commit,
// so a successful return means the chunk is durable.
//
// Concurrency: the first statement takes a row lock on the sending instance
// (X-Server-Instance-Token) that is held until commit. Requests from the same
// CS2 server process are therefore serialised across all proxy instances,
// while different servers proceed in parallel.
func (s *Store) Ingest(ctx context.Context, h cs2.ChunkHeaders, data []byte) (IngestResult, error) {
	var res IngestResult
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		serverID, now, err := lockInstance(ctx, tx, h)
		if err != nil {
			return fmt.Errorf("lock instance: %w", err)
		}

		rows, err := tx.Query(ctx, `
			SELECT id, game_map, last_offset, last_activity FROM logs
			WHERE instance_token = $1 ORDER BY last_activity DESC, id DESC LIMIT 5`, h.InstanceToken)
		if err != nil {
			return err
		}
		logs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ingest.LogState, error) {
			var l ingest.LogState
			err := r.Scan(&l.ID, &l.GameMap, &l.LastOffset, &l.LastActivity)
			return l, err
		})
		if err != nil {
			return err
		}

		read := func(logID, from, to int64) ([]byte, error) { return readRange(ctx, tx, logID, from, to) }
		d, err := ingest.Decide(now, h.GameMap, h.BeginOffset, data, logs, read)
		if err != nil {
			return err
		}
		res = IngestResult{Action: d.Action, LogID: d.LogID, Gap: d.Gap}

		eventType := "chunk"
		switch d.Action {
		case ingest.Duplicate:
			return nil
		case ingest.NewLog:
			eventType = "log_created"
			err = tx.QueryRow(ctx, `
				INSERT INTO logs (instance_token, server_id, game_map, started_at, start_offset, last_offset)
				VALUES ($1, $2, $3, $4, $5, $5) RETURNING id`,
				h.InstanceToken, serverID, h.GameMap, h.Timestamp, d.Begin).Scan(&res.LogID)
			if err != nil {
				return fmt.Errorf("create log: %w", err)
			}
		}

		end := d.Begin + int64(len(d.Data))
		_, err = tx.Exec(ctx, `
			INSERT INTO chunks (log_id, begin_offset, end_offset, data, cs2_time, game_state,
				team_ct, team_t, score_ct, score_t, tick_start, tick_end)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			res.LogID, d.Begin, end, d.Data, h.Timestamp, h.GameState,
			h.TeamCT, h.TeamT, h.ScoreCT, h.ScoreT, h.TickStart, h.TickEnd)
		if err != nil {
			return fmt.Errorf("insert chunk: %w", err)
		}

		row := tx.QueryRow(ctx, `
			UPDATE logs l SET
				last_offset = $2, gap_bytes = gap_bytes + $3, chunk_count = chunk_count + 1,
				game_state = $4, team_ct = $5, team_t = $6, score_ct = $7, score_t = $8,
				last_activity = now()
			FROM instances i, servers sv WHERE l.id = $1 AND i.token = l.instance_token AND sv.id = l.server_id
			RETURNING `+summaryColumns,
			res.LogID, end, d.Gap, h.GameState, h.TeamCT, h.TeamT, h.ScoreCT, h.ScoreT)
		summary, err := scanSummary(row)
		if err != nil {
			return fmt.Errorf("update log: %w", err)
		}

		payload, err := json.Marshal(Event{Type: eventType, Log: summary, Begin: d.Begin, End: end})
		if err != nil {
			return err
		}
		// NOTIFY is transactional: listeners only see it if the commit succeeds.
		_, err = tx.Exec(ctx, "SELECT pg_notify($1, $2)", EventChannel, string(payload))
		return err
	})
	return res, err
}

// ServerKey is the servers.unique_token an instance belongs to. Without an
// X-Server-Unique-Token the instance is its own server.
func ServerKey(h cs2.ChunkHeaders) string {
	if h.UniqueToken != "" {
		return h.UniqueToken
	}
	return "instance:" + h.InstanceToken
}

// lockInstance updates (or creates) the sending instance's row, locking it
// until commit, and returns the server it belongs to.
func lockInstance(ctx context.Context, tx pgx.Tx, h cs2.ChunkHeaders) (serverID int64, now time.Time, err error) {
	err = tx.QueryRow(ctx, `
		UPDATE instances SET steam_id = $2, server_addr = $3, last_seen = now()
		WHERE token = $1 RETURNING server_id, now()`,
		h.InstanceToken, h.SteamID, h.ServerAddr).Scan(&serverID, &now)
	if err != pgx.ErrNoRows {
		return serverID, now, err
	}
	// First chunk from this instance: find or auto-add its server. The
	// servers row is only touched here, so instances that share a server
	// don't serialise on it.
	err = tx.QueryRow(ctx, `
		INSERT INTO servers (unique_token) VALUES ($1)
		ON CONFLICT (unique_token) DO UPDATE SET unique_token = EXCLUDED.unique_token
		RETURNING id`, ServerKey(h)).Scan(&serverID)
	if err != nil {
		return 0, now, err
	}
	// A concurrent first chunk may have inserted the row; ON CONFLICT then
	// waits for it and takes the lock.
	err = tx.QueryRow(ctx, `
		INSERT INTO instances (token, server_id, unique_token, steam_id, server_addr)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (token) DO UPDATE SET last_seen = now()
		RETURNING server_id, now()`,
		h.InstanceToken, serverID, h.UniqueToken, h.SteamID, h.ServerAddr).Scan(&serverID, &now)
	return serverID, now, err
}

// readRange returns the stored bytes of a log in [from, to), stopping at the
// first missing byte.
func readRange(ctx context.Context, q pgx.Tx, logID, from, to int64) ([]byte, error) {
	rows, err := q.Query(ctx, `
		SELECT begin_offset, data FROM chunks
		WHERE log_id = $1 AND end_offset > $2 AND begin_offset < $3
		ORDER BY begin_offset`, logID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]byte, 0, to-from)
	pos := from
	for rows.Next() {
		var begin int64
		var data []byte
		if err := rows.Scan(&begin, &data); err != nil {
			return nil, err
		}
		if begin > pos {
			break // hole in stored data
		}
		start := pos - begin
		stop := min(int64(len(data)), to-begin)
		if start < stop {
			out = append(out, data[start:stop]...)
			pos = begin + stop
		}
	}
	return out, rows.Err()
}

package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"cs2-log-proxy/internal/cs2"
)

// Receiver is a downstream endpoint logs are forwarded to.
type Receiver struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	DelaySeconds int       `json:"delay_seconds"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	// Status, filled by ListReceivers.
	PendingLogs int64      `json:"pending_logs"`
	LagBytes    int64      `json:"lag_bytes"`
	LastError   string     `json:"last_error"`
	LastForward *time.Time `json:"last_forward"`
}

// ReceiverInput is the editable part of a receiver.
type ReceiverInput struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	DelaySeconds int    `json:"delay_seconds"`
	Enabled      *bool  `json:"enabled"`
}

// ForwardWindow bounds which logs are forwarded: logs idle for longer are not
// picked up by a receiver that falls behind.
const ForwardWindow = "24 hours"

// ListReceivers returns all receivers with their forwarding lag.
func (s *Store) ListReceivers(ctx context.Context) ([]Receiver, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT r.id, r.name, r.url, r.delay_seconds, r.enabled, r.created_at,
			count(l.id) FILTER (WHERE coalesce(c.position, l.start_offset) < l.last_offset),
			coalesce(sum(l.last_offset - coalesce(c.position, l.start_offset)), 0),
			coalesce((SELECT last_error FROM receiver_cursors WHERE receiver_id = r.id AND last_error <> ''
				ORDER BY updated_at DESC LIMIT 1), ''),
			(SELECT max(updated_at) FROM receiver_cursors WHERE receiver_id = r.id AND last_error = '')
		FROM receivers r
		LEFT JOIN logs l ON l.created_at >= r.created_at AND l.last_activity > now() - interval '`+ForwardWindow+`'
		LEFT JOIN receiver_cursors c ON c.receiver_id = r.id AND c.log_id = l.id
		GROUP BY r.id ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Receiver, error) {
		var x Receiver
		err := r.Scan(&x.ID, &x.Name, &x.URL, &x.DelaySeconds, &x.Enabled, &x.CreatedAt,
			&x.PendingLogs, &x.LagBytes, &x.LastError, &x.LastForward)
		return x, err
	})
}

// CreateReceiver adds a receiver. It forwards logs created from now on.
func (s *Store) CreateReceiver(ctx context.Context, in ReceiverInput) (Receiver, error) {
	enabled := in.Enabled == nil || *in.Enabled
	var r Receiver
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO receivers (name, url, delay_seconds, enabled) VALUES ($1, $2, $3, $4)
		RETURNING id, name, url, delay_seconds, enabled, created_at`,
		in.Name, in.URL, in.DelaySeconds, enabled).
		Scan(&r.ID, &r.Name, &r.URL, &r.DelaySeconds, &r.Enabled, &r.CreatedAt)
	return r, err
}

// UpdateReceiver replaces a receiver's editable fields.
func (s *Store) UpdateReceiver(ctx context.Context, id int64, in ReceiverInput) (Receiver, error) {
	enabled := in.Enabled == nil || *in.Enabled
	var r Receiver
	err := s.Pool.QueryRow(ctx, `
		UPDATE receivers SET name = $2, url = $3, delay_seconds = $4, enabled = $5 WHERE id = $1
		RETURNING id, name, url, delay_seconds, enabled, created_at`,
		id, in.Name, in.URL, in.DelaySeconds, enabled).
		Scan(&r.ID, &r.Name, &r.URL, &r.DelaySeconds, &r.Enabled, &r.CreatedAt)
	return r, notFound(err)
}

// DeleteReceiver removes a receiver and its cursors.
func (s *Store) DeleteReceiver(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM receivers WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ForwardTask is a (receiver, server) pair with logs left to send. A
// server's logs are forwarded one at a time, oldest first, because receivers
// identify logs by server token and expect them in order.
type ForwardTask struct {
	ReceiverID   int64
	URL          string
	DelaySeconds int
	ServerToken  string
}

// pendingJoin selects logs a receiver r is behind on.
const pendingJoin = `
	JOIN logs l ON l.created_at >= r.created_at AND l.last_activity > now() - interval '` + ForwardWindow + `'
	LEFT JOIN receiver_cursors c ON c.receiver_id = r.id AND c.log_id = l.id
	WHERE r.enabled AND coalesce(c.position, l.start_offset) < l.last_offset`

// PendingForwards lists (receiver, server) pairs with bytes left to send.
func (s *Store) PendingForwards(ctx context.Context) ([]ForwardTask, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT DISTINCT r.id, r.url, r.delay_seconds, l.server_token
		FROM receivers r`+pendingJoin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ForwardTask, error) {
		var t ForwardTask
		err := r.Scan(&t.ReceiverID, &t.URL, &t.DelaySeconds, &t.ServerToken)
		return t, err
	})
}

// NextForwardLog returns the oldest log of a server that a receiver is behind
// on, with the receiver's current cursor in it.
func (s *Store) NextForwardLog(ctx context.Context, receiverID int64, token string) (logID, position int64, ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT l.id, coalesce(c.position, l.start_offset)
		FROM receivers r`+pendingJoin+` AND r.id = $1 AND l.server_token = $2
		ORDER BY l.id LIMIT 1`, receiverID, token).Scan(&logID, &position)
	if err == pgx.ErrNoRows {
		return 0, 0, false, nil
	}
	return logID, position, err == nil, err
}

// OutChunk is a stored chunk ready to be forwarded with its original headers.
type OutChunk struct {
	Headers cs2.ChunkHeaders
	Data    []byte
}

// ChunksToForward returns up to limit chunks of a log after position whose
// delay has elapsed.
func (s *Store) ChunksToForward(ctx context.Context, logID, position int64, delaySeconds, limit int) ([]OutChunk, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT c.begin_offset, c.end_offset, c.data, c.cs2_time, c.game_state, c.team_ct, c.team_t,
			c.score_ct, c.score_t, c.tick_start, c.tick_end,
			l.game_map, l.server_token, s.unique_token, s.steam_id, s.server_addr
		FROM chunks c JOIN logs l ON l.id = c.log_id JOIN servers s ON s.token = l.server_token
		WHERE c.log_id = $1 AND c.begin_offset >= $2
			AND c.received_at <= now() - make_interval(secs => $3)
		ORDER BY c.begin_offset LIMIT $4`, logID, position, delaySeconds, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (OutChunk, error) {
		var c OutChunk
		h := &c.Headers
		err := r.Scan(&h.BeginOffset, &h.EndOffset, &c.Data, &h.Timestamp, &h.GameState, &h.TeamCT, &h.TeamT,
			&h.ScoreCT, &h.ScoreT, &h.TickStart, &h.TickEnd,
			&h.GameMap, &h.InstanceToken, &h.UniqueToken, &h.SteamID, &h.ServerAddr)
		return c, err
	})
}

// AdvanceCursor moves a receiver's cursor from `from` to `to`. It is a
// compare-and-set: it reports false if another worker moved the cursor, which
// means this worker is stale and must stop.
func (s *Store) AdvanceCursor(ctx context.Context, receiverID, logID, from, to int64) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE receiver_cursors SET position = $4, last_error = '', updated_at = now()
		WHERE receiver_id = $1 AND log_id = $2 AND position = $3`,
		receiverID, logID, from, to)
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, err
	}
	// No cursor yet: create one, but only if we started at the log's beginning.
	tag, err = s.Pool.Exec(ctx, `
		INSERT INTO receiver_cursors (receiver_id, log_id, position)
		SELECT $1, $2, $4 FROM logs WHERE id = $2 AND start_offset = $3
		ON CONFLICT (receiver_id, log_id) DO NOTHING`,
		receiverID, logID, from, to)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RecordForwardError stores the latest error for a (receiver, log) pair.
func (s *Store) RecordForwardError(ctx context.Context, receiverID, logID, position int64, msg string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO receiver_cursors (receiver_id, log_id, position, last_error)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (receiver_id, log_id) DO UPDATE SET last_error = $4, updated_at = now()`,
		receiverID, logID, position, msg)
	return err
}

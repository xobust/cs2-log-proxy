package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"cs2-log-proxy/internal/cs2"
)

// Receiver modes: which games a receiver gets automatically. Games added to
// a receiver by hand are forwarded in every mode.
const (
	ModeAll     = "all"     // every game that starts after the receiver was added
	ModeServers = "servers" // games from chosen servers, starting after each was chosen
	ModeManual  = "manual"  // only games added by hand
)

// Receiver is a downstream endpoint logs are forwarded to.
type Receiver struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	DelaySeconds int       `json:"delay_seconds"`
	Enabled      bool      `json:"enabled"`
	Mode         string    `json:"mode"`
	ServerIDs    []int64   `json:"server_ids"`
	CreatedAt    time.Time `json:"created_at"`
	// Status, filled by ListReceivers.
	ManualLogs  int64      `json:"manual_logs"`
	PendingLogs int64      `json:"pending_logs"`
	LagBytes    int64      `json:"lag_bytes"`
	LastError   string     `json:"last_error"`
	LastForward *time.Time `json:"last_forward"`
}

// ReceiverInput is the editable part of a receiver.
type ReceiverInput struct {
	Name         string  `json:"name"`
	URL          string  `json:"url"`
	DelaySeconds int     `json:"delay_seconds"`
	Enabled      *bool   `json:"enabled"`
	Mode         string  `json:"mode"`
	ServerIDs    []int64 `json:"server_ids"`
}

// ForwardWindow bounds which logs are forwarded automatically: logs idle for
// longer are not picked up by a receiver that falls behind. Games added by
// hand are always forwarded.
const ForwardWindow = "24 hours"

// autoSubscribed is true when receiver r gets log l because of its mode.
const autoSubscribed = `(l.last_activity > now() - interval '` + ForwardWindow + `' AND (
		(r.mode = 'all' AND l.created_at >= r.created_at)
		OR (r.mode = 'servers' AND EXISTS (SELECT 1 FROM receiver_servers rs
			WHERE rs.receiver_id = r.id AND rs.server_id = l.server_id AND l.created_at >= rs.created_at))))`

// manualSubscribed is true when log l was added to receiver r by hand.
const manualSubscribed = `EXISTS (SELECT 1 FROM receiver_logs rl WHERE rl.receiver_id = r.id AND rl.log_id = l.id)`

// subscribed is true when receiver r should get log l.
const subscribed = `(` + autoSubscribed + ` OR ` + manualSubscribed + `)`

const receiverColumns = `r.id, r.name, r.url, r.delay_seconds, r.enabled, r.mode,
	coalesce((SELECT array_agg(server_id ORDER BY server_id) FROM receiver_servers WHERE receiver_id = r.id), '{}'),
	r.created_at`

// ListReceivers returns all receivers with their forwarding lag.
func (s *Store) ListReceivers(ctx context.Context) ([]Receiver, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT `+receiverColumns+`,
			(SELECT count(*) FROM receiver_logs WHERE receiver_id = r.id),
			count(l.id) FILTER (WHERE coalesce(c.position, l.start_offset) < l.last_offset),
			coalesce(sum(l.last_offset - coalesce(c.position, l.start_offset)), 0),
			coalesce((SELECT last_error FROM receiver_cursors WHERE receiver_id = r.id AND last_error <> ''
				ORDER BY updated_at DESC LIMIT 1), ''),
			(SELECT max(updated_at) FROM receiver_cursors WHERE receiver_id = r.id AND last_error = '')
		FROM receivers r
		LEFT JOIN logs l ON `+subscribed+`
		LEFT JOIN receiver_cursors c ON c.receiver_id = r.id AND c.log_id = l.id
		GROUP BY r.id ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Receiver, error) {
		var x Receiver
		err := r.Scan(&x.ID, &x.Name, &x.URL, &x.DelaySeconds, &x.Enabled, &x.Mode, &x.ServerIDs, &x.CreatedAt,
			&x.ManualLogs, &x.PendingLogs, &x.LagBytes, &x.LastError, &x.LastForward)
		return x, err
	})
}

func (s *Store) getReceiver(ctx context.Context, q pgx.Tx, id int64) (Receiver, error) {
	var x Receiver
	err := q.QueryRow(ctx, `SELECT `+receiverColumns+` FROM receivers r WHERE r.id = $1`, id).
		Scan(&x.ID, &x.Name, &x.URL, &x.DelaySeconds, &x.Enabled, &x.Mode, &x.ServerIDs, &x.CreatedAt)
	return x, notFound(err)
}

// setReceiverServers makes the receiver's server filter exactly ids. Servers
// already in the filter keep their original created_at, so they don't lose
// games they were already getting.
func setReceiverServers(ctx context.Context, tx pgx.Tx, receiverID int64, ids []int64) error {
	if ids == nil {
		ids = []int64{}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM receiver_servers WHERE receiver_id = $1 AND server_id <> ALL($2)`,
		receiverID, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO receiver_servers (receiver_id, server_id)
		SELECT $1, id FROM servers WHERE id = ANY($2)
		ON CONFLICT DO NOTHING`, receiverID, ids)
	return err
}

// CreateReceiver adds a receiver. It forwards logs created from now on.
func (s *Store) CreateReceiver(ctx context.Context, in ReceiverInput) (Receiver, error) {
	enabled := in.Enabled == nil || *in.Enabled
	if in.Mode == "" {
		in.Mode = ModeAll
	}
	var r Receiver
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, `
			INSERT INTO receivers (name, url, delay_seconds, enabled, mode) VALUES ($1, $2, $3, $4, $5)
			RETURNING id`, in.Name, in.URL, in.DelaySeconds, enabled, in.Mode).Scan(&id)
		if err != nil {
			return err
		}
		if err := setReceiverServers(ctx, tx, id, in.ServerIDs); err != nil {
			return err
		}
		r, err = s.getReceiver(ctx, tx, id)
		return err
	})
	return r, err
}

// UpdateReceiver replaces a receiver's editable fields.
func (s *Store) UpdateReceiver(ctx context.Context, id int64, in ReceiverInput) (Receiver, error) {
	enabled := in.Enabled == nil || *in.Enabled
	if in.Mode == "" {
		in.Mode = ModeAll
	}
	var r Receiver
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE receivers SET name = $2, url = $3, delay_seconds = $4, enabled = $5, mode = $6 WHERE id = $1`,
			id, in.Name, in.URL, in.DelaySeconds, enabled, in.Mode)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err := setReceiverServers(ctx, tx, id, in.ServerIDs); err != nil {
			return err
		}
		r, err = s.getReceiver(ctx, tx, id)
		return err
	})
	return r, err
}

// DeleteReceiver removes a receiver and its cursors.
func (s *Store) DeleteReceiver(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM receivers WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// LogReceiver is a receiver's relation to one game.
type LogReceiver struct {
	ReceiverID int64  `json:"receiver_id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Mode       string `json:"mode"`
	Auto       bool   `json:"auto"`   // gets the game because of its mode
	Manual     bool   `json:"manual"` // the game was added by hand
	Position   *int64 `json:"position"`
	LastError  string `json:"last_error"`
}

// LogReceivers lists every receiver and whether it gets a game.
func (s *Store) LogReceivers(ctx context.Context, logID int64) ([]LogReceiver, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT r.id, r.name, r.enabled, r.mode, `+autoSubscribed+`, `+manualSubscribed+`,
			c.position, coalesce(c.last_error, '')
		FROM receivers r JOIN logs l ON l.id = $1
		LEFT JOIN receiver_cursors c ON c.receiver_id = r.id AND c.log_id = l.id
		ORDER BY r.id`, logID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LogReceiver, error) {
		var x LogReceiver
		err := r.Scan(&x.ReceiverID, &x.Name, &x.Enabled, &x.Mode, &x.Auto, &x.Manual, &x.Position, &x.LastError)
		return x, err
	})
}

// AddLogToReceiver forwards a game to a receiver regardless of its mode,
// from the beginning of the game (or where it left off).
func (s *Store) AddLogToReceiver(ctx context.Context, receiverID, logID int64) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO receiver_logs (receiver_id, log_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		receiverID, logID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign key: no such receiver or log
		return ErrNotFound
	}
	return err
}

// RemoveLogFromReceiver undoes AddLogToReceiver. The receiver keeps getting
// the game if its mode covers it.
func (s *Store) RemoveLogFromReceiver(ctx context.Context, receiverID, logID int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM receiver_logs WHERE receiver_id = $1 AND log_id = $2`, receiverID, logID)
	return err
}

// ForwardTask is a (receiver, instance) pair with logs left to send. An
// instance's logs are forwarded one at a time, oldest first, because
// receivers identify logs by instance token and expect them in order.
type ForwardTask struct {
	ReceiverID    int64
	URL           string
	DelaySeconds  int
	InstanceToken string
}

// pendingJoin selects logs a receiver r is behind on.
const pendingJoin = `
	JOIN logs l ON ` + subscribed + `
	LEFT JOIN receiver_cursors c ON c.receiver_id = r.id AND c.log_id = l.id
	WHERE r.enabled AND coalesce(c.position, l.start_offset) < l.last_offset`

// PendingForwards lists (receiver, server) pairs with bytes left to send.
func (s *Store) PendingForwards(ctx context.Context) ([]ForwardTask, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT DISTINCT r.id, r.url, r.delay_seconds, l.instance_token
		FROM receivers r`+pendingJoin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ForwardTask, error) {
		var t ForwardTask
		err := r.Scan(&t.ReceiverID, &t.URL, &t.DelaySeconds, &t.InstanceToken)
		return t, err
	})
}

// NextForwardLog returns the oldest log of a server that a receiver is behind
// on, with the receiver's current cursor in it.
func (s *Store) NextForwardLog(ctx context.Context, receiverID int64, token string) (logID, position int64, ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT l.id, coalesce(c.position, l.start_offset)
		FROM receivers r`+pendingJoin+` AND r.id = $1 AND l.instance_token = $2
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
			l.game_map, l.instance_token, i.unique_token, i.steam_id, i.server_addr
		FROM chunks c JOIN logs l ON l.id = c.log_id JOIN instances i ON i.token = l.instance_token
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

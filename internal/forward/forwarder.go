// Package forward sends stored logs to downstream receivers.
//
// Exactly one proxy instance (the leader, chosen by a Postgres advisory lock)
// runs forwarding. Each (receiver, log) pair has a cursor in Postgres that only
// advances after the receiver acknowledges a chunk, so delivery resumes where
// it stopped after any crash or failover. Delivery is at-least-once: a chunk
// may be resent if an instance dies after sending but before saving the
// cursor, which CS2 receivers already handle because CS2 itself retries.
package forward

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"cs2-log-proxy/internal/store"
)

// Config tunes the forwarder.
type Config struct {
	Instance     string
	PollInterval time.Duration // how often to look for new work
	ElectEvery   time.Duration // how often a follower tries to become leader
	Timeout      time.Duration // per request to a receiver
	MaxBackoff   time.Duration
}

// Forwarder runs leader election and the forwarding workers.
type Forwarder struct {
	store  *store.Store
	cfg    Config
	client *http.Client

	mu      sync.Mutex
	workers map[key]bool
	retry   map[key]retryState
	leader  bool
}

type key struct {
	receiver int64
	server   string
}

// retryState delays the next attempt for a pair after a failed send.
type retryState struct {
	next    time.Time
	backoff time.Duration
}

const minBackoff = 250 * time.Millisecond

// New creates a forwarder.
func New(s *store.Store, cfg Config) *Forwarder {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	if cfg.ElectEvery == 0 {
		cfg.ElectEvery = 2 * time.Second
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.MaxBackoff == 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	return &Forwarder{
		store:   s,
		cfg:     cfg,
		client:  &http.Client{Timeout: cfg.Timeout},
		workers: map[key]bool{},
		retry:   map[key]retryState{},
	}
}

// IsLeader reports whether this instance currently runs forwarding.
func (f *Forwarder) IsLeader() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.leader
}

// Run campaigns for leadership until ctx is cancelled.
func (f *Forwarder) Run(ctx context.Context) {
	for ctx.Err() == nil {
		conn, ok, err := f.store.TryLeadership(ctx, f.cfg.Instance)
		if err != nil && ctx.Err() == nil {
			slog.Warn("leader election failed", "err", err)
		}
		if ok {
			slog.Info("became forwarder leader")
			f.lead(ctx, conn)
			f.store.ReleaseLeadership(conn)
			slog.Info("gave up forwarder leadership")
		}
		select {
		case <-ctx.Done():
		case <-time.After(f.cfg.ElectEvery):
		}
	}
}

// lead runs workers while leadership holds. Leadership is lost when the lock
// connection fails a heartbeat; workers are then cancelled.
func (f *Forwarder) lead(parent context.Context, conn *pgxpool.Conn) {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	f.mu.Lock()
	f.leader = true
	f.mu.Unlock()
	defer func() {
		cancel()
		wg.Wait()
		f.mu.Lock()
		f.leader = false
		f.mu.Unlock()
	}()

	heartbeat := time.NewTicker(2 * time.Second)
	defer heartbeat.Stop()
	poll := time.NewTicker(f.cfg.PollInterval)
	defer poll.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			hctx, hcancel := context.WithTimeout(ctx, 3*time.Second)
			err := f.store.Heartbeat(hctx, conn, f.cfg.Instance)
			hcancel()
			if err != nil {
				slog.Warn("lost forwarder leadership", "err", err)
				return
			}
		case <-poll.C:
			tasks, err := f.store.PendingForwards(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("list pending forwards", "err", err)
				}
				continue
			}
			for _, t := range tasks {
				k := key{t.ReceiverID, t.InstanceToken}
				f.mu.Lock()
				busy := f.workers[k] || time.Now().Before(f.retry[k].next)
				if !busy {
					f.workers[k] = true
				}
				f.mu.Unlock()
				if busy {
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() {
						f.mu.Lock()
						delete(f.workers, k)
						f.mu.Unlock()
					}()
					f.drain(ctx, t)
				}()
			}
		}
	}
}

// drain sends a server's pending logs to one receiver, oldest log first,
// until it is caught up (respecting the receiver's delay), a send fails, or
// ctx ends. It always starts from the cursor stored in Postgres.
func (f *Forwarder) drain(ctx context.Context, t store.ForwardTask) {
	k := key{t.ReceiverID, t.InstanceToken}
	for ctx.Err() == nil {
		logID, pos, ok, err := f.store.NextForwardLog(ctx, t.ReceiverID, t.InstanceToken)
		if err != nil || !ok {
			if err != nil && ctx.Err() == nil {
				slog.Warn("find log to forward", "server", t.InstanceToken, "err", err)
			}
			return
		}
		chunks, err := f.store.ChunksToForward(ctx, logID, pos, t.DelaySeconds, 50)
		if err != nil {
			slog.Warn("load chunks to forward", "log", logID, "err", err)
			return
		}
		if len(chunks) == 0 {
			return // delay not yet elapsed; the poller restarts us
		}
		for _, c := range chunks {
			if err := f.send(ctx, t.URL, c); err != nil {
				if ctx.Err() != nil {
					return
				}
				slog.Warn("forward failed", "receiver", t.ReceiverID, "log", logID, "offset", pos, "err", err)
				_ = f.store.RecordForwardError(ctx, t.ReceiverID, logID, pos, err.Error())
				f.mu.Lock()
				r := f.retry[k]
				r.backoff = min(max(r.backoff*2, minBackoff), f.cfg.MaxBackoff)
				r.next = time.Now().Add(r.backoff)
				f.retry[k] = r
				f.mu.Unlock()
				return // retried from the stored cursor after the backoff
			}
			f.mu.Lock()
			delete(f.retry, k)
			f.mu.Unlock()
			ok, err := f.store.AdvanceCursor(ctx, t.ReceiverID, logID, pos, c.Headers.EndOffset)
			if err != nil {
				slog.Warn("advance cursor", "err", err)
				return
			}
			if !ok {
				slog.Warn("cursor moved by another worker, stopping", "receiver", t.ReceiverID, "log", logID)
				return
			}
			pos = c.Headers.EndOffset
		}
	}
}

func (f *Forwarder) send(ctx context.Context, url string, c store.OutChunk) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(c.Data))
	if err != nil {
		return err
	}
	c.Headers.Apply(req.Header)
	req.Header.Set("Content-Type", "text/plain")
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("receiver returned %s", resp.Status)
	}
	return nil
}

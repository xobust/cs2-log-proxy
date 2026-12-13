package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"cs2-log-proxy/internal/cs2"
)

// Config controls a simulation run.
type Config struct {
	Target        string        // ingest URL, e.g. http://localhost:8080/ingest
	Servers       int           // simulated CS2 servers
	Matches       int           // matches per server, played back to back
	MatchDuration time.Duration // wall-clock length of each match
	LinesPerSec   float64       // log lines per server per second
	Flush         time.Duration // how often a server sends buffered lines
	MaxChunk      int           // max bytes per POST
	Timeout       time.Duration // per-request timeout
	LostAck       float64       // probability a successful send is treated as failed (retry with more data)
	DrainTimeout  time.Duration // give up delivering a match's tail after this long
	UniqueToken   string        // X-Server-Unique-Token prefix; server i sends "<prefix>-<i>"
	OutDir        string        // where sources and manifest.json are written
	Seed          uint64
}

// Manifest records what was sent, for the verifier.
type Manifest struct {
	StartedAt time.Time        `json:"started_at"`
	Servers   []ManifestServer `json:"servers"`
	Stats     Stats            `json:"stats"`
}

// ManifestServer is one simulated server and its matches.
type ManifestServer struct {
	Token   string          `json:"token"`
	Matches []ManifestMatch `json:"matches"`
}

// ManifestMatch is one match: its source file and whether it was fully delivered.
type ManifestMatch struct {
	File      string `json:"file"`
	Map       string `json:"map"`
	Bytes     int    `json:"bytes"`
	Delivered bool   `json:"delivered"`
}

// Stats are counters for a run.
type Stats struct {
	Requests  int64 `json:"requests"`
	Failures  int64 `json:"failures"`
	LostAcks  int64 `json:"lost_acks"`
	Bytes     int64 `json:"bytes"`
	Undeliver int64 `json:"undelivered_matches"`
}

type counters struct {
	requests, failures, lostAcks, bytes, undelivered atomic.Int64
}

// Run simulates all servers until their matches finish, writes the sources
// and manifest to cfg.OutDir, and returns the manifest.
func Run(ctx context.Context, cfg Config) (*Manifest, error) {
	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return nil, err
	}
	client := &http.Client{
		Timeout:   cfg.Timeout,
		Transport: &http.Transport{MaxIdleConnsPerHost: cfg.Servers + 10},
	}
	man := &Manifest{StartedAt: time.Now(), Servers: make([]ManifestServer, cfg.Servers)}
	var c counters
	var wg sync.WaitGroup
	for i := range cfg.Servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Stagger starts so servers don't all flush in lockstep.
			time.Sleep(time.Duration(rand.Int64N(int64(cfg.Flush) + 1)))
			man.Servers[i] = runServer(ctx, cfg, client, i, uint64(i)+cfg.Seed*1_000_003, &c)
		}()
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
loop:
	for {
		select {
		case <-done:
			break loop
		case <-tick.C:
			slog.Info("progress", "requests", c.requests.Load(), "failures", c.failures.Load(),
				"lost_acks", c.lostAcks.Load(), "bytes", c.bytes.Load())
		}
	}

	man.Stats = Stats{
		Requests: c.requests.Load(), Failures: c.failures.Load(), LostAcks: c.lostAcks.Load(),
		Bytes: c.bytes.Load(), Undeliver: c.undelivered.Load(),
	}
	f, err := os.Create(filepath.Join(cfg.OutDir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return man, enc.Encode(man)
}

// server is one simulated CS2 server.
type server struct {
	cfg    Config
	client *http.Client
	rng    *rand.Rand
	c      *counters
	token  string
	unique string
	steam  string
	addr   string
}

func runServer(ctx context.Context, cfg Config, client *http.Client, index int, seed uint64, c *counters) ManifestServer {
	rng := rand.New(rand.NewPCG(seed, uint64(time.Now().UnixNano())))
	s := &server{
		cfg: cfg, client: client, rng: rng, c: c,
		token: fmt.Sprintf("%016x", rng.Uint64()),
		// Stable across runs, like a real server's logaddress_token_secret,
		// while the instance token is new every run (every server boot).
		unique: fmt.Sprintf("%s-%02d", cfg.UniqueToken, index+1),
		steam:  fmt.Sprintf("[A:1:%d:%d]", rng.IntN(1<<31), 10000+rng.IntN(50000)),
		addr:   fmt.Sprintf("10.%d.%d.%d:27015", rng.IntN(256), rng.IntN(256), 1+rng.IntN(254)),
	}
	out := ManifestServer{Token: s.token}
	for i := range cfg.Matches {
		if ctx.Err() != nil {
			break
		}
		out.Matches = append(out.Matches, s.playMatch(ctx, i, seed*31+uint64(i)))
	}
	return out
}

// playMatch generates a match and sends it the way CS2 does: one request at a
// time, and after a failure the next attempt starts at the same offset and
// includes everything buffered since.
func (s *server) playMatch(ctx context.Context, index int, seed uint64) ManifestMatch {
	m := NewMatch(seed)
	var source bytes.Buffer
	var sent int64

	end := time.Now().Add(s.cfg.MatchDuration)
	interval := time.Duration(float64(time.Second) / s.cfg.LinesPerSec)
	nextLine := time.Now()
	flush := time.NewTicker(s.cfg.Flush)
	defer flush.Stop()

	for time.Now().Before(end) && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case now := <-flush.C:
			for !nextLine.After(now) {
				source.WriteString(m.Next(nextLine))
				nextLine = nextLine.Add(interval)
			}
			sent = s.send(ctx, m, source.Bytes(), sent)
		}
	}
	source.WriteString(m.End(time.Now()))

	// Deliver the tail, retrying until done or the drain timeout passes.
	deadline := time.Now().Add(s.cfg.DrainTimeout)
	for sent < int64(source.Len()) && time.Now().Before(deadline) && ctx.Err() == nil {
		sent = s.send(ctx, m, source.Bytes(), sent)
		if sent < int64(source.Len()) {
			time.Sleep(s.cfg.Flush)
		}
	}
	delivered := sent == int64(source.Len())
	if !delivered {
		s.c.undelivered.Add(1)
		slog.Warn("match not fully delivered", "server", s.token, "match", index, "sent", sent, "size", source.Len())
	}

	file := fmt.Sprintf("%s_%d.log", s.token, index)
	if err := os.WriteFile(filepath.Join(s.cfg.OutDir, file), source.Bytes(), 0o644); err != nil {
		slog.Error("write source", "err", err)
	}
	return ManifestMatch{File: file, Map: m.Map, Bytes: source.Len(), Delivered: delivered}
}

// send POSTs everything after `sent` (up to MaxChunk) and returns the new
// acknowledged offset. It sends at most one request.
func (s *server) send(ctx context.Context, m *Match, source []byte, sent int64) int64 {
	if sent >= int64(len(source)) {
		return sent
	}
	end := min(int64(len(source)), sent+int64(s.cfg.MaxChunk))
	body := source[sent:end]
	h := cs2.ChunkHeaders{
		GameMap: m.Map, GameState: m.State, TeamCT: m.TeamCT, TeamT: m.TeamT,
		ScoreCT: m.ScoreCT, ScoreT: m.ScoreT, BeginOffset: sent, EndOffset: end,
		ServerAddr: s.addr, InstanceToken: s.token, UniqueToken: s.unique, SteamID: s.steam,
		TickStart: m.Tick - 64, TickEnd: m.Tick, Timestamp: time.Now().Format(cs2.TimestampLayout),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Target, bytes.NewReader(body))
	if err != nil {
		return sent
	}
	h.Apply(req.Header)
	s.c.requests.Add(1)
	resp, err := s.client.Do(req)
	if err != nil {
		s.c.failures.Add(1)
		return sent
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		s.c.failures.Add(1)
		return sent
	}
	if s.rng.Float64() < s.cfg.LostAck {
		// The proxy stored it, but we act as if the response was lost.
		s.c.lostAcks.Add(1)
		return sent
	}
	s.c.bytes.Add(end - sent)
	return end
}

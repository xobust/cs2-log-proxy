// Package mockrecv is a downstream CS2 log receiver for testing. It rebuilds
// each server's logs from forwarded chunks and records anything unexpected.
package mockrecv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"cs2-log-proxy/internal/cs2"
)

// Receiver accepts CS2 log POSTs and keeps them in memory.
type Receiver struct {
	FailRate float64       // fraction of requests answered with 500 before storing
	Latency  time.Duration // added to every request

	mu      sync.Mutex
	servers map[string]*serverLogs
	stats   Stats
}

// Stats counts what the receiver has seen.
type Stats struct {
	Requests   int64 `json:"requests"`
	Injected   int64 `json:"injected_failures"`
	Appended   int64 `json:"appended"`
	Duplicates int64 `json:"duplicates"`
	NewLogs    int64 `json:"new_logs"`
	Anomalies  int64 `json:"anomalies"`
	Bytes      int64 `json:"bytes"`
}

type serverLogs struct {
	logs      [][]byte
	anomalies []string
}

// New creates a receiver.
func New() *Receiver { return &Receiver{servers: map[string]*serverLogs{}} }

// Handler serves POST /ingest, GET /logs/{token}, GET /stats and POST /reset.
func (rc *Receiver) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ingest", rc.handleIngest)
	mux.HandleFunc("GET /logs/{token}", rc.handleLogs)
	mux.HandleFunc("GET /stats", rc.handleStats)
	mux.HandleFunc("POST /reset", func(w http.ResponseWriter, r *http.Request) {
		rc.mu.Lock()
		rc.servers, rc.stats = map[string]*serverLogs{}, Stats{}
		rc.mu.Unlock()
	})
	return mux
}

func (rc *Receiver) handleIngest(w http.ResponseWriter, r *http.Request) {
	if rc.Latency > 0 {
		time.Sleep(rc.Latency)
	}
	h, err := cs2.ParseHeaders(r.Header)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.stats.Requests++
	if rc.FailRate > 0 && rand.Float64() < rc.FailRate {
		rc.stats.Injected++
		http.Error(w, "injected failure", http.StatusInternalServerError)
		return
	}
	rc.apply(h.InstanceToken, h.BeginOffset, data)
	w.WriteHeader(http.StatusOK)
}

// apply places a chunk using the same rules a real receiver would.
func (rc *Receiver) apply(token string, begin int64, data []byte) {
	s := rc.servers[token]
	if s == nil {
		s = &serverLogs{}
		rc.servers[token] = s
	}
	if len(s.logs) == 0 {
		rc.newLog(s, begin, data)
		return
	}
	cur := &s.logs[len(s.logs)-1]
	size := int64(len(*cur))
	end := begin + int64(len(data))
	switch {
	case begin == size:
		*cur = append(*cur, data...)
		rc.stats.Appended++
		rc.stats.Bytes += int64(len(data))
	case begin < size && bytes.Equal((*cur)[begin:min(end, size)], data[:min(end, size)-begin]):
		if end > size {
			*cur = append(*cur, data[size-begin:]...)
			rc.stats.Bytes += end - size
		}
		rc.stats.Duplicates++
	case begin == 0:
		rc.newLog(s, begin, data)
	default:
		rc.stats.Anomalies++
		s.anomalies = append(s.anomalies, fmt.Sprintf("chunk at %d does not fit log of %d bytes", begin, size))
		if begin > size {
			// Keep the bytes so the verifier reports a precise difference.
			*cur = append(*cur, data...)
		}
	}
}

func (rc *Receiver) newLog(s *serverLogs, begin int64, data []byte) {
	if begin != 0 {
		rc.stats.Anomalies++
		s.anomalies = append(s.anomalies, fmt.Sprintf("log started at offset %d", begin))
	}
	s.logs = append(s.logs, append([]byte(nil), data...))
	rc.stats.NewLogs++
	rc.stats.Bytes += int64(len(data))
}

func (rc *Receiver) handleLogs(w http.ResponseWriter, r *http.Request) {
	rc.mu.Lock()
	s := rc.servers[r.PathValue("token")]
	out := struct {
		Logs      []string `json:"logs"`
		Anomalies []string `json:"anomalies"`
	}{Logs: []string{}, Anomalies: []string{}}
	if s != nil {
		for _, l := range s.logs {
			out.Logs = append(out.Logs, string(l))
		}
		out.Anomalies = append(out.Anomalies, s.anomalies...)
	}
	rc.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (rc *Receiver) handleStats(w http.ResponseWriter, r *http.Request) {
	rc.mu.Lock()
	st := rc.stats
	rc.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(st)
}

// Package api serves CS2 log ingest, the JSON API and the web UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"cs2-log-proxy/internal/config"
	"cs2-log-proxy/internal/cs2"
	"cs2-log-proxy/internal/forward"
	"cs2-log-proxy/internal/ingest"
	"cs2-log-proxy/internal/live"
	"cs2-log-proxy/internal/store"
)

// Server holds the HTTP handlers' dependencies.
type Server struct {
	cfg       config.Config
	store     *store.Store
	hub       *live.Hub
	forwarder *forward.Forwarder // nil when forwarding is disabled
	draining  atomic.Bool
}

// New creates the API server.
func New(cfg config.Config, s *store.Store, hub *live.Hub, f *forward.Forwarder) *Server {
	return &Server{cfg: cfg, store: s, hub: hub, forwarder: f}
}

// SetDraining makes /readyz fail so load balancers stop sending traffic.
func (s *Server) SetDraining() { s.draining.Store(true) }

// Handler returns the router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// CS2: logaddress_add_http "http://host:port/ingest" (/api/logs kept for old configs).
	mux.HandleFunc("POST /ingest", s.handleIngest)
	mux.HandleFunc("POST /api/logs", s.handleIngest)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.Handle("GET /ws", s.hub)

	mux.HandleFunc("GET /api/v1/logs", s.handleListLogs)
	mux.HandleFunc("GET /api/v1/logs/{id}", s.handleGetLog)
	mux.HandleFunc("PATCH /api/v1/logs/{id}", s.handleRenameLog)
	mux.HandleFunc("GET /api/v1/logs/{id}/raw", s.handleRawLog)
	mux.HandleFunc("GET /api/v1/logs/{id}/receivers", s.handleLogReceivers)
	mux.HandleFunc("GET /api/v1/instances/{token}/logs", s.handleInstanceLogs)
	mux.HandleFunc("GET /api/v1/servers", s.handleListServers)
	mux.HandleFunc("POST /api/v1/servers", s.handleCreateServer)
	mux.HandleFunc("GET /api/v1/servers/{id}", s.handleGetServer)
	mux.HandleFunc("PUT /api/v1/servers/{id}", s.handleRenameServer)
	mux.HandleFunc("DELETE /api/v1/servers/{id}", s.handleDeleteServer)
	mux.HandleFunc("GET /api/v1/servers/{id}/logs", s.handleServerLogs)
	mux.HandleFunc("GET /api/v1/receivers", s.handleListReceivers)
	mux.HandleFunc("POST /api/v1/receivers", s.handleCreateReceiver)
	mux.HandleFunc("PUT /api/v1/receivers/{id}", s.handleUpdateReceiver)
	mux.HandleFunc("DELETE /api/v1/receivers/{id}", s.handleDeleteReceiver)
	mux.HandleFunc("PUT /api/v1/receivers/{id}/logs/{log}", s.handleAddLogToReceiver)
	mux.HandleFunc("DELETE /api/v1/receivers/{id}/logs/{log}", s.handleRemoveLogFromReceiver)
	mux.HandleFunc("GET /api/v1/stats", s.handleStats)

	mux.Handle("/", spaHandler(s.cfg.WebDir))
	return logRequests(mux)
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	h, err := cs2.ParseHeaders(r.Header)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(s.cfg.AllowedTokens) > 0 && !s.cfg.AllowedTokens[h.UniqueToken] {
		http.Error(w, "unknown server", http.StatusForbidden)
		return
	}
	// Read the full body; a single Read may return only part of it.
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.cfg.MaxChunkBytes))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if want := h.EndOffset - h.BeginOffset; h.EndOffset != 0 && want != int64(len(data)) {
		slog.Warn("chunk length differs from offsets, trusting body",
			"server", h.InstanceToken, "body", len(data), "offsets", want)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, err := s.store.Ingest(ctx, h, data)
	if err != nil {
		// Not acknowledged: CS2 will retry from the same offset.
		slog.Error("ingest failed", "server", h.InstanceToken, "offset", h.BeginOffset, "err", err)
		http.Error(w, "ingest failed", http.StatusServiceUnavailable)
		return
	}
	if res.Gap > 0 {
		slog.Warn("gap in log", "server", h.InstanceToken, "log", res.LogID, "missing_bytes", res.Gap)
	}
	if res.Action == ingest.NewLog && h.BeginOffset != 0 {
		slog.Warn("new log started at non-zero offset", "server", h.InstanceToken, "offset", h.BeginOffset)
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ready"))
}

func (s *Server) handleListLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	logs, err := s.store.ListLogs(r.Context(), limit)
	writeResult(w, logs, err)
}

func (s *Server) handleGetLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.store.GetLog(r.Context(), id)
	writeResult(w, l, err)
}

func (s *Server) handleRawLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.store.GetLog(r.Context(), id)
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	from = max(from, l.StartOffset)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Log-Start-Offset", strconv.FormatInt(l.StartOffset, 10))
	w.Header().Set("X-Log-End-Offset", strconv.FormatInt(l.LastOffset, 10))
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="cs2-log-`+strconv.FormatInt(id, 10)+`.log"`)
	}
	if err := s.store.WriteRaw(r.Context(), id, from, w); err != nil {
		slog.Warn("stream raw log", "log", id, "err", err)
	}
}

func (s *Server) handleInstanceLogs(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !cs2.ValidToken(token) {
		http.Error(w, "invalid token", http.StatusBadRequest)
		return
	}
	logs, err := s.store.InstanceLogs(r.Context(), token)
	writeResult(w, logs, err)
}

// maxNameLen bounds names of games and servers.
const maxNameLen = 100

func readName(w http.ResponseWriter, r *http.Request, v *string) bool {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&in); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return false
	}
	*v = strings.TrimSpace(in.Name)
	if len(*v) > maxNameLen {
		http.Error(w, "name is too long", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) handleRenameLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var name string
	if !readName(w, r, &name) {
		return
	}
	l, err := s.store.RenameLog(r.Context(), id, name)
	writeResult(w, l, err)
}

func (s *Server) handleLogReceivers(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.GetLog(r.Context(), id); err != nil {
		writeResult(w, nil, err)
		return
	}
	rs, err := s.store.LogReceivers(r.Context(), id)
	writeResult(w, rs, err)
}

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request) {
	servers, err := s.store.ListServers(r.Context())
	writeResult(w, servers, err)
}

func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	srv, err := s.store.GetServer(r.Context(), id)
	writeResult(w, srv, err)
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	var in store.ServerInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&in); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.UniqueToken = strings.TrimSpace(in.UniqueToken)
	if in.UniqueToken == "" || len(in.UniqueToken) > 128 || len(in.Name) > maxNameLen {
		http.Error(w, "unique_token (1-128 characters) is required, name at most 100", http.StatusBadRequest)
		return
	}
	srv, err := s.store.CreateServer(r.Context(), in)
	if errors.Is(err, store.ErrConflict) {
		http.Error(w, "a server with this token already exists", http.StatusConflict)
		return
	}
	writeResult(w, srv, err)
}

func (s *Server) handleRenameServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var name string
	if !readName(w, r, &name) {
		return
	}
	srv, err := s.store.RenameServer(r.Context(), id, name)
	writeResult(w, srv, err)
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := s.store.DeleteServer(r.Context(), id)
	if errors.Is(err, store.ErrConflict) {
		http.Error(w, "this server has sent logs, so it can't be deleted", http.StatusConflict)
		return
	}
	writeResult(w, map[string]bool{"deleted": true}, err)
}

func (s *Server) handleServerLogs(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	logs, err := s.store.ServerLogs(r.Context(), id, 500)
	writeResult(w, logs, err)
}

func (s *Server) handleAddLogToReceiver(w http.ResponseWriter, r *http.Request) {
	id, logID, ok := receiverLogIDs(w, r)
	if !ok {
		return
	}
	writeResult(w, map[string]bool{"added": true}, s.store.AddLogToReceiver(r.Context(), id, logID))
}

func (s *Server) handleRemoveLogFromReceiver(w http.ResponseWriter, r *http.Request) {
	id, logID, ok := receiverLogIDs(w, r)
	if !ok {
		return
	}
	writeResult(w, map[string]bool{"removed": true}, s.store.RemoveLogFromReceiver(r.Context(), id, logID))
}

func receiverLogIDs(w http.ResponseWriter, r *http.Request) (id, logID int64, ok bool) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	logID, err2 := strconv.ParseInt(r.PathValue("log"), 10, 64)
	if err1 != nil || err2 != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return 0, 0, false
	}
	return id, logID, true
}

func (s *Server) handleListReceivers(w http.ResponseWriter, r *http.Request) {
	rs, err := s.store.ListReceivers(r.Context())
	writeResult(w, rs, err)
}

func (s *Server) handleCreateReceiver(w http.ResponseWriter, r *http.Request) {
	in, ok := readReceiver(w, r)
	if !ok {
		return
	}
	rec, err := s.store.CreateReceiver(r.Context(), in)
	writeResult(w, rec, err)
}

func (s *Server) handleUpdateReceiver(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := readReceiver(w, r)
	if !ok {
		return
	}
	rec, err := s.store.UpdateReceiver(r.Context(), id, in)
	writeResult(w, rec, err)
}

func (s *Server) handleDeleteReceiver(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	writeResult(w, map[string]bool{"deleted": true}, s.store.DeleteReceiver(r.Context(), id))
}

type statsResponse struct {
	store.Stats
	Instance       string `json:"instance"`
	InstanceLeader bool   `json:"instance_is_leader"`
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.Stats(r.Context())
	resp := statsResponse{Stats: st, Instance: s.cfg.Instance}
	if s.forwarder != nil {
		resp.InstanceLeader = s.forwarder.IsLeader()
	}
	writeResult(w, resp, err)
}

func readReceiver(w http.ResponseWriter, r *http.Request) (store.ReceiverInput, bool) {
	var in store.ReceiverInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return in, false
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !(strings.HasPrefix(in.URL, "http://") || strings.HasPrefix(in.URL, "https://")) {
		http.Error(w, "name and an http(s) url are required", http.StatusBadRequest)
		return in, false
	}
	if in.DelaySeconds < 0 || in.DelaySeconds > 24*3600 {
		http.Error(w, "delay_seconds must be between 0 and 86400", http.StatusBadRequest)
		return in, false
	}
	switch in.Mode {
	case "":
		in.Mode = store.ModeAll
	case store.ModeAll, store.ModeServers, store.ModeManual:
	default:
		http.Error(w, "mode must be all, servers or manual", http.StatusBadRequest)
		return in, false
	}
	if len(in.ServerIDs) > 10000 {
		http.Error(w, "too many server_ids", http.StatusBadRequest)
		return in, false
	}
	return in, true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func writeResult(w http.ResponseWriter, v any, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		slog.Error("api error", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// spaHandler serves the built UI, falling back to index.html for client routes.
func spaHandler(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			index := filepath.Join(dir, "index.html")
			if _, err := os.Stat(index); err != nil {
				http.Error(w, "web UI not built (run npm run build in web/)", http.StatusNotFound)
				return
			}
			http.ServeFile(w, r, index)
			return
		}
		fs.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController and the websocket upgrader reach the
// underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if sw.status >= 400 {
			slog.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status,
				"duration", time.Since(start).Round(time.Millisecond))
		}
	})
}

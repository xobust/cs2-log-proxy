// Package live pushes log events to browsers over websockets. Events come
// from Postgres LISTEN/NOTIFY, so a browser connected to any instance sees
// chunks received by every instance.
package live

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"cs2-log-proxy/internal/store"
)

// Topics: "logs" receives every log_created/log_updated event; "log:<id>"
// receives chunk text for one log.
const TopicLogs = "logs"

// Message is sent to clients.
type Message struct {
	Topic string `json:"topic"`
	Event string `json:"event"`
	Data  any    `json:"data"`
}

// ChunkData is the payload of a "chunk" event.
type ChunkData struct {
	Begin int64  `json:"begin"`
	End   int64  `json:"end"`
	Text  string `json:"text"`
}

type clientMsg struct {
	Type  string `json:"type"` // "subscribe" or "unsubscribe"
	Topic string `json:"topic"`
}

const (
	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = 25 * time.Second
	sendBuffer = 256
)

// Hub tracks websocket clients and their topics.
type Hub struct {
	store       *store.Store
	upgrader    websocket.Upgrader
	mu          sync.Mutex
	clients     map[*client]bool
	subscribers map[string]map[*client]bool
}

type client struct {
	conn   *websocket.Conn
	send   chan []byte
	topics map[string]bool // guarded by Hub.mu
}

// NewHub creates a hub. allowedOrigins may be empty to allow same-origin only
// plus any origin when "*" is given.
func NewHub(s *store.Store, allowedOrigins []string) *Hub {
	h := &Hub{
		store:       s,
		clients:     map[*client]bool{},
		subscribers: map[string]map[*client]bool{},
	}
	h.upgrader.CheckOrigin = func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		for _, o := range allowedOrigins {
			if o == "*" || o == origin {
				return true
			}
		}
		// Same origin as the request host.
		return strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://") == r.Host
	}
	return h
}

// ServeHTTP upgrades the connection and runs the client until it disconnects.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{conn: conn, send: make(chan []byte, sendBuffer), topics: map[string]bool{}}
	h.mu.Lock()
	h.clients[c] = true
	h.mu.Unlock()

	go c.writePump()
	h.readPump(c)
}

func (h *Hub) readPump(c *client) {
	defer func() {
		h.remove(c)
		c.conn.Close()
	}()
	c.conn.SetReadLimit(4096)
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var m clientMsg
		if json.Unmarshal(raw, &m) != nil || m.Topic == "" {
			continue
		}
		h.mu.Lock()
		switch m.Type {
		case "subscribe":
			if h.subscribers[m.Topic] == nil {
				h.subscribers[m.Topic] = map[*client]bool{}
			}
			h.subscribers[m.Topic][c] = true
			c.topics[m.Topic] = true
		case "unsubscribe":
			h.unsubscribeLocked(c, m.Topic)
		}
		h.mu.Unlock()
	}
}

func (c *client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()
	for {
		select {
		case msg, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, nil)
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// remove unregisters a client and closes its send channel, ending writePump.
func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.clients[c] {
		return
	}
	delete(h.clients, c)
	for t := range c.topics {
		h.unsubscribeLocked(c, t)
	}
	close(c.send)
}

func (h *Hub) unsubscribeLocked(c *client, topic string) {
	delete(c.topics, topic)
	if subs := h.subscribers[topic]; subs != nil {
		delete(subs, c)
		if len(subs) == 0 {
			delete(h.subscribers, topic)
		}
	}
}

func (h *Hub) hasSubscribers(topic string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subscribers[topic]) > 0
}

// publish sends a message to a topic's subscribers. Slow clients drop
// messages rather than blocking everyone else.
func (h *Hub) publish(m Message) {
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subscribers[m.Topic] {
		select {
		case c.send <- data:
		default:
		}
	}
}

// Listen consumes Postgres notifications until ctx ends, reconnecting on error.
func (h *Hub) Listen(ctx context.Context) {
	for ctx.Err() == nil {
		if err := h.listenOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("event listener stopped, reconnecting", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

func (h *Hub) listenOnce(ctx context.Context) error {
	conn, err := h.store.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection is in LISTEN mode; destroy rather than reuse it.
	defer func() {
		conn.Conn().Close(context.Background())
		conn.Release()
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+store.EventChannel); err != nil {
		return err
	}
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var ev store.Event
		if err := json.Unmarshal([]byte(n.Payload), &ev); err != nil {
			continue
		}
		h.handle(ctx, ev)
	}
}

func (h *Hub) handle(ctx context.Context, ev store.Event) {
	event := "log_updated"
	if ev.Type == "log_created" {
		event = "log_created"
	}
	h.publish(Message{Topic: TopicLogs, Event: event, Data: ev.Log})

	topic := "log:" + strconv.FormatInt(ev.Log.ID, 10)
	if !h.hasSubscribers(topic) {
		return
	}
	h.publish(Message{Topic: topic, Event: "log_updated", Data: ev.Log})
	if ev.Type == "log_renamed" {
		return
	}
	text, err := h.store.ChunkText(ctx, ev.Log.ID, ev.Begin)
	if err != nil {
		slog.Warn("load chunk for live view", "log", ev.Log.ID, "err", err)
		return
	}
	h.publish(Message{Topic: topic, Event: "chunk", Data: ChunkData{Begin: ev.Begin, End: ev.End, Text: string(text)}})
}

// Shutdown closes all client connections.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	clients := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()
	for _, c := range clients {
		c.conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutting down"),
			time.Now().Add(time.Second))
		c.conn.Close()
	}
}

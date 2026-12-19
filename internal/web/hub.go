package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Hub fans live events out to open Server-Sent Events streams, per community.
type Hub struct {
	mu      sync.Mutex
	clients map[int64]map[*client]struct{}
}

type client struct {
	userID int64
	ch     chan []byte
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{clients: map[int64]map[*client]struct{}{}} }

func (h *Hub) add(tenantID, userID int64) *client {
	c := &client{userID: userID, ch: make(chan []byte, 16)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[tenantID] == nil {
		h.clients[tenantID] = map[*client]struct{}{}
	}
	h.clients[tenantID][c] = struct{}{}
	return c
}

func (h *Hub) remove(tenantID int64, c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients[tenantID], c)
	if len(h.clients[tenantID]) == 0 {
		delete(h.clients, tenantID)
	}
}

func frame(name string, data any) []byte {
	b, _ := json.Marshal(data)
	return []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", name, b))
}

// Send delivers an event to one user's streams in a community.
func (h *Hub) Send(tenantID, userID int64, name string, data any) {
	h.publish(tenantID, func(c *client) bool { return c.userID == userID }, frame(name, data))
}

// Broadcast delivers an event to every stream of a community.
func (h *Hub) Broadcast(tenantID int64, name string, data any) {
	h.publish(tenantID, func(*client) bool { return true }, frame(name, data))
}

func (h *Hub) publish(tenantID int64, match func(*client) bool, msg []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients[tenantID] {
		if !match(c) {
			continue
		}
		select {
		case c.ch <- msg:
		default: // slow client: drop, it reloads on reconnect
		}
	}
}

// Clients returns the number of open streams (for tests and /healthz).
func (h *Hub) Clients() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, cs := range h.clients {
		n += len(cs)
	}
	return n
}

// events streams live notifications of the current community.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	t, u := tenantFrom(r.Context()), userFrom(r.Context())
	c := s.Hub.add(t.ID, u.ID)
	defer s.Hub.remove(t.ID, c)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	_, _ = fmt.Fprint(w, "retry: 5000\n\n")
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-c.ch:
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

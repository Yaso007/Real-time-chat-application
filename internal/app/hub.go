package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	writeWait     = 10 * time.Second
	pongWait      = 60 * time.Second
	pingPeriod    = 25 * time.Second
	maxEventBytes = 16 * 1024
	sendBuffer    = 256
	messageBurst  = 8
	messageWindow = 5 * time.Second
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     checkWebSocketOrigin,
}

// Hub tracks every live websocket and routes room broadcasts.
type Hub struct {
	db     *DB
	logger *slog.Logger

	mu      sync.RWMutex
	clients map[*Client]struct{}
	byUser  map[int64]map[*Client]struct{}
	rooms   map[int64]map[*Client]struct{}
}

// Client is a single browser connection.
type Client struct {
	hub  *Hub
	conn *websocket.Conn
	user *User
	send chan []byte
	done chan struct{}

	// roomID and msgTimes are only touched by the client's read loop.
	roomID   int64
	msgTimes []time.Time
}

func newHub(db *DB, logger *slog.Logger) *Hub {
	return &Hub{
		db:      db,
		logger:  logger,
		clients: make(map[*Client]struct{}),
		byUser:  make(map[int64]map[*Client]struct{}),
		rooms:   make(map[int64]map[*Client]struct{}),
	}
}

func checkWebSocketOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Non-browser clients do not send an Origin header.
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func (a *App) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	user, err := a.userFromRequest(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Please sign in to connect.")
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade already wrote an HTTP error.
		return
	}

	client := &Client{
		hub:  a.hub,
		conn: conn,
		user: user,
		send: make(chan []byte, sendBuffer),
		done: make(chan struct{}),
	}
	a.hub.add(client)
	go client.writePump()
	client.readPump()
	a.hub.remove(client)
}

func (h *Hub) add(client *Client) {
	h.mu.Lock()
	h.clients[client] = struct{}{}
	if h.byUser[client.user.ID] == nil {
		h.byUser[client.user.ID] = make(map[*Client]struct{})
	}
	h.byUser[client.user.ID][client] = struct{}{}
	h.mu.Unlock()

	client.sendEvent(wsServerEvent{
		Type:   "hello",
		User:   client.user,
		Online: h.onlineUsers(),
	})
	h.broadcastPresence()
}

func (h *Hub) remove(client *Client) {
	h.mu.Lock()
	if _, exists := h.clients[client]; !exists {
		h.mu.Unlock()
		return
	}
	delete(h.clients, client)

	if peers := h.byUser[client.user.ID]; peers != nil {
		delete(peers, client)
		if len(peers) == 0 {
			delete(h.byUser, client.user.ID)
		}
	}
	if client.roomID != 0 {
		if peers := h.rooms[client.roomID]; peers != nil {
			delete(peers, client)
			if len(peers) == 0 {
				delete(h.rooms, client.roomID)
			}
		}
	}
	close(client.done)
	h.mu.Unlock()

	client.conn.Close()
	h.broadcastPresence()
}

func (h *Hub) setRoom(client *Client, roomID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if client.roomID != 0 {
		if peers := h.rooms[client.roomID]; peers != nil {
			delete(peers, client)
			if len(peers) == 0 {
				delete(h.rooms, client.roomID)
			}
		}
	}
	client.roomID = roomID
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = make(map[*Client]struct{})
	}
	h.rooms[roomID][client] = struct{}{}
}

func (h *Hub) onlineUsers() []User {
	h.mu.RLock()
	defer h.mu.RUnlock()

	users := make([]User, 0, len(h.byUser))
	for _, peers := range h.byUser {
		for client := range peers {
			users = append(users, *client.user)
			break
		}
	}
	sort.Slice(users, func(i, j int) bool {
		return strings.ToLower(users[i].DisplayName) < strings.ToLower(users[j].DisplayName)
	})
	return users
}

func (h *Hub) broadcastPresence() {
	h.broadcastAll(wsServerEvent{Type: "presence", Online: h.onlineUsers()})
}

func (h *Hub) broadcastAll(event wsServerEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		h.logger.Error("marshal broadcast", "error", err)
		return
	}

	h.mu.RLock()
	clients := make([]*Client, 0, len(h.clients))
	for client := range h.clients {
		clients = append(clients, client)
	}
	h.mu.RUnlock()

	for _, client := range clients {
		client.enqueue(data)
	}
}

func (h *Hub) broadcastRoom(roomID int64, event wsServerEvent, except *Client) {
	data, err := json.Marshal(event)
	if err != nil {
		h.logger.Error("marshal room broadcast", "error", err)
		return
	}

	h.mu.RLock()
	clients := make([]*Client, 0, len(h.rooms[roomID]))
	for client := range h.rooms[roomID] {
		if client != except {
			clients = append(clients, client)
		}
	}
	h.mu.RUnlock()

	for _, client := range clients {
		client.enqueue(data)
	}
}

// Close disconnects every client during server shutdown.
func (h *Hub) Close() {
	h.mu.RLock()
	clients := make([]*Client, 0, len(h.clients))
	for client := range h.clients {
		clients = append(clients, client)
	}
	h.mu.RUnlock()

	for _, client := range clients {
		client.conn.Close()
	}
}

func (c *Client) enqueue(data []byte) {
	select {
	case c.send <- data:
	default:
		// A slow or stuck client must not block the whole hub.
		go c.hub.remove(c)
	}
}

func (c *Client) sendEvent(event wsServerEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		c.hub.logger.Error("marshal event", "error", err)
		return
	}
	c.enqueue(data)
}

func (c *Client) sendError(message string) {
	c.sendEvent(wsServerEvent{Type: "error", Text: message})
}

func (c *Client) readPump() {
	defer c.hub.remove(c)

	c.conn.SetReadLimit(maxEventBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, payload, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure, websocket.CloseAbnormalClosure) {
				c.hub.logger.Debug("websocket closed", "user", c.user.Username, "error", err)
			}
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))

		var event wsClientEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			c.sendError("That event could not be read.")
			continue
		}
		c.handleEvent(event)
	}
}

func (c *Client) handleEvent(event wsClientEvent) {
	switch event.Type {
	case "join":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		room, err := c.hub.db.RoomByID(ctx, event.RoomID)
		if err != nil {
			c.sendError("That room does not exist.")
			return
		}
		c.hub.setRoom(c, room.ID)
		c.sendEvent(wsServerEvent{Type: "joined", RoomID: room.ID})

	case "message":
		if c.roomID == 0 {
			c.sendError("Join a room before sending a message.")
			return
		}
		if event.RoomID != 0 && event.RoomID != c.roomID {
			c.sendError("You've switched rooms. Send that message again in the channel you're viewing.")
			return
		}
		if !c.allowMessage() {
			c.sendError("You're sending messages too quickly. Give it a second.")
			return
		}
		body, err := cleanMessage(event.Body)
		if err != nil {
			c.sendError(err.Error())
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		message, err := c.hub.db.CreateMessage(ctx, c.roomID, c.user.ID, body)
		if err != nil {
			c.hub.logger.Error("save websocket message", "error", err)
			c.sendError("Your message could not be saved. Please try again.")
			return
		}
		message.User = c.user
		// Every client receives messages so other channels can show unread
		// badges. The client only renders the message for its active room.
		c.hub.broadcastAll(wsServerEvent{Type: "message", Message: message})

	case "typing":
		if c.roomID == 0 {
			return
		}
		c.hub.broadcastRoom(c.roomID, wsServerEvent{
			Type:   "typing",
			RoomID: c.roomID,
			User:   c.user,
		}, c)

	case "ping":
		c.sendEvent(wsServerEvent{Type: "pong"})

	default:
		c.sendError("Unknown event type.")
	}
}

func (c *Client) allowMessage() bool {
	now := time.Now()
	cutoff := now.Add(-messageWindow)

	kept := c.msgTimes[:0]
	for _, sent := range c.msgTimes {
		if sent.After(cutoff) {
			kept = append(kept, sent)
		}
	}
	c.msgTimes = kept

	if len(c.msgTimes) >= messageBurst {
		return false
	}
	c.msgTimes = append(c.msgTimes, now)
	return true
}

func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()

	for {
		select {
		case <-c.done:
			_ = c.conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseGoingAway, "connection closed"),
				time.Now().Add(writeWait),
			)
			return

		case data := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}

		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

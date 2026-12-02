package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func newTestServer(t *testing.T) (*httptest.Server, *App) {
	t.Helper()

	db, err := OpenDB(filepath.Join(t.TempDir(), "pulse-test.db"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	application := New(db, logger)
	server := httptest.NewServer(application.Routes())

	t.Cleanup(func() {
		server.Close()
		application.Close()
		db.Close()
	})
	return server, application
}

func postJSON(t *testing.T, client *http.Client, endpoint string, payload any, out any) int {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	response, err := client.Post(endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	defer response.Body.Close()

	if out != nil {
		if err := json.NewDecoder(response.Body).Decode(out); err != nil && err != io.EOF {
			t.Fatalf("decode %s response: %v", endpoint, err)
		}
	}
	return response.StatusCode
}

func register(t *testing.T, serverURL string, username, displayName, password string) (*http.Client, []*http.Cookie) {
	t.Helper()

	client := &http.Client{Timeout: 5 * time.Second}
	jar, _ := cookiejar.New(nil)
	client.Jar = jar

	status := postJSON(t, client, serverURL+"/api/auth/register", registerRequest{
		Username:    username,
		DisplayName: displayName,
		Password:    password,
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("register %s: status %d", username, status)
	}

	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	cookies := jar.Cookies(parsed)
	if len(cookies) == 0 {
		t.Fatal("register did not set a session cookie")
	}
	return client, cookies
}

func dialWebSocket(t *testing.T, serverURL string, cookies []*http.Cookie) *websocket.Conn {
	t.Helper()

	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/ws"
	header := http.Header{}
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	header.Set("Cookie", strings.Join(parts, "; "))

	conn, response, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		if response != nil {
			t.Fatalf("dial websocket: %v (status %d)", err, response.StatusCode)
		}
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func readEvent(t *testing.T, conn *websocket.Conn, eventType string) wsServerEvent {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		var event wsServerEvent
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatalf("read %q event: %v", eventType, err)
		}
		if event.Type == eventType {
			return event
		}
	}
	t.Fatalf("timed out waiting for %q event", eventType)
	return wsServerEvent{}
}

func TestAuthAndRoomFlow(t *testing.T) {
	server, _ := newTestServer(t)

	client, cookies := register(t, server.URL, "ada", "Ada Lovelace", "analytical8")
	if len(cookies) == 0 {
		t.Fatal("expected a session cookie")
	}

	var me struct {
		User User `json:"user"`
	}
	status := getJSON(t, client, server.URL+"/api/me", &me)
	if status != http.StatusOK || me.User.Username != "ada" {
		t.Fatalf("me: status=%d user=%+v", status, me.User)
	}

	var rooms struct {
		Rooms []Room `json:"rooms"`
	}
	status = getJSON(t, client, server.URL+"/api/rooms", &rooms)
	if status != http.StatusOK || len(rooms.Rooms) != 3 {
		t.Fatalf("rooms: status=%d count=%d", status, len(rooms.Rooms))
	}

	var history struct {
		Messages []Message `json:"messages"`
	}
	status = getJSON(t, client, fmt.Sprintf("%s/api/rooms/%d/messages", server.URL, rooms.Rooms[0].ID), &history)
	if status != http.StatusOK || len(history.Messages) == 0 {
		t.Fatalf("messages: status=%d count=%d", status, len(history.Messages))
	}
	if history.Messages[0].User == nil {
		t.Fatal("history message is missing its author")
	}

	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/auth/logout", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status: %d", response.StatusCode)
	}

	status = getJSON(t, client, server.URL+"/api/me", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("me after logout: status=%d, want 401", status)
	}
}

func TestRegistrationValidation(t *testing.T) {
	server, _ := newTestServer(t)

	client := &http.Client{Timeout: 5 * time.Second}

	cases := []struct {
		name    string
		payload registerRequest
	}{
		{"short password", registerRequest{Username: "tiny", DisplayName: "Tiny", Password: "short"}},
		{"invalid username", registerRequest{Username: "not valid!", DisplayName: "Nope", Password: "longenough1"}},
		{"empty name", registerRequest{Username: "validname", DisplayName: "   ", Password: "longenough1"}},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			status := postJSON(t, client, server.URL+"/api/auth/register", test.payload, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", status)
			}
		})
	}
}

func TestWebSocketChatAndPresence(t *testing.T) {
	server, application := newTestServer(t)

	_, cookiesOne := register(t, server.URL, "grace", "Grace Hopper", "compiler99")
	_, cookiesTwo := register(t, server.URL, "alan", "Alan Turing", "enigma999")

	first := dialWebSocket(t, server.URL, cookiesOne)
	hello := readEvent(t, first, "hello")
	if hello.User == nil || hello.User.Username != "grace" {
		t.Fatalf("unexpected hello: %+v", hello)
	}

	if err := first.WriteJSON(wsClientEvent{Type: "join", RoomID: 1}); err != nil {
		t.Fatalf("join room: %v", err)
	}
	readEvent(t, first, "joined")

	second := dialWebSocket(t, server.URL, cookiesTwo)
	readEvent(t, second, "hello")

	presence := readEvent(t, first, "presence")
	if len(presence.Online) != 2 {
		t.Fatalf("presence = %+v, want two online users", presence.Online)
	}

	if err := second.WriteJSON(wsClientEvent{Type: "join", RoomID: 1}); err != nil {
		t.Fatalf("join room: %v", err)
	}
	readEvent(t, second, "joined")

	if err := first.WriteJSON(wsClientEvent{Type: "message", RoomID: 1, Body: "hello from the test"}); err != nil {
		t.Fatalf("send message: %v", err)
	}

	for name, conn := range map[string]*websocket.Conn{"sender": first, "receiver": second} {
		event := readEvent(t, conn, "message")
		if event.Message == nil || event.Message.Body != "hello from the test" {
			t.Fatalf("%s got unexpected message: %+v", name, event.Message)
		}
		if event.Message.User == nil || event.Message.User.Username != "grace" {
			t.Fatalf("%s message author: %+v", name, event.Message.User)
		}
	}

	var stored int
	if err := application.db.sql.QueryRow(
		`SELECT COUNT(*) FROM messages WHERE room_id = 1 AND body = ?`, "hello from the test",
	).Scan(&stored); err != nil {
		t.Fatalf("count stored message: %v", err)
	}
	if stored != 1 {
		t.Fatalf("stored messages = %d, want 1", stored)
	}
}

func getJSON(t *testing.T, client *http.Client, endpoint string, out any) int {
	t.Helper()

	response, err := client.Get(endpoint)
	if err != nil {
		t.Fatalf("GET %s: %v", endpoint, err)
	}
	defer response.Body.Close()

	if out != nil && response.StatusCode == http.StatusOK {
		if err := json.NewDecoder(response.Body).Decode(out); err != nil {
			t.Fatalf("decode %s response: %v", endpoint, err)
		}
	}
	return response.StatusCode
}

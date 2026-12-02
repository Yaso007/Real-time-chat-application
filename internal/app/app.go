package app

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var webAssets embed.FS

// App wires the database, websocket hub and HTTP API together.
type App struct {
	db      *DB
	hub     *Hub
	logger  *slog.Logger
	limiter *attemptLimiter
	web     fs.FS

	// SecureCookies should be enabled when the app is served over HTTPS.
	SecureCookies bool
}

func New(db *DB, logger *slog.Logger) *App {
	if logger == nil {
		logger = slog.Default()
	}
	sub, err := fs.Sub(webAssets, "web")
	if err != nil {
		panic(err)
	}
	return &App{
		db:      db,
		hub:     newHub(db, logger),
		logger:  logger,
		limiter: newAttemptLimiter(),
		web:     sub,
	}
}

// Close disconnects live websocket clients. Call it during shutdown.
func (a *App) Close() {
	a.hub.Close()
}

func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/auth/register", a.handleRegister)
	mux.HandleFunc("POST /api/auth/login", a.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", a.handleLogout)
	mux.HandleFunc("GET /api/me", a.handleMe)
	mux.HandleFunc("GET /api/rooms", a.handleRooms)
	mux.HandleFunc("GET /api/rooms/{roomID}/messages", a.handleMessages)
	mux.HandleFunc("GET /ws", a.handleWebSocket)
	mux.HandleFunc("GET /healthz", a.handleHealth)
	mux.Handle("/", a.staticHandler())

	return a.securityHeaders(a.sameOriginOnly(mux))
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   time.Now().UnixMilli(),
	})
}

func (a *App) handleRooms(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireUser(w, r); !ok {
		return
	}
	rooms, err := a.db.ListRooms(r.Context())
	if err != nil {
		a.logger.Error("list rooms", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not load rooms.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (a *App) handleMessages(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireUser(w, r); !ok {
		return
	}

	roomID, err := strconv.ParseInt(r.PathValue("roomID"), 10, 64)
	if err != nil || roomID <= 0 {
		writeError(w, http.StatusBadRequest, "Invalid room.")
		return
	}

	room, err := a.db.RoomByID(r.Context(), roomID)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "That room does not exist.")
			return
		}
		a.logger.Error("find room", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not load that room.")
		return
	}

	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	messages, err := a.db.ListMessages(r.Context(), roomID, before, limit)
	if err != nil {
		a.logger.Error("list messages", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not load messages.")
		return
	}
	if messages == nil {
		messages = []Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room":     room,
		"messages": messages,
	})
}

func (a *App) staticHandler() http.Handler {
	server := http.FileServer(http.FS(a.web))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Cache-Control", "no-cache")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		server.ServeHTTP(w, r)
	})
}

func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; "+
				"img-src 'self' data:; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"connect-src 'self' ws: wss:; font-src 'self' data:; object-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/ws" {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginOnly blocks cross-site state-changing requests in addition to the
// SameSite=Lax session cookie.
func (a *App) sameOriginOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if origin := r.Header.Get("Origin"); origin != "" {
				parsed, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
					writeError(w, http.StatusForbidden, "Cross-origin request blocked.")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return errors.New("Invalid request body.")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("Invalid request body.")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "pulse_session"
	sessionTTL        = 7 * 24 * time.Hour
)

// A real hash is compared against even when the username does not exist so
// that response time does not reveal which accounts are registered.
var dummyPasswordHash = func() []byte {
	hash, err := bcrypt.GenerateFromPassword([]byte("pulse-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	return hash
}()

type registerRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (a *App) handleRegister(w http.ResponseWriter, r *http.Request) {
	key := "register:" + clientIP(r)
	if allowed, retry := a.limiter.allow(key, 12, time.Hour); !allowed {
		w.Header().Set("Retry-After", retrySeconds(retry))
		writeError(w, http.StatusTooManyRequests, "Too many accounts created from this device. Try again later.")
		return
	}

	var req registerRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	username, err := normalizeUsername(req.Username)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	displayName, err := cleanDisplayName(req.DisplayName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	passwordHash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		a.logger.Error("hash password", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not create your account. Please try again.")
		return
	}

	user, err := a.db.CreateUser(r.Context(), username, displayName, string(passwordHash))
	if err != nil {
		if errors.Is(err, errUsernameTaken) {
			writeError(w, http.StatusConflict, "That username is already taken. Try another one.")
			return
		}
		a.logger.Error("create user", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not create your account. Please try again.")
		return
	}

	if err := a.startSession(w, r, user); err != nil {
		a.logger.Error("start session", "error", err)
		writeError(w, http.StatusInternalServerError, "Account created, but sign-in failed. Please log in.")
		return
	}

	a.limiter.reset(key)
	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	key := "login:" + clientIP(r)
	if allowed, retry := a.limiter.allow(key, 20, 5*time.Minute); !allowed {
		w.Header().Set("Retry-After", retrySeconds(retry))
		writeError(w, http.StatusTooManyRequests, "Too many attempts. Take a breath and try again in a few minutes.")
		return
	}

	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	username := strings.ToLower(strings.TrimSpace(req.Username))
	user, passwordHash, err := a.db.UserByUsername(r.Context(), username)
	if err != nil {
		if errors.Is(err, errNotFound) {
			_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(req.Password))
			writeError(w, http.StatusUnauthorized, "Incorrect username or password.")
			return
		}
		a.logger.Error("find user", "error", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong. Please try again.")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		writeError(w, http.StatusUnauthorized, "Incorrect username or password.")
		return
	}

	if err := a.startSession(w, r, user); err != nil {
		a.logger.Error("start session", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not sign you in. Please try again.")
		return
	}

	a.limiter.reset(key)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		if err := a.db.DeleteSession(r.Context(), hashToken(cookie.Value)); err != nil {
			a.logger.Warn("delete session", "error", err)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.SecureCookies,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (a *App) startSession(w http.ResponseWriter, r *http.Request, user *User) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	expiresAt := time.Now().Add(sessionTTL)
	if err := a.db.CreateSession(r.Context(), hashToken(token), user.ID, expiresAt.UnixMilli()); err != nil {
		return err
	}
	_ = a.db.DeleteExpiredSessions(r.Context(), time.Now().UnixMilli())

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.SecureCookies,
	})
	return nil
}

// userFromRequest resolves the signed-in user from the session cookie.
func (a *App) userFromRequest(r *http.Request) (*User, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, errNotFound
	}
	return a.db.UserBySession(r.Context(), hashToken(cookie.Value), time.Now().UnixMilli())
}

func (a *App) requireUser(w http.ResponseWriter, r *http.Request) (*User, bool) {
	user, err := a.userFromRequest(r)
	if err != nil {
		if !errors.Is(err, errNotFound) {
			a.logger.Error("resolve session", "error", err)
		}
		writeError(w, http.StatusUnauthorized, "Please sign in to continue.")
		return nil, false
	}
	return user, true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func retrySeconds(d time.Duration) string {
	seconds := int(d.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}

type attemptWindow struct {
	count int
	reset time.Time
}

type attemptLimiter struct {
	mu      sync.Mutex
	entries map[string]*attemptWindow
}

func newAttemptLimiter() *attemptLimiter {
	return &attemptLimiter{entries: make(map[string]*attemptWindow)}
}

func (l *attemptLimiter) allow(key string, limit int, window time.Duration) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	if len(l.entries) > 5000 {
		for k, entry := range l.entries {
			if now.After(entry.reset) {
				delete(l.entries, k)
			}
		}
	}

	entry, ok := l.entries[key]
	if !ok || now.After(entry.reset) {
		l.entries[key] = &attemptWindow{count: 1, reset: now.Add(window)}
		return true, 0
	}
	if entry.count >= limit {
		return false, time.Until(entry.reset)
	}
	entry.count++
	return true, 0
}

func (l *attemptLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

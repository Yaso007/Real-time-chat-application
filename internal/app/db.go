package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

var (
	errNotFound      = errors.New("not found")
	errUsernameTaken = errors.New("username already taken")
)

// DB is a small SQLite-backed store. A single connection is used deliberately:
// it keeps writes serialized and avoids SQLITE_BUSY surprises for a small app.
type DB struct {
	sql *sql.DB
}

func OpenDB(path string) (*DB, error) {
	if path != ":memory:" {
		if dir := filepath.Dir(path); dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create database directory: %w", err)
			}
		}
	}

	dsn := path
	if path != ":memory:" {
		dsn = "file:" + filepath.ToSlash(path)
	}

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := sqlDB.PingContext(ctx); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	for _, pragma := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	} {
		if _, err := sqlDB.ExecContext(ctx, pragma); err != nil {
			sqlDB.Close()
			return nil, fmt.Errorf("configure database (%s): %w", pragma, err)
		}
	}

	db := &DB{sql: sqlDB}
	if err := db.migrate(ctx); err != nil {
		sqlDB.Close()
		return nil, err
	}
	if err := db.seed(ctx); err != nil {
		sqlDB.Close()
		return nil, err
	}
	return db, nil
}

func (db *DB) Close() error {
	return db.sql.Close()
}

func (db *DB) migrate(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
			display_name  TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			avatar_color  TEXT NOT NULL,
			is_system     INTEGER NOT NULL DEFAULT 0,
			created_at    INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token_hash TEXT PRIMARY KEY,
			user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at)`,
		`CREATE TABLE IF NOT EXISTS rooms (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			slug        TEXT NOT NULL UNIQUE,
			name        TEXT NOT NULL,
			description TEXT NOT NULL,
			created_at  INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS messages (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			room_id    INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
			user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			body       TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_room ON messages(room_id, id DESC)`,
	}

	for _, statement := range statements {
		if _, err := db.sql.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("migrate database: %w", err)
		}
	}
	return nil
}

func (db *DB) seed(ctx context.Context) error {
	var roomCount int
	if err := db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms`).Scan(&roomCount); err != nil {
		return fmt.Errorf("count rooms: %w", err)
	}
	if roomCount > 0 {
		return nil
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin seed: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UnixMilli()

	pulseID, err := seedUser(ctx, tx, "pulse", "Pulse", true, now)
	if err != nil {
		return err
	}
	mayaID, err := seedUser(ctx, tx, "maya", "Maya Chen", false, now)
	if err != nil {
		return err
	}
	leoID, err := seedUser(ctx, tx, "leo", "Leo Park", false, now)
	if err != nil {
		return err
	}
	ninaID, err := seedUser(ctx, tx, "nina", "Nina Rao", false, now)
	if err != nil {
		return err
	}

	generalID, err := seedRoom(ctx, tx, "general", "General", "Introductions, announcements and everything in between.", now)
	if err != nil {
		return err
	}
	designID, err := seedRoom(ctx, tx, "design", "Design", "Share work in progress, swap inspiration and geek out over details.", now)
	if err != nil {
		return err
	}
	randomID, err := seedRoom(ctx, tx, "random", "Random", "Memes, music, weekend plans and questionable hot takes.", now)
	if err != nil {
		return err
	}

	messages := []struct {
		roomID     int64
		userID     int64
		body       string
		minutesAgo int
	}{
		{generalID, pulseID, "Welcome to Pulse 👋 This is #general — introduce yourself and say hi.", 180},
		{generalID, mayaID, "Hey everyone! Just joined — this place has such good energy already ✨", 96},
		{generalID, leoID, "Welcome aboard, Maya! What are you building these days?", 90},
		{generalID, mayaID, "A tiny habit tracker. Currently fighting the urge to redesign the onboarding for the tenth time 😅", 86},
		{generalID, ninaID, "That's the law of side projects. Ship it before the redesign wins.", 80},

		{designID, pulseID, "A place to share work in progress. Screenshots, links and half-finished ideas are all welcome.", 175},
		{designID, ninaID, "Dropped a new color study in my notebook today. Chasing that late-night neon feeling.", 61},
		{designID, leoID, "The gradient on the third frame is unreal. Definitely stealing that palette for my next build.", 55},

		{randomID, pulseID, "Anything goes here. Memes, music, weekend plans, questionable hot takes.", 170},
		{randomID, leoID, "Friday question: what's the one song you can never skip?", 32},
		{randomID, mayaID, "Anything by Fred again.. right now. Instant reset button.", 27},
	}

	for _, message := range messages {
		createdAt := time.Now().Add(-time.Duration(message.minutesAgo) * time.Minute).UnixMilli()
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO messages (room_id, user_id, body, created_at) VALUES (?, ?, ?, ?)`,
			message.roomID, message.userID, message.body, createdAt,
		); err != nil {
			return fmt.Errorf("seed message: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seed: %w", err)
	}
	return nil
}

func seedUser(ctx context.Context, tx *sql.Tx, username, displayName string, system bool, now int64) (int64, error) {
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		return 0, fmt.Errorf("seed random password: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(random)), bcrypt.DefaultCost)
	if err != nil {
		return 0, fmt.Errorf("seed password hash: %w", err)
	}

	isSystem := 0
	if system {
		isSystem = 1
	}
	result, err := tx.ExecContext(ctx,
		`INSERT INTO users (username, display_name, password_hash, avatar_color, is_system, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		username, displayName, string(hash), avatarColorFor(username), isSystem, now,
	)
	if err != nil {
		return 0, fmt.Errorf("seed user %q: %w", username, err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("seed user id: %w", err)
	}
	return id, nil
}

func seedRoom(ctx context.Context, tx *sql.Tx, slug, name, description string, now int64) (int64, error) {
	result, err := tx.ExecContext(ctx,
		`INSERT INTO rooms (slug, name, description, created_at) VALUES (?, ?, ?, ?)`,
		slug, name, description, now,
	)
	if err != nil {
		return 0, fmt.Errorf("seed room %q: %w", slug, err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("seed room id: %w", err)
	}
	return id, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (*User, error) {
	var user User
	var isSystem int
	if err := row.Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.AvatarColor, &isSystem, &user.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	user.IsSystem = isSystem != 0
	return &user, nil
}

func (db *DB) CreateUser(ctx context.Context, username, displayName, passwordHash string) (*User, error) {
	now := time.Now().UnixMilli()
	result, err := db.sql.ExecContext(ctx,
		`INSERT INTO users (username, display_name, password_hash, avatar_color, created_at)
		 VALUES (?, ?, ?, ?, ?)`,
		username, displayName, passwordHash, avatarColorFor(username), now,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, errUsernameTaken
		}
		return nil, fmt.Errorf("create user: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create user id: %w", err)
	}
	return &User{
		ID:          id,
		Username:    username,
		DisplayName: displayName,
		AvatarColor: avatarColorFor(username),
		CreatedAt:   now,
	}, nil
}

func (db *DB) UserByUsername(ctx context.Context, username string) (*User, string, error) {
	var user User
	var hash string
	var isSystem int
	err := db.sql.QueryRowContext(ctx,
		`SELECT id, username, display_name, avatar_color, is_system, created_at, password_hash
		 FROM users WHERE username = ?`, username,
	).Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.AvatarColor, &isSystem, &user.CreatedAt, &hash,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", errNotFound
		}
		return nil, "", fmt.Errorf("find user: %w", err)
	}
	user.IsSystem = isSystem != 0
	return &user, hash, nil
}

func (db *DB) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(db.sql.QueryRowContext(ctx,
		`SELECT id, username, display_name, avatar_color, is_system, created_at
		 FROM users WHERE id = ?`, id,
	))
}

func (db *DB) CreateSession(ctx context.Context, tokenHash string, userID, expiresAt int64) error {
	if _, err := db.sql.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		tokenHash, userID, time.Now().UnixMilli(), expiresAt,
	); err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (db *DB) UserBySession(ctx context.Context, tokenHash string, now int64) (*User, error) {
	return scanUser(db.sql.QueryRowContext(ctx,
		`SELECT u.id, u.username, u.display_name, u.avatar_color, u.is_system, u.created_at
		 FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND s.expires_at > ?`, tokenHash, now,
	))
}

func (db *DB) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := db.sql.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (db *DB) DeleteExpiredSessions(ctx context.Context, now int64) error {
	_, err := db.sql.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now)
	return err
}

func (db *DB) ListRooms(ctx context.Context) ([]Room, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, slug, name, description FROM rooms ORDER BY id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	defer rows.Close()

	var rooms []Room
	for rows.Next() {
		var room Room
		if err := rows.Scan(&room.ID, &room.Slug, &room.Name, &room.Description); err != nil {
			return nil, fmt.Errorf("scan room: %w", err)
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

func (db *DB) RoomByID(ctx context.Context, id int64) (*Room, error) {
	var room Room
	err := db.sql.QueryRowContext(ctx,
		`SELECT id, slug, name, description FROM rooms WHERE id = ?`, id,
	).Scan(&room.ID, &room.Slug, &room.Name, &room.Description)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, fmt.Errorf("find room: %w", err)
	}
	return &room, nil
}

func (db *DB) ListMessages(ctx context.Context, roomID, before int64, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	query := `SELECT m.id, m.room_id, m.user_id, m.body, m.created_at,
	                 u.id, u.username, u.display_name, u.avatar_color, u.is_system, u.created_at
	          FROM messages m JOIN users u ON u.id = m.user_id
	          WHERE m.room_id = ?`
	args := []any{roomID}
	if before > 0 {
		query += ` AND m.id < ?`
		args = append(args, before)
	}
	query += ` ORDER BY m.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := db.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()

	var messages []Message
	for rows.Next() {
		var message Message
		var user User
		var isSystem int
		if err := rows.Scan(
			&message.ID, &message.RoomID, &message.UserID, &message.Body, &message.CreatedAt,
			&user.ID, &user.Username, &user.DisplayName, &user.AvatarColor, &isSystem, &user.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		user.IsSystem = isSystem != 0
		message.User = &user
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The query returns newest first; the UI wants oldest first.
	for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
		messages[left], messages[right] = messages[right], messages[left]
	}
	return messages, nil
}

func (db *DB) CreateMessage(ctx context.Context, roomID, userID int64, body string) (*Message, error) {
	now := time.Now().UnixMilli()
	result, err := db.sql.ExecContext(ctx,
		`INSERT INTO messages (room_id, user_id, body, created_at) VALUES (?, ?, ?, ?)`,
		roomID, userID, body, now,
	)
	if err != nil {
		return nil, fmt.Errorf("create message: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create message id: %w", err)
	}
	return &Message{
		ID:        id,
		RoomID:    roomID,
		UserID:    userID,
		Body:      body,
		CreatedAt: now,
	}, nil
}

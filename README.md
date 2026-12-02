# Pulse

A small, polished real-time chat app built with Go and WebSockets. Create an
account, pick a channel and start talking — messages, presence and typing
indicators update live without a page refresh.

This started as a way to explore WebSockets with Go and grew into a complete,
self-contained messaging app: a Go HTTP + WebSocket backend, a SQLite store and
a hand-built responsive frontend.

| Welcome | Live chat |
| --- | --- |
| ![Pulse welcome screen](docs/screenshot-auth.png) | ![Pulse chat screen](docs/screenshot-chat.png) |

<p align="center">
  <img src="docs/screenshot-mobile.png" alt="Pulse on mobile" width="320" />
</p>

## Features

- **Real accounts** — register and sign in with bcrypt-hashed passwords and
  HttpOnly session cookies.
- **Live messaging** — WebSocket delivery with server-side persistence in
  SQLite, so history survives restarts.
- **Channels** — `#general`, `#design` and `#random` are seeded on first run.
  Unread badges appear when messages arrive in another channel.
- **Presence** — see who is online in real time, in the sidebar and member list.
- **Typing indicators** — throttled, room-scoped and automatically expire.
- **Thoughtful UI** — responsive layout, keyboard shortcuts, emoji picker,
  linkified messages, date separators, avatars and a proper empty state.
- **Firm edges** — origin checks, login rate limiting, input validation, CSP
  headers, XSS-safe rendering, slow-client handling and graceful shutdown.
- **No frontend build step** — the UI is plain HTML, CSS and JavaScript embedded
  into the Go binary.

## Quick start

Requirements: Go 1.25+.

```bash
cd Real-time-chat-application
go run .
```

Open <http://localhost:8080>, choose **Create account** and start chatting.
The database is created at `data/pulse.db` on first run.

On first launch a few friendly demo messages and channels are seeded so the app
does not open empty. The demo accounts (`maya`, `leo`, `nina`) cannot be signed
into; they only exist to make the seeded conversation feel alive.

### Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `ADDR` | `:8080` | Address the HTTP server listens on. |
| `DB_PATH` | `data/pulse.db` | SQLite database location. |
| `COOKIE_SECURE` | `0` | Set to `1` when serving over HTTPS. |

Example:

```bash
ADDR=127.0.0.1:3000 DB_PATH=/tmp/pulse.db go run .
```

## How it works

```text
Browser ──HTTP──▶ Go net/http ──▶ SQLite
   │                  │
   └──WebSocket──────▶ Hub ──broadcast──▶ other browsers
```

- The frontend authenticates with a signed-in session cookie and opens
  `/ws` on load.
- A `Hub` owns all live connections. It tracks unique online users and routes
  messages, presence updates and typing events.
- Messages are validated and written to SQLite **before** being broadcast, so
  every browser receives the same persisted message.
- Messages are broadcast to every client so channels can show unread badges;
  the client only renders the message for the active channel. Typing events
  stay scoped to the room each client joined.
- WebSocket writers use buffered send channels with ping/pong keepalives. A
  client that stops reading is disconnected instead of blocking the hub.
- The browser reconnects with exponential backoff and re-syncs history after a
  dropped connection.

## API

All endpoints return JSON except the embedded static files and the WebSocket.

| Method | Path | Auth | Purpose |
| --- | --- | --- | --- |
| `GET` | `/healthz` | No | Health check. |
| `POST` | `/api/auth/register` | No | Create account and start a session. |
| `POST` | `/api/auth/login` | No | Sign in. |
| `POST` | `/api/auth/logout` | Session | Delete the current session. |
| `GET` | `/api/me` | Session | Current user. |
| `GET` | `/api/rooms` | Session | List channels. |
| `GET` | `/api/rooms/{id}/messages?before=&limit=` | Session | Latest messages (max 100). |
| `GET` | `/ws` | Session | Live WebSocket connection. |

WebSocket events sent by the browser:

```json
{ "type": "join", "roomId": 1 }
{ "type": "message", "roomId": 1, "body": "Hello!" }
{ "type": "typing", "roomId": 1 }
```

Events sent by the server: `hello`, `presence`, `joined`, `message`, `typing`,
`pong` and `error`.

## Project structure

```text
.
├── main.go                  # configuration, server lifecycle, graceful shutdown
├── internal/app/
│   ├── app.go               # routes, middleware, static files, JSON helpers
│   ├── auth.go              # sessions, register/login/logout, rate limiting
│   ├── db.go                # SQLite schema, queries, seed data
│   ├── hub.go               # WebSocket hub, clients, presence, typing
│   ├── models.go            # API and event types
│   ├── validate.go          # input validation and avatar colours
│   ├── app_test.go          # REST + WebSocket integration tests
│   └── web/                 # embedded frontend
│       ├── index.html
│       ├── styles.css
│       └── app.js
├── docs/                    # screenshots
└── data/                    # created at runtime (gitignored)
```

## Testing

```bash
go test ./...
go test -race ./...
```

The integration tests cover the account flow, validation, channel history,
WebSocket authentication, presence and live message delivery between two users.

## Notes

- Sessions last seven days and are stored hashed in SQLite.
- Login attempts are rate limited per client IP.
- Set `COOKIE_SECURE=1` in production when the app is behind HTTPS.
- The app is intentionally dependency-light: only WebSocket, bcrypt and a pure
  Go SQLite driver.

Have a good conversation.

# URL Shortener

A full-stack URL shortener built with **Go, Gin, PostgreSQL, Redis, React, and Vite**.

It provides authenticated link management, public short-link redirects, persistent storage, Redis caching, and URL safety checks. The repository is a work in progress and is intended as a portfolio project.

## Features

- **Short-link creation** — generate seven-character random codes for validated HTTP and HTTPS URLs.
- **User accounts** — email/password signup, login, and logout.
- **Private link management** — list, retrieve, and delete links belonging to the authenticated user.
- **Public redirects** — redirect visitors to the original destination without requiring authentication.
- **Persistent storage** — PostgreSQL stores users, sessions, and URLs.
- **Caching** — Redis caches redirect lookups and supports rate limiting and Safe Browsing verdict caching.
- **URL safety** — local domain blocklist, optional Google Safe Browsing integration, and redirect-time blocklist checks.
- **API protection** — request body limits, rate limiting, security headers, and bounded HTTP server timeouts.
- **Frontend** — React interface for authentication and link management.

## Architecture

```text
                 Browser
                    |
             React + Vite UI
                    |
               HTTP / JSON
                    |
              Go + Gin API
               /         \
              /           \
        PostgreSQL       Redis
        - users          - redirect cache
        - sessions       - rate-limit counters
        - URLs           - Safe Browsing verdicts
              |
        Public redirect
              |
        Original website
```

PostgreSQL is the source of truth. Redis is used as a cache and supporting service; cached redirect data is repopulated from PostgreSQL on a cache miss. Link ownership is enforced by the backend for management operations.

## Tech Stack

| Area | Technology |
|---|---|
| Backend language | Go 1.26.0 |
| HTTP framework | Gin |
| Database | PostgreSQL |
| Database driver | pgx |
| Cache and rate limiting | Redis, go-redis |
| Authentication | Argon2id password hashing and database-backed bearer sessions |
| Frontend | React 19, Vite |
| Frontend quality | ESLint, Vitest, Testing Library |
| Backend quality | Go tests, race detector, `go vet` |

## API

All management endpoints require an `Authorization: Bearer <token>` header. Obtain a session token through signup or login. Public redirects do not require authentication.

| Method | Endpoint | Description | Auth |
|---|---|---|---|
| `GET` | `/health/live` | Liveness: the process is running. Use for restart checks | No |
| `GET` | `/health/ready` | Readiness: PostgreSQL and Redis respond (200 or 503). Use for traffic routing | No |
| `GET` | `/health` | Same as `/health/ready` | No |
| `GET` | `/:code` | Redirect to the original URL | No |
| `POST` | `/api/auth/signup` | Create an account | No |
| `POST` | `/api/auth/login` | Sign in and create a session | No |
| `POST` | `/api/auth/logout` | End the current session | Yes |
| `POST` | `/api/url/shorten` | Create a short link | Yes |
| `GET` | `/api/url/` | List the current user's links | Yes |
| `GET` | `/api/url/shortened/:shortURL` | Retrieve one of the user's links | Yes |
| `DELETE` | `/api/url/shortened/:shortURL` | Delete one of the user's links | Yes |

### Example: Create a Short Link

Request:

```http
POST /api/url/shorten
Authorization: Bearer <token>
Content-Type: application/json

{
  "long_url": "https://example.com/articles/hello-world"
}
```

Successful response:

```json
{
  "short_url": "http://localhost:8080/Ab12Cd3"
}
```

The API returns a full short URL using the configured `BaseURL`. The list endpoint accepts optional `limit` and `offset` query parameters (default limit: 50; maximum: 100).

## Project Structure

```text
.
├── .github/
│   └── workflows/
│       └── ci.yml
├── backend/
│   ├── migrations/
│   ├── *.go
│   ├── go.mod
│   ├── go.sum
│   ├── .env.example
│   └── blocklist.example.txt
├── frontend/
│   ├── src/
│   ├── public/
│   ├── package.json
│   └── .env.example
└── README.md
```

The backend is a Go module located in `backend/`; run Go commands from that directory. The frontend is a separate Vite application in `frontend/`.

## Getting Started

### Prerequisites

- Go version compatible with `backend/go.mod` (currently Go 1.26.0)
- Node.js 22 or a compatible version for Vite 8
- PostgreSQL
- Redis

### 1. Configure PostgreSQL and Redis

Create a PostgreSQL database (the example uses `url_shortener`) and make sure PostgreSQL and Redis are running.

### 2. Configure the Backend

```bash
cd backend
cp .env.example .env
cp blocklist.example.txt blocklist.txt
```

Edit `backend/.env` with your database credentials and Redis settings. Set `BaseURL` to the public base URL where short links will be served. For local development, the example is `http://localhost:8080`.

Apply the migrations in order:

```bash
psql -h localhost -U your_db_user -d url_shortener -f migrations/001_create_urls.sql
psql -h localhost -U your_db_user -d url_shortener -f migrations/002_users_api_keys_ownership.sql
psql -h localhost -U your_db_user -d url_shortener -f migrations/003_passwords_sessions.sql
```

Use the actual database host, user, and database name from your configuration.

### 3. Start the Backend

From the `backend/` directory:

```bash
go run .
```

The example configuration binds to `localhost:8080`.

### 4. Configure and Start the Frontend

In a second terminal, from the repository root:

```bash
cd frontend
cp .env.example .env.development
npm install
npm run dev
```

Open the local URL printed by Vite. The default frontend API configuration uses the same origin; set `VITE_API_URL` in the frontend environment when the API is hosted on a different origin. Set `VITE_SHORT_BASE` to the base URL used to display generated short links.

## Configuration

Backend configuration is documented in `backend/.env.example`.

| Variable | Purpose |
|---|---|
| `SessionCleanupInterval` | How often expired sessions are deleted (default `1h`) |
| `PORT` | Backend listening port, 1–65535 (required) |
| `HOST` | Backend listening host (optional; empty means all interfaces) |
| `BaseURL` | Public base URL used to generate short links |
| `DBHost`, `DBPort`, `DBUser`, `DBPassword`, `DBName`, `DBSSLMode` | PostgreSQL connection |
| `CacheHost`, `CachePort`, `CachePassword`, `CacheDB`, `CacheTLS` | Redis connection |
| `CacheTTL` | Redirect cache lifetime |
| `BlocklistFile` | Local blocked-domain list |
| `SafeBrowsingAPIKey` | Optional Google Safe Browsing API key |
| `SafeBrowsingFailClosed` | Whether link creation fails when Safe Browsing is unavailable |

The frontend environment example is `frontend/.env.example`. Vite-exposed variables must use the `VITE_` prefix.

Never commit real credentials, local `.env` files, or production secrets.

## Tests and Quality Checks

### Backend

Run basic Go tests from `backend/`:

```bash
cd backend
go test ./...
```

The CI workflow also runs integration tests against PostgreSQL and Redis:

```bash
go vet -tags integration ./...
go test -race -count=1 -tags integration -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

The integration-tagged tests require the configured PostgreSQL and Redis services and their test environment variables.

### Frontend

Run from `frontend/`:

```bash
npm ci
npm run lint
npm test
npm run build
```

GitHub Actions runs backend and frontend checks on pushes to `main` and pull requests.

## Current Status and Scope

This project is under active development. The current implementation includes account authentication, per-user URL management, public redirects, PostgreSQL persistence, Redis caching, rate limiting, URL safety checks, and a React frontend.

It is not presented as a production-ready hosted service. Before public deployment, review the production configuration, TLS and reverse-proxy setup, database and Redis security, operational monitoring, backup/restore procedures, and abuse-prevention policies.
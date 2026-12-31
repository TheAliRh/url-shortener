# URL Shortener

A full-stack URL shortener built with **Go, Gin, PostgreSQL, Redis, React, and Vite**.

It provides authenticated link management, public short-link redirects, persistent storage, Redis caching, and URL safety checks. The repository is a work in progress and is intended as a portfolio project.

## Run with Docker Compose

Needs Docker with Compose v2. From the repository root:

```bash
cp .env.example .env
# set POSTGRES_PASSWORD in .env, for example to the output of: openssl rand -hex 24
docker compose up --build -d
```

Open http://localhost:8080. Nginx serves the front end and forwards the API, health checks and short links to the backend. Only Nginx is published, and only on this machine.

Startup order: PostgreSQL and Redis become healthy, `migrate` applies pending migrations and exits, then the backend and front end start. The backend never migrates by itself.

| Task | Command |
| --- | --- |
| Status | `docker compose ps -a` |
| Logs | `docker compose logs -f backend` |
| Stop, keeping data | `docker compose down` |
| Stop and **delete all data** | `docker compose down -v` |
| Update after pulling | `docker compose up --build -d` |
| Run migrations only | `docker compose run --rm migrate` |
| Migration status | `docker compose run --rm migrate migrate status` |
| Database backup | `docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' > backup.sql` |

Back up before an update that includes migrations. Redis holds only cache entries and rate limits, so it has no volume.

### Troubleshooting

- **Backend does not start:** check `docker compose logs migrate`. A failed migration blocks the backend.
- **Password authentication failed:** PostgreSQL sets the password only when the volume is first created. Restore the old value in `.env`, or delete the data with `docker compose down -v`.
- **Port already in use:** change `APP_PORT` and `BASE_URL` together.
- **Unhealthy backend:** `curl http://localhost:8080/health/ready` and check the backend log for `readiness check failed`.

This is a local baseline without TLS. Before exposing it, put HTTPS in front and set `BASE_URL` to the public address. A proxy in front of Nginx also needs Nginx's real-IP settings, or all visitors share its address for rate limiting.

`scripts/smoke-test.sh` builds a separate test stack and checks it end to end (needs `curl`, `jq` and port 18080).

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

Create or upgrade the database schema (only the `DB*` settings are needed):

```bash
go run . migrate          # apply pending migrations
go run . migrate status   # list applied and pending migrations
```

The server never changes the schema on startup, so run this before starting a new version. With a built binary, use `./url-shortener migrate`.

**Existing database set up with `psql`:** back it up, then run `migrate`. The first three migrations are safe to run again and record the current version.

**Adding a migration:** create `backend/migrations/004_description.sql` starting with `-- +goose Up`, using the next number. Never edit or renumber a migration that has been applied. There are no down migrations: fix mistakes with a new migration, or restore a backup. Each file runs in one transaction; if it fails, it is rolled back and later files are not run.

### 3. Start the Backend

From the `backend/` directory:

```bash
go run .
```

The example configuration binds to `localhost:8080`.

Logs are JSON on standard error. Every response carries `X-Request-ID`; search the logs for that `request_id` to trace a request. Set `GIN_MODE=debug` to run Gin in debug mode.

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
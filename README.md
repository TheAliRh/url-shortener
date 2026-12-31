# URL Shortener

A full-stack URL shortener built with **Go, Gin, PostgreSQL, Redis, React, and Vite**.

URL Shortener provides authenticated link management, public short-link redirects, persistent storage, Redis caching, rate limiting, and URL safety checks. It is designed as a self-hostable application with a Docker Compose deployment.

[**Latest Release: v1.0.0**](https://github.com/TheAliRh/url-shortener/releases/tag/v1.0.0)

## Features

- **URL shortening** — Generate seven-character random codes for validated HTTP and HTTPS URLs.
- **User authentication** — Email/password signup, login, and logout.
- **Private link management** — Create, list, retrieve, and delete links belonging to the authenticated user.
- **Public redirects** — Redirect visitors to original URLs without requiring authentication.
- **PostgreSQL persistence** — Store users, sessions, and URLs.
- **Redis caching** — Cache redirect lookups and support rate limiting and Safe Browsing verdict caching.
- **URL safety** — Local domain blocklist, optional Google Safe Browsing integration, and redirect-time blocklist checks.
- **API protection** — Request body limits, rate limiting, security headers, and bounded HTTP server timeouts.
- **Health checks** — Separate liveness and readiness endpoints.
- **Database migrations** — Explicit schema migration workflow.
- **Frontend** — React interface for authentication and link management.
- **Containerized deployment** — Docker Compose configuration for the complete application.

## Tech Stack

| Component | Technology |
|---|---|
| Backend language | Go 1.26 |
| HTTP framework | Gin |
| Database | PostgreSQL |
| Database driver | pgx |
| Cache | Redis |
| Redis client | go-redis |
| Authentication | Argon2id, database-backed bearer sessions |
| Frontend | React 19 |
| Frontend tooling | Vite |
| Frontend testing | Vitest, Testing Library |
| Backend quality | Go tests, race detector, `go vet` |
| Deployment | Docker, Docker Compose, Nginx |
| CI | GitHub Actions |

## Architecture

```text
                  Browser
                     |
                     v
              Nginx / Frontend
                     |
                HTTP / JSON
                     |
                     v
                Go + Gin API
                 /       \
                /         \
               v           v
          PostgreSQL      Redis
          - Users         - Redirect cache
          - Sessions      - Rate-limit counters
          - URLs           - Safety verdict cache
                |
                v
          Public Redirect
                |
                v
          Original Website
```

PostgreSQL is the source of truth for application data. Redis provides caching and supporting functionality.

The backend enforces link ownership for management operations. Public redirects do not require authentication.

Database migrations are executed explicitly by the migration command or Docker Compose migration service. The backend does not automatically modify the database schema on startup.

## Getting Started

### Option 1: Docker Compose (Recommended)

#### Prerequisites

- Docker
- Docker Compose v2

#### 1. Clone the repository

```bash
git clone https://github.com/TheAliRh/url-shortener.git
cd url-shortener
```

#### 2. Configure environment variables

```bash
cp .env.example .env
```

Generate a strong PostgreSQL password:

```bash
openssl rand -hex 24
```

Set the generated value as `POSTGRES_PASSWORD` in `.env`.

#### 3. Start the application

```bash
docker compose up --build -d
```

#### 4. Open the application

Visit:

```text
http://localhost:8080
```

Nginx serves the frontend and forwards API requests, health checks, and short-link requests to the backend.

Only the frontend/Nginx service is published, bound to localhost by default.

### Docker Compose Commands

| Task | Command |
|---|---|
| Check services | `docker compose ps -a` |
| View backend logs | `docker compose logs -f backend` |
| View all logs | `docker compose logs -f` |
| Stop services | `docker compose down` |
| Rebuild and update | `docker compose up --build -d` |
| Run migrations | `docker compose run --rm migrate` |
| Check migration status | `docker compose run --rm migrate migrate status` |
| Backup database | `docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' > backup.sql` |
| Remove services and data | `docker compose down -v` |

**Warning:** `docker compose down -v` deletes the PostgreSQL volume and all stored application data.

Back up the database before deploying updates that include migrations.

Redis stores cache entries and rate-limit data; it does not use a persistent volume in the default Compose configuration.

## Option 2: Local Development

### Prerequisites

- Go version compatible with `backend/go.mod` (currently Go 1.26)
- Node.js 22 or a compatible version for Vite 8
- PostgreSQL
- Redis

### 1. Configure the Backend

```bash
cd backend

cp .env.example .env
cp blocklist.example.txt blocklist.txt
```

Configure the database, Redis, server port, and base URL in `backend/.env`.

For local development, the example base URL is:

```text
http://localhost:8080
```

### 2. Run Database Migrations

From the `backend/` directory:

```bash
go run . migrate
```

Check migration status:

```bash
go run . migrate status
```

Migrations must be applied before starting a new application version. The server does not automatically migrate the database on startup.

### 3. Start the Backend

```bash
go run .
```

The backend uses the configuration in `backend/.env`.

Logs are written as JSON to standard error. Responses include an `X-Request-ID` header to help correlate requests with logs.

### 4. Start the Frontend

Open another terminal:

```bash
cd frontend

cp .env.example .env.development
npm install
npm run dev
```

Open the local URL printed by Vite.

The frontend uses Vite environment variables for API and short-link configuration. See `frontend/.env.example`.

## API Reference

Management endpoints require an authenticated bearer token.

Obtain a session token through signup or login, then include it in requests:

```http
Authorization: Bearer <token>
```

### Endpoints

| Method | Endpoint | Description | Authentication |
|---|---|---|---|
| GET | `/health/live` | Liveness check | No |
| GET | `/health/ready` | Readiness check | No |
| GET | `/health` | Readiness check | No |
| GET | `/:code` | Redirect to original URL | No |
| POST | `/api/auth/signup` | Create an account | No |
| POST | `/api/auth/login` | Authenticate a user | No |
| POST | `/api/auth/logout` | End the current session | Yes |
| POST | `/api/url/shorten` | Create a short link | Yes |
| GET | `/api/url/` | List the current user's links | Yes |
| GET | `/api/url/shortened/:shortURL` | Retrieve a short link | Yes |
| DELETE | `/api/url/shortened/:shortURL` | Delete a short link | Yes |

### Example: Create a Short Link

Request:

```http
POST /api/url/shorten
Authorization: Bearer <token>
Content-Type: application/json
```

```json
{
  "long_url": "https://example.com/articles/hello-world"
}
```

Example response:

```json
{
  "short_url": "http://localhost:8080/Ab12Cd3"
}
```

The returned URL uses the configured `BaseURL`.

The link listing endpoint supports pagination through optional `limit` and `offset` query parameters.

- Default limit: `50`
- Maximum limit: `100`

## Project Structure

```text
url-shortener/
├── .github/
│   └── workflows/
│       └── ci.yml
│
├── backend/
│   ├── migrations/
│   ├── *.go
│   ├── go.mod
│   ├── go.sum
│   ├── .env.example
│   └── blocklist.example.txt
│
├── frontend/
│   ├── src/
│   ├── public/
│   ├── package.json
│   └── .env.example
│
├── nginx/
├── scripts/
│   └── smoke-test.sh
│
├── .env.example
├── compose.yaml
└── README.md
```

The backend and frontend are maintained as separate applications:

- `backend/` contains the Go API, database access, migrations, and business logic.
- `frontend/` contains the React application.
- `nginx/` contains the frontend/reverse-proxy configuration.
- `scripts/` contains deployment and smoke-testing utilities.

## Configuration

### Docker Compose Configuration

The root `.env.example` contains the variables used by Docker Compose.

| Variable | Description |
|---|---|
| `POSTGRES_PASSWORD` | PostgreSQL password (required) |
| `POSTGRES_USER` | PostgreSQL username |
| `POSTGRES_DB` | PostgreSQL database name |
| `APP_PORT` | Local application port |
| `BASE_URL` | Base URL used to generate short links |
| `SAFE_BROWSING_API_KEY` | Optional Google Safe Browsing API key |

### Backend Configuration

Backend configuration is documented in `backend/.env.example`.

Important settings include:

| Variable | Description |
|---|---|
| `PORT` | Backend listening port (required) |
| `HOST` | Backend listening host |
| `BaseURL` | Public base URL for generated short links |
| `DBHost`, `DBPort`, `DBUser`, `DBPassword`, `DBName`, `DBSSLMode` | PostgreSQL connection settings |
| `CacheHost`, `CachePort`, `CachePassword`, `CacheDB`, `CacheTLS` | Redis connection settings |
| `CacheTTL` | Redirect cache lifetime |
| `BlocklistFile` | Local blocked-domain list |
| `SafeBrowsingAPIKey` | Optional Google Safe Browsing API key |
| `SafeBrowsingFailClosed` | Controls behavior when Safe Browsing is unavailable |
| `SessionCleanupInterval` | Expired-session cleanup interval |
| `TrustedProxies` | Trusted proxy addresses or CIDR ranges |

Refer to the example environment files for the complete configuration and default values.

Never commit real credentials, local `.env` files, or production secrets.

## Database Migrations

Migrations are maintained in `backend/migrations/`.

Apply pending migrations:

```bash
cd backend
go run . migrate
```

Check migration status:

```bash
go run . migrate status
```

When adding a migration:

1. Create a new numbered SQL file.
2. Start the migration with the required `-- +goose Up` directive.
3. Never edit or renumber a migration that has already been applied.
4. Use a new migration to correct an existing schema change.

The migration workflow is explicit: the application does not automatically modify the database schema when it starts.

## Testing and Quality Checks

### Backend

Run from `backend/`:

```bash
go test ./...
```

Run static analysis:

```bash
go vet ./...
```

The integration tests use PostgreSQL and Redis and require the integration test configuration.

Example integration commands:

```bash
go vet -tags integration ./...

go test -race -count=1 -tags integration -coverprofile=coverage.out ./...

go tool cover -func=coverage.out
```

### Frontend

Run from `frontend/`:

```bash
npm ci
npm run lint
npm test
npm run build
```

### End-to-End Smoke Test

The repository includes a Docker-based smoke test:

```bash
scripts/smoke-test.sh
```

It builds a separate test stack and checks the application end to end. It requires `curl`, `jq`, and an available port `18080`.

### Continuous Integration

GitHub Actions runs the project's backend and frontend quality checks on pushes to `main` and pull requests.

The workflow includes automated checks such as Go tests, race detection, frontend linting and tests, image builds, and deployment smoke testing.

## Deployment and Security Notes

The default Docker Compose setup is intended as a local deployment baseline, not a fully hardened public production environment.

Before exposing the application publicly:

- Configure HTTPS and TLS termination.
- Set `BASE_URL` to the actual public address.
- Review trusted proxy and Nginx real-IP configuration.
- Secure PostgreSQL and Redis.
- Configure production secrets and environment variables.
- Establish database backup and restore procedures.
- Configure monitoring, logging, and alerting.
- Review rate limits, abuse prevention, and URL safety policies.

If another reverse proxy is placed in front of Nginx, configure real client IP forwarding correctly. Otherwise, rate limiting may identify all visitors by the proxy's address.

## Release

The first stable MVP release is:

**[v1.0.0 — GitHub Release](https://github.com/TheAliRh/url-shortener/releases/tag/v1.0.0)**

The release represents the first completed MVP milestone, including the core application workflows, backend and frontend integration, database migrations, automated checks, and reproducible Docker Compose deployment.

The release currently provides the source code rather than separate precompiled binary packages.

## License

No license is currently specified. Unless a license is added to the repository, do not assume that the source code is available for unrestricted reuse.
# URL Shortener — Architecture, Data Model, and Project Status

> **Document status:** Reviewed against the repository on 2026-12-29  
> **Repository:** [TheAliRh/url-shortener](https://github.com/TheAliRh/url-shortener)  
> **Branch:** `main`  
> **Reviewed commit:** [`24edb6ac5743dc2d05758f68a389c5344038798e`](https://github.com/TheAliRh/url-shortener/commit/24edb6ac5743dc2d05758f68a389c5344038798e)  
> **Latest verified CI run:** [Run 52383055087](https://github.com/TheAliRh/url-shortener/actions/runs/52383055087)  
> **Project classification:** Full-stack URL-shortening application / portfolio project  
> **Current maturity:** Functional MVP foundation; not production-ready

This document describes the implementation at the reviewed commit. It separates implemented behavior from known limitations and future work. If the code changes, update this document from the source rather than treating it as a specification.

---

## 1. Project purpose and scope

The application lets registered users create and manage short links. Visitors can open a short link without signing in and are redirected to its destination.

### Implemented user capabilities

- Create an account with an email address and password.
- Sign in and receive a bearer session token.
- Sign out and invalidate the current session.
- Create short links for validated HTTP and HTTPS destinations.
- List the authenticated user's links with pagination.
- Retrieve or delete a link only when the authenticated user owns it.
- Redirect visitors from a public short code to its destination.

### Implemented supporting capabilities

- PostgreSQL persistence for users, sessions, and URLs.
- Redis caching for public URL lookups.
- Redis-backed request rate limiting and Safe Browsing verdict caching.
- Local blocked-domain checks and optional Google Safe Browsing integration.
- Request-body limits, security headers, and bounded HTTP server timeouts.
- Backend integration tests using PostgreSQL and Redis.
- Frontend tests, linting, and production build checks in CI.

### Explicitly outside the current scope

The repository description mentions analytics, but the reviewed implementation does not provide click-event collection, an analytics API, or an analytics dashboard. These are future product features, not completed functionality.

The application is intentionally a modular monolith. Microservices, Kubernetes, Kafka, and other distributed infrastructure are not current requirements.

---

## 2. Technology stack

| Layer | Technology | Responsibility |
|---|---|---|
| Backend language | Go 1.26.0 | Application logic and HTTP server |
| HTTP framework | Gin | Routing, middleware, request binding, and responses |
| Relational database | PostgreSQL | Persistent users, sessions, API-key records, and URLs |
| PostgreSQL driver | pgx v5 | Connection pool and SQL operations |
| Cache / supporting store | Redis 7-compatible | URL cache, rate-limit state, Safe Browsing verdict cache |
| Redis client | go-redis v9 | Redis operations |
| Frontend | React 19 | Browser interface |
| Frontend tooling | Vite 8 | Development server and production build |
| Frontend quality | ESLint, Vitest, Testing Library | Static checks and UI tests |
| Backend quality | Go testing, `go vet`, race detector | Unit and integration checks |
| CI | GitHub Actions | Automated backend and frontend checks |

The backend is a Go module in `backend/`. The frontend is a separate npm project in `frontend/`.

---

## 3. Repository layout

The following is a logical view of the important source files. It omits generated files and individual test helpers where they do not change the architecture.

```text
url-shortener/
├── .github/
│   └── workflows/
│       └── ci.yml
│
├── backend/
│   ├── main.go
│   ├── config.go
│   ├── schema.go
│   ├── errors.go
│   ├── http-errors.go
│   │
│   ├── auth.go
│   ├── auth-handlers.go
│   ├── password.go
│   │
│   ├── url-management.go
│   ├── redirect.go
│   ├── urlsafety.go
│   │
│   ├── database-connection.go
│   ├── database-manager.go
│   ├── cache-connection.go
│   ├── cache-manager.go
│   ├── rate-limit.go
│   │
│   ├── bodylimit.go
│   ├── securityheaders.go
│   ├── utilities.go
│   │
│   ├── migrations/
│   │   ├── 001_create_urls.sql
│   │   ├── 002_users_api_keys_ownership.sql
│   │   └── 003_passwords_sessions.sql
│   │
│   ├── *_test.go
│   ├── Makefile
│   ├── go.mod
│   ├── go.sum
│   ├── .env.example
│   ├── .env.test.example
│   └── blocklist.example.txt
│
├── frontend/
│   ├── src/
│   ├── package.json
│   ├── package-lock.json
│   ├── vite.config.js
│   └── .env.example
│
├── docs/
│   └── url-shortener-architecture-and-status.md
│
├── .gitignore
└── README.md
```

### Main backend responsibilities

| File / area | Responsibility |
|---|---|
| `main.go` | Loads optional `.env`, validates server and base-URL configuration, initializes dependencies, creates the router, and manages graceful shutdown |
| `config.go` | Validates the server listen address and public base URL |
| `auth.go` | Bearer-token authentication and API-key lookup |
| `auth-handlers.go` | Signup, login, logout, session creation, and session lookup |
| `password.go` | Argon2id password hashing and verification |
| `url-management.go` | URL creation orchestration, code generation, ownership-aware reads/deletes, and cache coordination |
| `redirect.go` | Public short-code lookup and redirect response |
| `urlsafety.go` | Destination validation support, local blocklist, IDNA normalization, and Google Safe Browsing integration |
| `database-connection.go` | PostgreSQL pool initialization and shutdown |
| `database-manager.go` | Typed URL SQL operations and row scanning |
| `cache-connection.go` | Redis client configuration, connectivity check, and shutdown |
| `cache-manager.go` | URL cache serialization, reads/writes/deletes, and TTL |
| `rate-limit.go` | Redis-backed GCRA rate limiting |
| `migrations/` | SQL schema changes applied manually in order |

The backend uses `package main` across its Go files. It is one deployable application, not a set of independently deployable services.

---

## 4. High-level architecture

```mermaid
flowchart TD
    Browser[React frontend]
    API[Go application / Gin]
    Auth[Authentication]
    URL[URL management]
    Safety[URL safety]
    Redirect[Public redirect]
    DB[(PostgreSQL)]
    Redis[(Redis)]
    SB[Google Safe Browsing]
    Blocklist[Local blocklist]

    Browser -->|HTTP / JSON + Bearer token| API
    API --> Auth
    API --> URL
    API --> Redirect
    Auth --> DB
    URL --> Safety
    URL --> DB
    URL --> Redis
    Safety --> Blocklist
    Safety -->|Optional lookup| SB
    Redirect --> Redis
    Redirect --> DB
    Redirect --> Blocklist
    Auth --> Redis
```

### Architectural decisions

- **Go monolith:** HTTP handlers and application logic run in one backend process.
- **PostgreSQL is the source of truth:** Redis is not authoritative storage.
- **Redis is an optimization and supporting dependency:** it stores redirect cache entries and rate-limit / Safe Browsing state.
- **Frontend/backend separation:** React communicates with Gin over HTTP using JSON.
- **Explicit data-access functions:** URL persistence uses typed functions and explicit SQL rather than reflection-driven query construction.

This architecture is appropriate for the current MVP. Splitting it into services would add complexity without a demonstrated scaling or ownership requirement.

---

## 5. Request and data flows

### 5.1 Signup and login

1. The browser sends email and password to the authentication API.
2. The backend validates the request and normalizes the email to lowercase.
3. Passwords are hashed with Argon2id. Concurrent hashing is bounded to limit memory pressure.
4. The user record is stored in PostgreSQL.
5. The backend generates a random session token with the `st_` prefix.
6. Only the token hash is stored in the `sessions` table.
7. The plaintext token is returned once to the client and used as a bearer token for authenticated requests.
8. Sessions expire after seven days. Authentication checks the expiry timestamp in PostgreSQL.

Login failures use a generic response for unknown accounts and incorrect passwords. A dummy password hash is verified for unknown accounts to reduce account-enumeration timing differences.

### 5.2 Creating a short URL

1. The authenticated client sends `long_url` to `POST /api/url/shorten`.
2. Middleware applies request limits and authenticates the bearer token.
3. The backend validates the destination URL and permits HTTP or HTTPS schemes.
4. URL-safety checks run:
   - Local blocklist check.
   - Hostname normalization using IDNA.
   - Optional Google Safe Browsing lookup.
5. The backend generates a random seven-character code.
6. A typed PostgreSQL insert stores the code, destination, timestamps, and owner ID.
7. A unique-code collision causes a retry, up to five attempts.
8. The full short URL is returned using the configured `BaseURL`.

### 5.3 Redirecting a visitor

1. A visitor requests `/<code>`.
2. The handler validates the code format before storage lookup.
3. The backend checks Redis.
4. On a cache miss or cache read failure, it queries PostgreSQL.
5. A successful database result is written to Redis for subsequent requests.
6. The destination is checked against the current in-memory local blocklist.
7. If the destination is allowed, the server returns `302 Found`.
8. If the destination is blocked, the server returns a disabled-link page with `410 Gone`.

The redirect endpoint is public and does not require authentication.

### 5.4 Listing, retrieving, and deleting links

- Listing is filtered by the authenticated user's ID and ordered newest first.
- Pagination accepts `limit` and `offset`; defaults are 50 and 0, with a maximum limit of 100.
- Retrieving a link includes both its short code and owner ID in the SQL condition.
- Deleting a link also includes both its short code and owner ID in the SQL condition.
- A link belonging to another user is reported as not found, avoiding disclosure of its existence.
- Successful deletion triggers Redis cache invalidation. Cache invalidation failures are logged but do not currently fail the delete response.

---

## 6. HTTP API

The following routes are registered by `newRouter()` in `backend/main.go`.

| Method | Path | Authentication | Purpose |
|---|---|---|---|
| `GET` | `/health` | No | Basic process health response |
| `GET` | `/:code` | No | Public short-link redirect |
| `GET` | `/favicon.ico` | No | Returns `204 No Content` |
| `POST` | `/api/auth/signup` | No | Create account and session |
| `POST` | `/api/auth/login` | No | Authenticate and create session |
| `POST` | `/api/auth/logout` | Yes | Invalidate the current session |
| `POST` | `/api/url/shorten` | Yes | Create a short URL |
| `GET` | `/api/url/` | Yes | List the caller's URLs |
| `GET` | `/api/url/shortened/:shortURL` | Yes | Retrieve a URL owned by the caller |
| `DELETE` | `/api/url/shortened/:shortURL` | Yes | Delete a URL owned by the caller |

Authenticated endpoints accept:

```http
Authorization: Bearer <session-token-or-api-key>
```

The API-key authentication lookup exists in the backend, and the schema contains an `api_keys` table. However, the reviewed router does not expose API-key creation, listing, or revocation endpoints. Do not describe API-key self-service management as an implemented UI/API feature.

---

## 7. Data model and persistence

PostgreSQL is authoritative. The schema is defined by three SQL migration files.

### 7.1 `users`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `email` | Account email; unique, including case-insensitive uniqueness |
| `password_hash` | Nullable Argon2id password hash |
| `created_at` | Account creation timestamp |

Passwords are nullable to support legacy users created before password-based signup.

### 7.2 `urls`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `short_url` | Unique short code |
| `long_url` | Original destination |
| `created_at` | Creation timestamp |
| `updated_at` | Last update timestamp |
| `user_id` | Owner; references `users.id` |

The `(user_id, id DESC)` index supports listing a user's newest URLs.

### 7.3 `sessions`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `user_id` | Session owner |
| `token_hash` | Unique hash of the bearer token |
| `created_at` | Session creation timestamp |
| `expires_at` | Session expiration timestamp |

Session tokens are random values. The plaintext token is not persisted.

### 7.4 `api_keys`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `user_id` | Key owner |
| `key_hash` | Unique SHA-256 hash of the API key |
| `prefix` | Display prefix |
| `name` | Optional key name |
| `created_at` | Creation timestamp |
| `last_used_at` | Last observed use |
| `revoked_at` | Revocation timestamp |

The backend can authenticate an API key by its hash and updates `last_used_at` during lookup. The current HTTP router does not provide key-management endpoints.

### 7.5 Redis keys and values

Redis has multiple responsibilities:

1. **URL cache:** short code → serialized URL record, with a configurable TTL and ±10% jitter.
2. **GCRA rate-limit state:** per-IP and per-user keys for API, creation, and redirect limits.
3. **Authentication counters:** signup/login abuse counters.
4. **Safe Browsing verdict cache:** cached verdicts keyed by a hash of the checked URL.

Redis is not the system of record. Redirect lookups can fall back to PostgreSQL when the cache misses or errors.

### 7.6 Migrations

| Migration | Change |
|---|---|
| `001_create_urls.sql` | Creates the original `urls` table |
| `002_users_api_keys_ownership.sql` | Creates users and API keys, assigns legacy URLs to a legacy user, and adds URL ownership |
| `003_passwords_sessions.sql` | Adds password hashes, case-insensitive email uniqueness, and sessions |

The README instructs operators to apply these SQL files manually and in order. A dedicated migration runner for normal application startup/deployment is not implemented in the reviewed code.

---

## 8. Configuration

Backend configuration is read from environment variables. `godotenv.Load()` loads a local `.env` file when present. A missing `.env` file is allowed; deployment environments can inject variables directly. Other `.env` loading errors are fatal.

Variable names are case-sensitive on common deployment environments. Preserve the exact names shown below.

| Variable | Required? | Purpose |
|---|---:|---|
| `PORT` | Yes | HTTP listen port; integer from 1 to 65535 |
| `HOST` | No | Listen host; empty means all interfaces |
| `BaseURL` | Yes | Public URL base used to construct short links |
| `DBHost` | Yes | PostgreSQL host |
| `DBPort` | Yes | PostgreSQL port |
| `DBUser` | Yes | PostgreSQL user |
| `DBPassword` | Yes | PostgreSQL password |
| `DBName` | Yes | PostgreSQL database |
| `DBSSLMode` | Yes / driver-configured | PostgreSQL SSL mode |
| `CacheHost` | Yes | Redis host |
| `CachePort` | Yes | Redis port |
| `CachePassword` | No | Redis password |
| `CacheDB` | No | Redis database index; defaults to `0` |
| `CacheTLS` | No | Set to `true` to enable Redis TLS (minimum TLS 1.2) |
| `CacheTTL` | No | URL cache lifetime; defaults to 24 hours, minimum 1 minute |
| `BlocklistFile` | No | Path to local blocked-domain list |
| `SafeBrowsingAPIKey` | No | Optional Google Safe Browsing API key |
| `SafeBrowsingFailClosed` | No | If `true`, fail URL creation when Safe Browsing is unavailable |
| `Debug` | Present in example | No behavior was established from the reviewed configuration path |

The authoritative examples are `backend/.env.example` and `frontend/.env.example`.

### Frontend environment

| Variable | Purpose |
|---|---|
| `VITE_SHORT_BASE` | Base URL used to display generated short links |
| `VITE_API_URL` | Optional API origin override when the API is on a different origin |

Only variables prefixed with `VITE_` are exposed to Vite frontend code.

---

## 9. Security and reliability controls

The following controls are implemented in the reviewed source:

- Argon2id password hashing with random salts.
- Bounded concurrent password hashing.
- Random session tokens; only token hashes are stored.
- API-key hashes rather than plaintext key storage.
- Session expiry checks during authentication.
- Generic login failure responses for unknown email and incorrect password.
- Ownership checks in URL retrieval, listing, and deletion queries.
- Parameterized SQL statements in the typed URL data-access functions.
- HTTP/HTTPS destination validation.
- IDNA hostname normalization for blocklist matching.
- Local domain blocklist with subdomain matching.
- Blocklist reload on `SIGHUP`.
- Optional Google Safe Browsing checks.
- Redirect-time blocklist enforcement for existing links.
- Redis-backed GCRA rate limiting.
- Request-body size limits.
- Security headers and `no-store` behavior on API responses.
- Explicit HTTP server read/write/idle timeouts and maximum header size.
- Graceful shutdown on interrupt and `SIGTERM`.
- PostgreSQL connection pooling and startup connectivity checks.
- Redis startup connectivity check.
- Backend integration tests against real PostgreSQL and Redis services in CI.

These controls are a meaningful baseline, not proof of production security. Deployment hardening, operational monitoring, abuse response, and cache-failure behavior still need deliberate review.

---

## 10. Testing and CI

### Latest verified run

- **Workflow:** CI
- **Run:** [52383055087](https://github.com/TheAliRh/url-shortener/actions/runs/52383055087)
- **Commit:** `24edb6ac5743dc2d05758f68a389c5344038798e`
- **Result:** Success
- **Backend job:** Success
- **Frontend job:** Success

### Backend checks

The backend CI job starts PostgreSQL 16 and Redis 7 service containers, then runs from `backend/`:

```bash
go vet -tags integration ./...
go test -race -count=1 -tags integration -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1
```

The integration-tagged tests exercise the application against PostgreSQL and Redis. The coverage command reports total statement coverage in the CI log; this document intentionally does not quote a percentage because the current verified run's job summary does not expose the log output value.

### Frontend checks

The frontend CI job runs from `frontend/`:

```bash
npm ci
npm run lint
npm test
npm run build
```

### CI interpretation

A green CI run means the configured checks passed for that commit. It does not establish that deployment, security, backup/restore, monitoring, or all failure modes are production-ready.

The workflow uses `actions/checkout@v4`, `actions/setup-go@v5`, and `actions/setup-node@v4`. Review action versions periodically and keep the Go module/cache configuration aligned with the `backend/` module location.

---

## 11. Current engineering status

### Completed engineering work

The following items were previously identified as gaps and are now implemented:

| Area | Current implementation |
|---|---|
| Optional local `.env` | Missing `.env` no longer prevents startup when environment variables are injected |
| Server address | `HOST` and `PORT` are validated; empty host binds all interfaces; IPv6 is handled with `net.JoinHostPort` |
| URL database context propagation | URL persistence functions accept `context.Context` and pass it to pgx operations |
| URL persistence | Reflection-based URL persistence has been replaced with typed functions and explicit SQL/scan destinations |
| Ownership enforcement | User-specific URL reads and deletes include owner ID in the SQL condition |
| Redis database selection | `CacheDB` is parsed and passed to the Redis client; empty value defaults to database 0 |
| CI Go module path | Go version is read from `backend/go.mod` |

These are completed in the reviewed code and should not remain listed as open blockers.

### Known limitations and remaining engineering work

The items below are actual gaps or decisions still requiring work. They are not claims that the application is unusable.

#### P0 — Required before a dependable public v1.0.0 deployment

1. **Define cache failure and consistency guarantees.**
   - Cache reads currently fall back to PostgreSQL when Redis errors.
   - Cache writes and deletes log errors rather than failing the main request.
   - A failed cache invalidation after a successful delete can leave a stale redirect cached until TTL expiry.
   - Add explicit tests for Redis outage, malformed cache values, and delete/invalidation failure. Decide whether the chosen behavior is acceptable and document it.

2. **Propagate request contexts through Redis request-path operations.**
   - URL database operations now receive request contexts.
   - The current cache manager uses a package-level `context.Background()` for Redis operations.
   - Consider passing request contexts to cache reads, writes, and deletes so cancellation and deadlines cover the full request path.

3. **Establish a production migration process.**
   - Migrations are currently applied manually using the README commands.
   - Choose and document a controlled migration workflow, including backup and rollback expectations. Do not casually run schema migrations concurrently from every application instance.

4. **Harden deployment and operations.**
   - Define TLS termination and reverse-proxy behavior.
   - Store secrets outside the repository and restrict database/Redis network access.
   - Define PostgreSQL backup and restore procedures.
   - Add structured application logs, request correlation, metrics, and alerting.
   - Define deployment, restart, and recovery procedures.

5. **Improve health and readiness checks.**
   - `/health` currently returns a basic `{"status":"ok"}` response.
   - It does not establish that PostgreSQL, Redis, or other required dependencies are healthy.
   - Define separate liveness/readiness semantics appropriate to the deployment platform.

#### P1 — Important security and reliability improvements

1. **Review browser token storage.** The API returns bearer tokens to the frontend. Evaluate the browser storage and threat model. If moving to HttpOnly cookies, implement a complete CSRF strategy and update frontend/backend behavior together.
2. **Review rate-limit fail-open behavior.** The GCRA middleware allows requests when Redis is unavailable and logs the error. Authentication counters also have fail-open behavior. Decide which endpoints, if any, should fail closed.
3. **Add failure-path and concurrency tests.** Prioritize database outages, Redis outages, session expiry, concurrent short-code collisions, concurrent deletes/redirects, and cache invalidation races.
4. **Review session lifecycle.** Expired sessions are rejected during lookup, but a scheduled cleanup process and user-facing session management are not implemented.
5. **Review URL abuse controls.** Define acceptable-use rules, reporting/takedown handling, and operational response for phishing or malicious destinations.
6. **Review dependency and workflow maintenance.** Keep Go/npm dependencies and GitHub Actions versions updated through controlled changes.

#### P2 — Product features and non-blocking enhancements

These should not displace core reliability work:

- Click analytics and an analytics dashboard.
- API-key creation, listing, and revocation endpoints.
- Custom aliases and custom domains.
- Link expiration and optional password protection.
- User profile and account-management features.
- Administrative moderation tools.
- More advanced frontend functionality.

Do not treat these as prerequisites for the current technical MVP unless the product requirements change.

---

## 12. Development sequence toward v1.0.0

The sequence below prioritizes correctness and operational reliability over feature count.

1. **Cache correctness and failure behavior**
   - Define cache consistency guarantees.
   - Add tests for Redis failures and stale-cache scenarios.
   - Fix any behavior that violates the chosen guarantee.

2. **Request context coverage**
   - Pass request contexts through cache operations as well as database operations.
   - Test cancellation and timeout behavior across the complete request path.

3. **Session and authentication review**
   - Verify expiry, logout, token storage, brute-force controls, and API-key behavior.
   - Add only the missing lifecycle functionality required by the MVP.

4. **Migration and deployment baseline**
   - Establish a repeatable migration procedure.
   - Document production configuration, TLS, secrets, backups, and recovery.

5. **Observability and health**
   - Add readiness checks and operational signals.
   - Ensure errors can be diagnosed without exposing secrets or sensitive data.

6. **End-to-end acceptance**
   - Verify signup → login → create → list → retrieve → redirect → delete.
   - Verify ownership boundaries and expected behavior when dependencies fail.
   - Run backend and frontend CI from a clean checkout.

7. **Release preparation**
   - Review README and configuration examples.
   - Document known limitations.
   - Tag `v1.0.0` only after the agreed acceptance criteria pass.

---

## 13. Current project assessment

### What the project is now

A working full-stack URL-shortening MVP foundation with:

- User registration and bearer-token authentication.
- Session-backed authentication and API-key lookup support.
- User-owned short-link management.
- Public redirects.
- Typed PostgreSQL URL persistence.
- Redis-backed caching and rate limiting.
- URL safety checks.
- A React frontend.
- Backend integration tests and frontend CI checks.

### What it is not yet

- A production-operated public SaaS.
- A URL analytics platform.
- A complete API-key management product.
- A fully observable, automated deployment with a defined backup/restore process.
- A release that has completed all v1.0.0 acceptance work.

### Release objective

The immediate release target is **URL Shortener v1.0.0**: a dependable, documented MVP whose core user workflows work end to end, whose failure behavior is tested, whose frontend and backend integrate correctly, and whose deployment can be reproduced.

The next engineering priority is cache correctness and failure behavior. New product features should wait until the core workflows and operational baseline are dependable.

---

## 14. Document maintenance

Update this document when any of the following changes:

- Repository structure or service boundaries.
- HTTP routes or authentication behavior.
- Database schema or migration strategy.
- Configuration variables or defaults.
- Cache semantics or failure behavior.
- CI checks, latest verified commit, or release status.
- v1.0.0 acceptance criteria.

When recording CI status, link to the exact run and commit. Do not copy old coverage percentages or old CI results into a new review.

# URL Shortener — Architecture, Data Model, and Project Status

> **Document status:** Repository snapshot reviewed on 2026-12-29  
> **Repository:** [TheAliRh/url-shortener](https://github.com/TheAliRh/url-shortener)  
> **Reviewed branch:** `main`  
> **Base commit:** `16446e2`, plus local changes not yet committed when reviewed  
> **Project classification:** Full-stack URL-shortening application / portfolio project  
> **Current maturity:** Working MVP foundation; not production-ready

This document describes the implementation at the base commit with those local changes. It distinguishes implemented behavior from planned product capabilities and identifies the engineering work required before production deployment.

---

## 1. Project purpose

The project provides a web application and HTTP API for creating, managing, and redirecting short URLs.

A registered user can:

- Create an account and authenticate.
- Create short links from valid HTTP or HTTPS destinations.
- List their own links with pagination.
- Retrieve and delete links they own.
- Redirect visitors from a short code to its original destination.

The backend also includes URL-safety checks, request rate limiting, password hashing, session handling, and Redis-backed caching.

### Product goal

The immediate goal is to deliver a reliable, secure, maintainable URL-shortening MVP with a clean full-stack implementation.

The broader engineering goal is to use this project to demonstrate practical backend engineering skills:

1. HTTP API design and request lifecycle management.
2. Relational data modeling and SQL persistence.
3. Caching and cache invalidation.
4. Authentication, authorization, and security controls.
5. Integration testing against real infrastructure.
6. Frontend-to-backend integration.
7. CI automation and maintainable project structure.
8. Operational readiness and production deployment.

The project should remain a straightforward application with a modular Go backend. Microservices, Kubernetes, Kafka, and other infrastructure should not be introduced unless a demonstrated requirement justifies them.

### Scope clarification

The repository description mentions analytics, but the reviewed implementation does not contain a click-event data model, event collection pipeline, or analytics API/dashboard. Click analytics should therefore be treated as a future feature, not an existing capability.

---

## 2. Technology stack

| Layer | Technology | Responsibility |
|---|---|---|
| Backend language | Go 1.26.0 | Application logic and HTTP server |
| HTTP framework | Gin | Routing, middleware, request binding, responses |
| Database | PostgreSQL | Persistent users, URLs, API-key records, and sessions |
| PostgreSQL driver | pgx v5 | Database connectivity and queries |
| Cache | Redis 7-compatible | URL lookup cache and rate-limit state |
| Redis client | go-redis v9 | Cache and rate-limit operations |
| Frontend | React 19 | User interface |
| Frontend tooling | Vite 8 | Development server and production build |
| Frontend tests | Vitest + Testing Library | UI behavior tests |
| Backend tests | Go testing package | Unit and integration tests |
| CI | GitHub Actions | Backend and frontend quality gates |

The backend is a single Go module located in `backend/`. The frontend is a separate npm project in `frontend/`.

---

## 3. Repository structure

The following is a logical summary of the current repository structure. It omits dependency files and individual test helper files where they do not change the architectural picture.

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
│   ├── model.go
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
│   ├── integration_test.go
│   ├── middleware_test.go
│   ├── password_test.go
│   ├── urlsafety_test.go
│   ├── utilities_test.go
│   ├── testhelpers_test.go
│   │
│   ├── Makefile
│   ├── go.mod
│   ├── go.sum
│   ├── .env.example
│   ├── .env.test.example
│   └── blocklist.example.txt
│
├── frontend/
│   ├── src/
│   │   ├── App.jsx
│   │   ├── App.test.jsx
│   │   ├── main.jsx
│   │   ├── App.css
│   │   ├── index.css
│   │   └── test-setup.js
│   ├── package.json
│   ├── package-lock.json
│   ├── vite.config.js
│   └── .env.example
│
├── .gitignore
└── README.md
```

### Backend module responsibilities

| File / area | Responsibility |
|---|---|
| `main.go` | Loads configuration, initializes dependencies, builds the Gin router, and manages HTTP server lifecycle |
| `config.go` | Base URL and application configuration |
| `auth.go` | Bearer-token authentication and API-key lookup |
| `auth-handlers.go` | Signup, login, logout, session creation, and related authentication handlers |
| `password.go` | Argon2id password hashing and verification |
| `url-management.go` | URL validation orchestration, code generation, persistence, ownership checks, and cache invalidation |
| `redirect.go` | Public short-code lookup and HTTP redirect response |
| `urlsafety.go` | URL blocklist, IDNA hostname normalization, and Google Safe Browsing integration |
| `database-connection.go` | PostgreSQL pool initialization and shutdown |
| `database-manager.go` | Shared database query helpers |
| `cache-connection.go` | Redis client initialization and shutdown |
| `cache-manager.go` | URL serialization, cache reads/writes/deletes, and TTL |
| `rate-limit.go` | Redis-backed GCRA rate limiting |
| `bodylimit.go` | Request-body size limits |
| `securityheaders.go` | HTTP security headers |
| `schema.go` | URL data structure |
| `migrations/` | SQL schema changes, applied in version order by `go run . migrate` |

The backend currently uses Go's `package main` across its files. This is a compact monolithic application, not a collection of independently deployable services.

---

## 4. High-level architecture

```mermaid
flowchart TD
    Browser[React + Vite frontend]
    API[Go application / Gin HTTP server]
    Auth[Authentication and authorization]
    URL[URL management]
    Safety[URL safety checks]
    Redirect[Redirect handler]
    DB[(PostgreSQL)]
    Redis[(Redis)]
    SB[Google Safe Browsing API]
    Blocklist[Local domain blocklist]

    Browser -->|HTTP / JSON + Bearer token| API
    API --> Auth
    API --> URL
    API --> Redirect
    URL --> Safety
    Safety --> Blocklist
    Safety -->|Optional remote lookup| SB
    Auth --> DB
    Auth --> Redis
    URL --> DB
    URL --> Redis
    Redirect --> Redis
    Redirect --> DB
    Redirect --> Blocklist
```

### Architectural style

The current system is a **single-process Go monolith** with a separate browser frontend and two external infrastructure dependencies.

- Gin handles HTTP routing and middleware.
- Application functions implement authentication, URL management, safety checks, and redirects.
- PostgreSQL is the source of truth.
- Redis is used for cache acceleration and rate-limit state.
- The React frontend communicates with the backend through JSON HTTP endpoints.

This is an appropriate level of complexity for the current product. Splitting it into microservices would add operational and consistency costs without solving a demonstrated problem.

---

## 5. Main request and data flows

### 5.1 Account signup and login

1. The frontend sends credentials to the authentication API.
2. The backend validates the request and normalizes the email.
3. Passwords are hashed with Argon2id.
4. User records are stored in PostgreSQL.
5. The backend generates a random session token.
6. Only a hash of the session token is stored in the database.
7. The plaintext token is returned to the frontend and sent as a Bearer token on subsequent API requests.

The frontend currently persists the returned session object in `localStorage`.

### 5.2 Creating a short URL

1. An authenticated client sends a destination URL to the API.
2. Middleware enforces request limits and authenticates the caller.
3. The backend validates the URL and restricts it to HTTP/HTTPS.
4. URL-safety checks run:
   - Local blocklist checks.
   - Hostname normalization using IDNA.
   - Optional Google Safe Browsing lookup.
5. The backend generates a random seven-character code.
6. The URL record is inserted into PostgreSQL with its owner ID.
7. The generated short link is returned to the client.

The code generator retries on a unique-code collision, up to five attempts.

### 5.3 Redirecting a visitor

1. A visitor requests `/<code>`.
2. The redirect handler validates the code format before querying storage.
3. The backend checks Redis first.
4. On a cache miss, invalid entry or Redis error, it loads the URL from PostgreSQL and tries to fill the cache (see 7.5).
5. The destination is checked against the current local blocklist.
6. If allowed, the backend returns an HTTP `302 Found` redirect.
7. If blocked, it returns a disabled-link page with `410 Gone`.

The redirect path is public and does not require user authentication.

### 5.4 Listing and deleting links

- Listing requires authentication and filters records by the authenticated user's ID.
- Pagination uses `limit` and `offset`.
- Deletion includes both the short code and owner ID in the database condition.
- After a successful deletion, the Redis cache entry is replaced by a short-lived tombstone. A Redis failure does not fail the deletion (see 7.5).
- A link owned by another user is treated as not found, avoiding disclosure of its existence.

---

## 6. HTTP API surface

The following routes are registered in `backend/main.go` at the reviewed commit.

| Method | Path | Authentication | Purpose |
|---|---|---|---|
| `GET` | `/health/live` | No | Liveness |
| `GET` | `/health/ready` | No | Readiness |
| `GET` | `/health` | No | Alias of readiness |
| `GET` | `/:code` | No | Redirect to the destination URL |
| `POST` | `/api/auth/signup` | No | Create an account |
| `POST` | `/api/auth/login` | No | Authenticate and create a session |
| `POST` | `/api/auth/logout` | Yes | End the current session |
| `POST` | `/api/url/shorten` | Yes | Create a short URL |
| `GET` | `/api/url/` | Yes | List the caller's URLs |
| `GET` | `/api/url/shortened/:shortURL` | Yes | Retrieve one of the caller's URLs |
| `DELETE` | `/api/url/shortened/:shortURL` | Yes | Delete one of the caller's URLs |

All authenticated routes use the `Authorization: Bearer <token>` header.

**Important implementation distinction:** the database contains an `api_keys` table and the backend has API-key authentication lookup code. However, the reviewed router does not register API-key creation, listing, or revocation endpoints. Do not describe API-key self-service management as a completed user-facing feature.

### Health checks

- `/health/live` returns 200 without touching PostgreSQL or Redis. Use it to decide whether to restart the process.
- `/health/ready` pings both with a shared 2-second timeout. It returns 200 `{"status":"ok"}` or 503 `{"status":"unavailable"}`. Causes are logged, not returned.
- `/health` behaves like `/health/ready`. It used to return 200 unconditionally, so do not use it for restart checks.
- Readiness requires Redis even though redirects and deletions can fall back to PostgreSQL (7.5). A Redis outage can therefore make a load balancer remove every instance.

### Logging and request correlation

- Logs are JSON (`log/slog`) on standard error.
- A client `X-Request-ID` is kept if it has 1-64 characters from `A-Z a-z 0-9 . _ -`; otherwise one is generated. It is returned in the response and added as `request_id` to records logged with that request's context.
- Each request produces one record with method, route pattern, status, duration and client IP. Query strings, headers and bodies are not logged.
- Passwords, session tokens, API keys and authorization headers must never be passed to the logger. Key-based redaction is only a safety net; it does not scan messages or error text.
- Client IPs, short codes, user IDs and blocked hostnames do appear, so set log retention accordingly.
- `migrate` prints its results as plain text on standard output; its errors are JSON.
- Request IDs help debugging and are not authenticated: a client can reuse one.

---

## 7. Data model and persistence

PostgreSQL is the authoritative store. The three SQL migrations define the current schema.

### 7.1 `users`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `email` | Unique account email |
| `password_hash` | Nullable Argon2id password hash |
| `created_at` | Account creation time |

The email is unique, and a case-insensitive unique index is also created.

### 7.2 `urls`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `short_url` | Unique short code |
| `long_url` | Original destination URL |
| `created_at` | Creation timestamp |
| `updated_at` | Last update timestamp |
| `user_id` | Owner; references `users.id` |

The `user_id` index supports listing a user's URLs in descending ID order.

### 7.3 `sessions`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `user_id` | Session owner |
| `token_hash` | Unique hash of the session token |
| `created_at` | Session creation time |
| `expires_at` | Session expiry time |

The schema indexes sessions by user and expiration time.

#### Expired-session cleanup

- Authentication only accepts sessions with `expires_at > now()`, whether or not cleanup has run.
- A background worker deletes rows with `expires_at <= now()` at startup and then every `SessionCleanupInterval` (Go duration, default `1h`). An invalid or non-positive value stops startup.
- Rows are deleted in batches of 1000, each committed separately, using `FOR UPDATE SKIP LOCKED` so multiple instances do not wait on each other.
- One run is limited to 1 minute. Anything left is picked up by the next run.
- Shutdown cancels the worker and waits for it before closing the database. Failures are logged and retried at the next interval.

### 7.4 `api_keys`

| Column | Meaning |
|---|---|
| `id` | Primary key |
| `user_id` | Key owner |
| `key_hash` | Unique SHA-256 hash of the API key |
| `prefix` | Display prefix |
| `name` | Optional key name |
| `created_at` | Creation time |
| `last_used_at` | Last observed use |
| `revoked_at` | Revocation timestamp |

The plaintext API key is not stored in PostgreSQL.

### 7.5 Redis data

Redis is currently used for at least two distinct purposes:

1. **URL cache:** short code → serialized URL record, with a configurable TTL and jitter.
2. **Rate-limit state:** GCRA state keys for IP-based and user-based limits, plus authentication-related counters.

Redis is not the system of record. PostgreSQL decides whether a link exists.

#### Cache guarantees

| Situation | Behavior |
| --- | --- |
| Redis unavailable during a redirect | Served from PostgreSQL. The failed cache write is logged. Rate limiting fails open. |
| Malformed entry (bad JSON, missing or mismatched fields, wrong Redis type) | Removed, then reloaded from PostgreSQL. |
| Redis unavailable during a deletion | The deletion succeeds if PostgreSQL succeeds. |
| Invalidation fails after a deletion | This process stops trusting the cache entry, reads PostgreSQL, and retries the eviction on the next redirect of that code. |
| A redirect tries to cache a link just after its deletion | Blocked by a 5-minute tombstone (fills use `SET NX`). |

#### Limitations

- The record of failed invalidations is in memory. After a restart, or on another backend instance, a stale entry can redirect until its TTL expires (up to 1.1 × `CacheTTL`, about 26 hours by default).
- A fill delayed longer than the 5-minute tombstone, or one that follows a failed tombstone write, can leave an unused stale entry in Redis, with the same exposure as above.
- A Redis that accepts connections but does not reply slows requests before the fallback happens (about 6 seconds for a redirect in a local test). Cancelling a request stops the URL-cache wait, not the rate limiter's.
- Redis must be reachable at startup.

### 7.6 Migration history

| Migration | Change |
|---|---|
| `001_create_urls.sql` | Creates the original `urls` table |
| `002_users_api_keys_ownership.sql` | Adds users and API keys, then assigns existing URLs to a legacy user |
| `003_passwords_sessions.sql` | Adds password hashes, case-insensitive email uniqueness, and sessions |

Migrations are embedded in the binary and applied only by an explicit command, `go run . migrate` (`migrate status` to inspect). Server startup never changes the schema.

- [goose](https://github.com/pressly/goose) applies pending files in version order and records them in `goose_db_version`.
- A PostgreSQL advisory lock prevents concurrent runs.
- Each file runs in its own transaction. A failure is rolled back, names the file and stops the run; earlier files stay applied.
- Migrations are forward-only. Recover with a new migration or a backup.
- A database created earlier with `psql` is adopted by running `migrate`, because 001–003 are safe to re-run. This does not verify that existing tables match the expected shape.
- Readiness (`/health/ready`) checks connectivity only, not the schema version.
- Integration tests create temporary databases, so their PostgreSQL user needs `CREATEDB`.

---

## 8. Security and reliability controls already implemented

The following controls are visible in the current code:

- Argon2id password hashing with random salts.
- A concurrency limit around password hashing to reduce memory-exhaustion risk.
- Random session tokens; only token hashes are persisted.
- API-key hashes rather than plaintext key storage.
- User ownership checks for URL retrieval, listing, and deletion.
- HTTP/HTTPS-only URL validation.
- IDNA hostname normalization for blocklist comparisons.
- Local domain blocklist with subdomain matching.
- Blocklist reload on `SIGHUP`.
- Optional Google Safe Browsing checks.
- Redirect-time blocklist enforcement for previously created URLs.
- Redis-backed GCRA rate limiting.
- Request-body limits.
- Security headers and no-store behavior on API responses.
- Explicit HTTP server timeouts.
- Graceful shutdown on interrupt and `SIGTERM`.
- PostgreSQL connection pooling and startup connectivity checks.
- Redis startup connectivity checks.
- Backend integration tests against real PostgreSQL and Redis services in CI.

These are meaningful engineering features. They do not, by themselves, establish that the application is production-secure. Deployment configuration, secrets, monitoring, abuse response, browser token storage, and operational recovery still require work.

---

## 9. Testing and CI status

### Last recorded GitHub Actions run

This run is for an older commit and does not cover the local changes.

- **Run:** [CI run 52133090586](https://github.com/TheAliRh/url-shortener/actions/runs/52133090586)
- **Commit:** `b7c7c55ac0ae79fc1bfb56e4781c6335aaaffd84`
- **Result:** Success
- **Backend job:** Success
- **Frontend job:** Success

### Backend checks

The backend CI job:

1. Starts PostgreSQL 16 and Redis 7 service containers.
2. Sets up the Go version from `backend/go.mod`.
3. Runs `go vet -tags integration ./...`.
4. Runs integration-tagged tests with the race detector and coverage:
   `go test -race -count=1 -tags integration -coverprofile=coverage.out ./...`
5. Prints the total statement coverage.

**Observed backend statement coverage: 73.9%.**

This is the coverage reported by the latest inspected CI run. It is not a measure of overall product completeness or security.

### Frontend checks

The frontend CI job successfully runs:

- `npm ci`
- `npm run lint`
- `npm test`
- `npm run build`

### CI caveats

The latest run is green, but its logs show a cache-restore warning because the Go dependency cache did not find `go.sum` at the repository root after the backend move. The job still downloaded dependencies and passed. Configure the Go cache dependency path as `backend/go.sum` to remove this avoidable warning.

The logs also include a GitHub Actions warning about older Node.js runtimes used by `actions/checkout@v4` and `actions/setup-go@v5`. This did not fail the run, but the workflow actions should be reviewed and upgraded when compatible versions are available.

---

## 10. Current engineering gaps and recommended priorities

The priorities below distinguish blockers to a dependable MVP from later product improvements.

### P0 — Resolve before calling the MVP production-ready

1. **Complete session and account management.**  
   Expired sessions are rejected and cleaned up. The wider account and session management lifecycle still needs review.

2. **Establish a production deployment baseline.**  
   Define deployment configuration, TLS termination, secret handling, database backups, and a recovery procedure before public launch.

### P1 — Important quality and security improvements

1. Move from `localStorage` bearer-token persistence to a carefully designed secure cookie-based session model if the browser deployment model supports it. This requires HttpOnly, Secure, and SameSite settings plus an explicit CSRF strategy. Do not change token transport without updating frontend and backend behavior together.
2. Ensure all SQL access paths remain parameterized. Avoid accepting arbitrary SQL condition strings in generic helpers; keep query construction in typed repository functions.
3. Add tests for database failures and concurrent URL creation/deletion.
4. Review rate-limit fail-open behavior. The current middleware permits requests when Redis is unavailable. Decide whether this is acceptable for each endpoint and document the trade-off.
5. Add observability: latency/error metrics, and alerts for database/cache failures.
6. Fix the Go dependency-cache configuration in CI (`backend/go.sum`).
7. Keep README setup instructions aligned with the new `backend/` directory.

### P2 — Product and maintainability improvements

1. Add API-key creation, listing, and revocation endpoints and a corresponding frontend flow, if API keys remain part of the intended product.
2. Add URL expiration and custom aliases only after defining product requirements and database constraints.
3. Add click analytics with a clear event model, retention policy, and aggregation strategy.
4. Define and rehearse a backup and restore procedure for schema upgrades.
5. Add Docker Compose for local development if it materially simplifies onboarding.
6. Add pagination metadata and consistent API response/error conventions.
7. Add account deletion and explicit data-retention behavior.

### P3 — Optional expansion

- Custom domains.
- Team/workspace support.
- Link tags and folders.
- Exporting link data.
- Advanced analytics and reporting.
- Billing and usage limits.

These are product expansion ideas, not requirements for completing the current MVP.

---

## 11. Recommended development sequence

Keep the next steps narrow and measurable.

### Phase 1 — Stabilize the current implementation

- Fix environment-only startup.
- Fix Redis DB configuration.
- Refactor database helpers to accept contexts and use explicit typed queries.
- Re-run backend vet, unit tests, integration tests, race detector, and frontend CI.
- Remove the Go dependency-cache warning.

**Exit condition:** all checks pass, the app starts from environment variables without `.env`, and database/cache behavior is tested.

### Phase 2 — Complete operational fundamentals

- Add a reproducible local environment, preferably with Docker Compose.
- Add basic metrics.
- Define backup and restore procedures.
- Document required secrets and production environment variables.

**Exit condition:** a new developer can run the application from a clean checkout, and an operator can deploy and recover it using documented steps.

### Phase 3 — Complete the user-facing MVP

- Decide whether API keys are part of the MVP; if yes, expose the lifecycle safely.
- Review session storage and expiration behavior.
- Improve frontend loading, error, empty, and expired-session states.
- Add tests for important failure and ownership cases.

**Exit condition:** users can reliably sign up, sign in, create, list, retrieve, delete, and redirect their own links.

### Phase 4 — Add differentiated product capabilities

Only after the core MVP is stable, select one product capability based on actual user demand. Analytics is a natural candidate, but it should be designed as a real feature rather than added as an unstructured counter.

---

## 12. What the project is — and is not — today

### Implemented

- Full-stack React + Go application.
- PostgreSQL persistence and Redis caching.
- Signup, login, logout, and bearer-token authentication.
- User-owned URL creation, listing, retrieval, and deletion.
- Public short-link redirects.
- URL validation and safety checks.
- Rate limiting and HTTP hardening.
- Backend integration tests with PostgreSQL and Redis.
- Frontend tests and production build.
- Green CI on the reviewed commit.

### Partially implemented or requiring follow-through

- API-key infrastructure exists, but user-facing key-management routes are not registered in the reviewed router.
- Expired sessions are cleaned up, but broader session and account management needs review.
- CI passes, but the dependency-cache path emits a warning.
- The root README still contains pre-refactor backend paths and commands.

### Not implemented in the reviewed code

- Click analytics.
- Custom domains.
- Custom aliases.
- Link expiration.
- Billing/subscriptions.
- Team or organization accounts.
- A complete production deployment and operations setup.

---

## 13. Overall project state and definition of done

**Current state: working MVP foundation / advanced prototype.**

The project has progressed beyond a basic URL-shortener tutorial. It contains a real full-stack application, relational ownership model, authentication, caching, rate limiting, URL safety, integration tests, and a functioning CI pipeline. The latest CI run passes both backend and frontend jobs, with 73.9% backend statement coverage.

However, a green CI run is not the same as production readiness. Important engineering work remains around session and account management, deployment operations, and browser token handling.

### Definition of a dependable MVP

The project can be considered a dependable MVP when:

- A clean checkout can be configured and started using documented steps.
- The backend does not require a local `.env` file when environment variables are supplied.
- Database operations honor request cancellation and use explicit, parameterized queries.
- Redis configuration is fully honored.
- Signup, login, logout, ownership checks, URL creation, listing, deletion, and redirects are covered by automated tests.
- Cache invalidation and failure behavior are tested.
- CI consistently passes backend vet, backend unit/integration tests, race detection, frontend tests, lint, and build.
- Secrets, TLS, migrations, backups, logs, health checks, and deployment procedures are documented.
- The README and architecture documentation reflect the actual repository layout.

### Longer-term goal

The longer-term goal is to turn this into a professional-quality URL-shortening service that can be operated reliably and extended without unnecessary architectural complexity.

The project should demonstrate that its author can design, implement, test, secure, and operate a complete backend-driven product—not merely connect a frontend to CRUD endpoints.

---

## 14. Review references

- Repository: https://github.com/TheAliRh/url-shortener
- Base commit: https://github.com/TheAliRh/url-shortener/commit/16446e2
- Last recorded CI run (commit `b7c7c55`): https://github.com/TheAliRh/url-shortener/actions/runs/52133090586
- Backend entry point: `backend/main.go`
- Backend module: `backend/go.mod`
- CI workflow: `.github/workflows/ci.yml`
- Database migrations: `backend/migrations/`
- Frontend entry point: `frontend/src/App.jsx`

> **Maintenance note:** Update this document when the API surface, schema, architecture, CI workflow, or project maturity changes. The commit hashes and CI metrics above describe past snapshots, not a live status feed.

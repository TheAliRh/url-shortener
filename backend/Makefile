.PHONY: vet test test-integration cover

# Run these next to go.mod.

vet:
	go vet -tags integration ./...

# Unit tests only: no database or Redis needed.
test: vet
	go test -race -count=1 ./...

# Unit + integration tests. Reads DB and Redis settings from .env.test (see .env.test.example).
# Use a throwaway database: tests apply the migrations and create (then delete) their own users.
test-integration: vet
	set -a; [ -f .env.test ] && . ./.env.test; set +a; go test -race -count=1 -tags integration ./...

cover:
	set -a; [ -f .env.test ] && . ./.env.test; set +a; go test -count=1 -tags integration -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1
# Uses the DB settings from .env or the environment.
.PHONY: migrate migrate-status

migrate:
	go run . migrate

migrate-status:
	go run . migrate status

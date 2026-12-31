#!/usr/bin/env bash
# Builds and starts the stack under its own project name, checks it, restarts it
# and checks the data survived. It deletes only that test project's volume.
# Needs a .env with POSTGRES_PASSWORD, and curl and jq.
set -euo pipefail
cd "$(dirname "$0")/.."

export APP_PORT=18080 BASE_URL=http://localhost:18080
base=$BASE_URL
compose() { docker compose -p shortener-smoke "$@"; }

cleanup() {
  status=$?
  if [ "$status" -ne 0 ]; then compose logs --tail 50 || true; fi
  compose down -v >/dev/null 2>&1 || true
  exit "$status"
}
trap cleanup EXIT

start() {
  compose up -d --build
  for _ in $(seq 60); do
    if curl -fsS "$base/health/ready" >/dev/null 2>&1; then return; fi
    sleep 2
  done
  echo "stack did not become ready" >&2
  return 1
}

location() { curl -sS -o /dev/null -w '%{redirect_url}' "$base/$1"; }

compose down -v >/dev/null 2>&1 || true
start
curl -fsS "$base/" | grep -q '<div id="root">'
[ "$(compose exec -T backend id -u)" != 0 ]

account='{"email":"smoke@example.test","password":"smoke-test-password"}'
token=$(curl -fsS -H 'Content-Type: application/json' -d "$account" "$base/api/auth/signup" | jq -r .token)
short=$(curl -fsS -H 'Content-Type: application/json' -H "Authorization: Bearer $token" \
  -d '{"long_url":"https://example.com/smoke"}' "$base/api/url/shorten" | jq -r .short_url)
code=${short##*/}
[ "$(location "$code")" = https://example.com/smoke ]

compose down   # keeps the volume
start          # runs the migrate service again
[ "$(location "$code")" = https://example.com/smoke ]
curl -fsS -H 'Content-Type: application/json' -d "$account" "$base/api/auth/login" >/dev/null
echo "smoke test passed"

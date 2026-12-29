//go:build integration

// Integration tests run the real router against real PostgreSQL and Redis.
//
//	go test -tags integration ./...
//
// They read the same environment variables as the app (DBHost, DBPort, DBUser, DBPassword,
// DBName, DBSSLMode, CacheHost, CachePort, ...). If DBHost is empty, every test is skipped.
// Use a dedicated database: the migrations are applied on first use, and each test removes
// the users it creates (their links, sessions and keys go with them).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	testBase     = "http://short.test"
	testPassword = "correct horse battery"
)

var (
	itOnce   sync.Once
	itErr    error
	itRouter *gin.Engine
	errSkip  = errors.New("integration environment not configured")
)

// ctx is for Redis calls made by the tests themselves.
var ctx = context.Background()

func setupIntegration(t *testing.T) *gin.Engine {
	t.Helper()
	itOnce.Do(func() { itErr = initIntegration() })
	if errors.Is(itErr, errSkip) {
		t.Skip("DBHost is not set: skipping integration tests")
	}
	if itErr != nil {
		t.Fatalf("integration setup: %v", itErr)
	}
	return itRouter
}

func initIntegration() error {
	if os.Getenv("DBHost") == "" {
		return errSkip
	}
	os.Setenv("BaseURL", testBase)

	for name, init := range map[string]func() error{
		"base url": initBaseURL, "database": initDB, "cache": initCache, "cache ttl": initCacheTTL, "auth": initAuth,
	} {
		if err := init(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	files, err := filepath.Glob("migrations/*.sql")
	if err != nil || len(files) == 0 {
		return fmt.Errorf("no migrations found (err=%v)", err)
	}
	sort.Strings(files)
	if err := applyMigrations(files); err != nil {
		return err
	}

	empty := map[string]struct{}{"blocked.test": {}}
	blockedHosts.Store(&empty)
	safeBrowsing = nil

	itRouter = newRouter()
	return nil
}

func applyMigrations(files []string) error {
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if _, err := dbPool.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("migration %s: %w", f, err)
		}
	}
	return nil
}

// ------------------------------------------------------------------ helpers

func randomIP() string {
	return fmt.Sprintf("10.%d.%d.%d", rand.IntN(256), rand.IntN(256), 1+rand.IntN(254))
}

func call(t *testing.T, r http.Handler, method, path string, body any, token, ip string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.RemoteAddr = ip + ":4000"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func asMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("response is not a JSON object (status %d): %s", w.Code, w.Body)
	}
	return m
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d; body: %s", w.Code, want, w.Body)
	}
}

type testUser struct {
	id    int64
	email string
	token string
	ip    string
}

func newUser(t *testing.T, r http.Handler) testUser {
	t.Helper()
	u := testUser{
		email: fmt.Sprintf("it-%d-%d@example.test", time.Now().UnixNano(), rand.IntN(1_000_000)),
		ip:    randomIP(),
	}
	w := call(t, r, "POST", "/api/auth/signup", map[string]string{"email": u.email, "password": testPassword}, "", u.ip)
	wantStatus(t, w, http.StatusCreated)
	u.token = asMap(t, w)["token"].(string)

	if err := dbPool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, u.email).Scan(&u.id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = dbPool.Exec(ctx, `DELETE FROM users WHERE email = $1`, u.email) })
	return u
}

func createLink(t *testing.T, r http.Handler, u testUser, long string) string {
	t.Helper()
	w := call(t, r, "POST", "/api/url/shorten", map[string]string{"long_url": long}, u.token, u.ip)
	wantStatus(t, w, http.StatusOK)
	link := asMap(t, w)["short_url"].(string)
	if !strings.HasPrefix(link, testBase+"/") {
		t.Fatalf("short_url %q does not start with %s/", link, testBase)
	}
	code := strings.TrimPrefix(link, testBase+"/")
	t.Cleanup(func() { redisDB.Del(ctx, code) })
	return code
}

func listCodes(t *testing.T, r http.Handler, u testUser) []string {
	t.Helper()
	w := call(t, r, "GET", "/api/url/?limit=100", nil, u.token, u.ip)
	wantStatus(t, w, http.StatusOK)
	var out []string
	for _, item := range asMap(t, w)["urls"].([]any) {
		out = append(out, item.(map[string]any)["short_url"].(string))
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ----------------------------------------------------------- auth endpoints

func TestIntegrationAuthFlow(t *testing.T) {
	r := setupIntegration(t)
	ip := randomIP()
	email := fmt.Sprintf("Flow-%d@Example.TEST", time.Now().UnixNano())
	lower := strings.ToLower(email)
	t.Cleanup(func() { _, _ = dbPool.Exec(ctx, `DELETE FROM users WHERE email = $1`, lower) })

	// sign up: email is stored lowercase, a session token comes back
	w := call(t, r, "POST", "/api/auth/signup", map[string]string{"email": email, "password": testPassword}, "", ip)
	wantStatus(t, w, http.StatusCreated)
	m := asMap(t, w)
	if tok, _ := m["token"].(string); !strings.HasPrefix(tok, "st_") {
		t.Errorf("token %q should be a session token (st_...)", tok)
	}
	if got := m["user"].(map[string]any)["email"]; got != lower {
		t.Errorf("stored email = %v, want %v", got, lower)
	}

	// the password is stored as an argon2id hash, never in plain text
	var stored string
	if err := dbPool.QueryRow(ctx, `SELECT password_hash FROM users WHERE email = $1`, lower).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "$argon2id$") || strings.Contains(stored, testPassword) {
		t.Errorf("password_hash is not an argon2id hash: %.30s", stored)
	}

	// duplicate email, whatever the case
	wantStatus(t, call(t, r, "POST", "/api/auth/signup", map[string]string{"email": lower, "password": testPassword}, "", ip), http.StatusConflict)

	// wrong password and unknown email give the same answer
	bad1 := call(t, r, "POST", "/api/auth/login", map[string]string{"email": lower, "password": "definitely wrong"}, "", ip)
	bad2 := call(t, r, "POST", "/api/auth/login", map[string]string{"email": "nobody@example.test", "password": "definitely wrong"}, "", ip)
	wantStatus(t, bad1, http.StatusUnauthorized)
	wantStatus(t, bad2, http.StatusUnauthorized)
	if bad1.Body.String() != bad2.Body.String() {
		t.Errorf("login errors differ, which reveals which emails exist:\n%s\n%s", bad1.Body, bad2.Body)
	}

	// log in (email matching is case-insensitive) and use the token
	w = call(t, r, "POST", "/api/auth/login", map[string]string{"email": email, "password": testPassword}, "", ip)
	wantStatus(t, w, http.StatusOK)
	token := asMap(t, w)["token"].(string)
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, token, ip), http.StatusOK)

	// log out: the token stops working immediately
	wantStatus(t, call(t, r, "POST", "/api/auth/logout", nil, token, ip), http.StatusNoContent)
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, token, ip), http.StatusUnauthorized)
}

func TestIntegrationSignupValidation(t *testing.T) {
	r := setupIntegration(t)
	cases := map[string]any{
		"password too short": map[string]string{"email": "short@example.test", "password": "short"},
		"invalid email":      map[string]string{"email": "not-an-email", "password": testPassword},
		"missing password":   map[string]string{"email": "nopw@example.test"},
		"malformed JSON":     `{"email":`,
		"empty body":         `{}`,
	}
	for name, body := range cases {
		w := call(t, r, "POST", "/api/auth/signup", body, "", randomIP())
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", name, w.Code, w.Body)
		}
	}
	// nothing was created
	var n int
	_ = dbPool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email IN ('short@example.test','nopw@example.test')`).Scan(&n)
	if n != 0 {
		t.Errorf("%d users were created from invalid signups", n)
	}
}

func TestIntegrationSessionExpiry(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, u.token, u.ip), http.StatusOK)

	if _, err := dbPool.Exec(ctx, `UPDATE sessions SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, u.id); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, u.token, u.ip), http.StatusUnauthorized)
}

func TestIntegrationAPIKeys(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)

	plain, hash, prefix, err := newAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "sk_") {
		t.Fatalf("api key %q should start with sk_", plain)
	}
	if _, err := dbPool.Exec(ctx, `INSERT INTO api_keys (user_id, key_hash, prefix) VALUES ($1, $2, $3)`, u.id, hash, prefix); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, call(t, r, "GET", "/api/url/", nil, plain, u.ip), http.StatusOK)

	var used *time.Time
	if err := dbPool.QueryRow(ctx, `SELECT last_used_at FROM api_keys WHERE key_hash = $1`, hash).Scan(&used); err != nil || used == nil {
		t.Errorf("last_used_at not recorded (err=%v)", err)
	}

	// a key works for creating links, and the link belongs to its owner
	code := createLink(t, r, testUser{id: u.id, token: plain, ip: u.ip}, "https://example.com/via-key")
	if !contains(listCodes(t, r, u), code) {
		t.Error("link created with an API key is missing from the owner's list")
	}

	if _, err := dbPool.Exec(ctx, `UPDATE api_keys SET revoked_at = now() WHERE key_hash = $1`, hash); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, plain, u.ip), http.StatusUnauthorized)
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, "sk_notarealkey", u.ip), http.StatusUnauthorized)
}

func TestIntegrationProtectedRoutesRequireAuth(t *testing.T) {
	r := setupIntegration(t)
	routes := [][2]string{
		{"GET", "/api/url/"},
		{"POST", "/api/url/shorten"},
		{"GET", "/api/url/shortened/abcdefg"},
		{"DELETE", "/api/url/shortened/abcdefg"},
		{"POST", "/api/auth/logout"},
	}
	for _, rt := range routes {
		w := call(t, r, rt[0], rt[1], nil, "", randomIP())
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a token: status %d, want 401", rt[0], rt[1], w.Code)
		}
		if w.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s %s: 401 without a WWW-Authenticate header", rt[0], rt[1])
		}
	}
	for _, tok := range []string{"garbage", "st_notarealtoken", "Bearer"} {
		if w := call(t, r, "GET", "/api/url/", nil, tok, randomIP()); w.Code != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", tok, w.Code)
		}
	}
}

func TestIntegrationLoginLockout(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	ip := randomIP() // a fresh client address, so the lockout counters start at zero

	for i := 1; i <= loginFailsPerAcct; i++ {
		w := call(t, r, "POST", "/api/auth/login", map[string]string{"email": u.email, "password": "wrong password"}, "", ip)
		wantStatus(t, w, http.StatusUnauthorized)
	}
	// now even the correct password is refused until the window passes
	w := call(t, r, "POST", "/api/auth/login", map[string]string{"email": u.email, "password": testPassword}, "", ip)
	wantStatus(t, w, http.StatusTooManyRequests)
	if w.Header().Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}
	// another client is not affected by this one's failures
	wantStatus(t, call(t, r, "POST", "/api/auth/login", map[string]string{"email": u.email, "password": testPassword}, "", randomIP()), http.StatusOK)
}

// ------------------------------------------------------------ link lifecycle

func TestIntegrationLinkLifecycle(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	long := "https://example.com/some/long/path?x=1&y=2"

	code := createLink(t, r, u, long)
	if !validCode(code) {
		t.Fatalf("code %q is not a valid code", code)
	}

	// the redirect is public (no token) and goes to the original URL
	w := call(t, r, "GET", "/"+code, nil, "", randomIP())
	wantStatus(t, w, http.StatusFound)
	if loc := w.Header().Get("Location"); loc != long {
		t.Errorf("Location = %q, want %q", loc, long)
	}

	// the redirect filled the cache, and the entry expires (a TTL of 0 would mean "never")
	ttl, err := redisDB.TTL(ctx, code).Result()
	if err != nil {
		t.Fatal(err)
	}
	lo, hi := cacheTTL-cacheTTL/10-time.Minute, cacheTTL+cacheTTL/10+time.Minute
	if ttl < lo || ttl > hi {
		t.Errorf("cache TTL = %v, want about %v (jitter ±10%%)", ttl, cacheTTL)
	}

	// list and get return it
	if !contains(listCodes(t, r, u), code) {
		t.Error("new link missing from the list")
	}
	w = call(t, r, "GET", "/api/url/shortened/"+code, nil, u.token, u.ip)
	wantStatus(t, w, http.StatusOK)
	if got := asMap(t, w)["url"].(map[string]any)["long_url"]; got != long {
		t.Errorf("long_url = %v, want %v", got, long)
	}
	if _, leaked := asMap(t, w)["url"].(map[string]any)["user_id"]; leaked {
		t.Error("user_id must not be exposed in API responses")
	}

	// delete: the link is gone from the database AND the cache, so it stops redirecting at once
	wantStatus(t, call(t, r, "DELETE", "/api/url/shortened/"+code, nil, u.token, u.ip), http.StatusOK)
	wantStatus(t, call(t, r, "GET", "/"+code, nil, "", randomIP()), http.StatusNotFound)
	wantStatus(t, call(t, r, "GET", "/api/url/shortened/"+code, nil, u.token, u.ip), http.StatusNotFound)
	wantStatus(t, call(t, r, "DELETE", "/api/url/shortened/"+code, nil, u.token, u.ip), http.StatusNotFound)
	if v, _ := redisDB.Get(ctx, code).Result(); v != tombstone {
		t.Error("deleted link is still in the cache")
	}
}

func TestIntegrationCreateValidation(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)

	cases := []struct {
		name   string
		body   any
		status int
	}{
		{"ftp scheme", map[string]string{"long_url": "ftp://example.com/file"}, 400},
		{"javascript scheme", map[string]string{"long_url": "javascript:alert(1)"}, 400},
		{"no scheme", map[string]string{"long_url": "example.com"}, 400},
		{"credentials in URL", map[string]string{"long_url": "https://a@evil.example.com"}, 400},
		{"points at this service", map[string]string{"long_url": testBase + "/abc1234"}, 400},
		{"blocklisted domain", map[string]string{"long_url": "https://blocked.test/x"}, 422},
		{"subdomain of blocklisted domain", map[string]string{"long_url": "https://login.blocked.test/x"}, 422},
		{"raw IP address", map[string]string{"long_url": "http://203.0.113.9/login"}, 422},
		{"missing field", map[string]string{}, 400},
		{"malformed JSON", `{"long_url":`, 400},
		{"body over the size limit", map[string]string{"long_url": "https://example.com/" + strings.Repeat("a", 3*maxAPIBody)}, 413},
	}
	for _, c := range cases {
		w := call(t, r, "POST", "/api/url/shorten", c.body, u.token, u.ip)
		if w.Code != c.status {
			t.Errorf("%s: status %d, want %d (%s)", c.name, w.Code, c.status, w.Body)
		}
	}
	if n := len(listCodes(t, r, u)); n != 0 {
		t.Errorf("rejected requests created %d links", n)
	}
}

func TestIntegrationOwnership(t *testing.T) {
	r := setupIntegration(t)
	alice, bob := newUser(t, r), newUser(t, r)
	code := createLink(t, r, alice, "https://example.com/alice-only")

	// Bob cannot read, delete or even see Alice's link, and cannot tell it exists
	getAsBob := call(t, r, "GET", "/api/url/shortened/"+code, nil, bob.token, bob.ip)
	missing := call(t, r, "GET", "/api/url/shortened/zzzzzzz", nil, bob.token, bob.ip)
	wantStatus(t, getAsBob, http.StatusNotFound)
	if getAsBob.Body.String() != missing.Body.String() {
		t.Error("'not yours' and 'does not exist' look different, which leaks which codes exist")
	}
	wantStatus(t, call(t, r, "DELETE", "/api/url/shortened/"+code, nil, bob.token, bob.ip), http.StatusNotFound)
	if contains(listCodes(t, r, bob), code) {
		t.Error("Bob's list contains Alice's link")
	}

	// Alice's link is untouched and still redirects for everyone
	wantStatus(t, call(t, r, "GET", "/"+code, nil, "", randomIP()), http.StatusFound)
	if !contains(listCodes(t, r, alice), code) {
		t.Error("Alice's own list lost her link")
	}

	// reading through the cache must not bypass ownership
	wantStatus(t, call(t, r, "GET", "/api/url/shortened/"+code, nil, bob.token, bob.ip), http.StatusNotFound)

	wantStatus(t, call(t, r, "DELETE", "/api/url/shortened/"+code, nil, alice.token, alice.ip), http.StatusOK)
}

func TestIntegrationListPagination(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	for i := range 4 {
		createLink(t, r, u, fmt.Sprintf("https://example.com/page/%d", i))
	}

	page := func(q string) []any {
		w := call(t, r, "GET", "/api/url/?"+q, nil, u.token, u.ip)
		wantStatus(t, w, http.StatusOK)
		return asMap(t, w)["urls"].([]any)
	}
	if got := len(page("limit=3")); got != 3 {
		t.Errorf("limit=3 returned %d items", got)
	}
	if got := len(page("limit=3&offset=3")); got != 1 {
		t.Errorf("offset=3 returned %d items, want the 1 remaining", got)
	}
	if got := len(page("limit=banana")); got != 4 {
		t.Errorf("a bad limit should fall back to the default, got %d items", got)
	}
	first := page("limit=1")[0].(map[string]any)["long_url"]
	if first != "https://example.com/page/3" {
		t.Errorf("first item is %v, want the newest link", first)
	}
}

func TestIntegrationRedirectEdgeCases(t *testing.T) {
	r := setupIntegration(t)
	for _, path := range []string{"/wp-login.php", "/abc", "/abcdefgh", "/abc-efg", "/aaaaaaa"} {
		if w := call(t, r, "GET", path, nil, "", randomIP()); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, w.Code)
		}
	}
	if w := call(t, r, "GET", "/favicon.ico", nil, "", randomIP()); w.Code != http.StatusNoContent {
		t.Errorf("favicon status %d, want 204", w.Code)
	}
	w := call(t, r, "GET", "/health", nil, "", randomIP())
	wantStatus(t, w, http.StatusOK)
}

func TestIntegrationRedirectStopsWhenDomainGetsBlocklisted(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	code := createLink(t, r, u, "https://later-blocked.test/page")
	wantStatus(t, call(t, r, "GET", "/"+code, nil, "", randomIP()), http.StatusFound)

	setBlocklist(t, "blocked.test", "later-blocked.test") // an admin adds the domain afterwards
	w := call(t, r, "GET", "/"+code, nil, "", randomIP())
	wantStatus(t, w, http.StatusGone)
	if !strings.Contains(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "disabled") {
		t.Errorf("expected the 'link disabled' HTML page, got %s: %.80s", w.Header().Get("Content-Type"), w.Body)
	}
	if w.Header().Get("Location") != "" {
		t.Error("a blocked link must not redirect")
	}
	if w.Header().Get("Content-Security-Policy") != htmlPageCSP {
		t.Error("the HTML page should carry the HTML CSP")
	}
}

// ------------------------------------------------------------ rate limiting

func TestIntegrationCreateRateLimit(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)

	var ok int
	var last *httptest.ResponseRecorder
	for i := range int(ruleCreateUser.burst) + 3 {
		last = call(t, r, "POST", "/api/url/shorten", map[string]string{"long_url": fmt.Sprintf("https://example.com/rl/%d", i)}, u.token, u.ip)
		if last.Code == http.StatusOK {
			ok++
			code := strings.TrimPrefix(asMap(t, last)["short_url"].(string), testBase+"/")
			t.Cleanup(func() { redisDB.Del(ctx, code) })
		}
	}
	if ok != int(ruleCreateUser.burst) {
		t.Errorf("%d creates succeeded, want exactly the burst of %d", ok, ruleCreateUser.burst)
	}
	wantStatus(t, last, http.StatusTooManyRequests)
	if last.Header().Get("Retry-After") == "" || !strings.Contains(last.Body.String(), "Try again in") {
		t.Errorf("429 should say when to retry: header=%q body=%s", last.Header().Get("Retry-After"), last.Body)
	}

	// the limit is per user: someone else on the same IP is not affected
	other := newUser(t, r)
	other.ip = u.ip
	wantStatus(t, call(t, r, "POST", "/api/url/shorten", map[string]string{"long_url": "https://example.com/other-user"}, other.token, other.ip), http.StatusOK)
	t.Cleanup(func() { _, _ = dbPool.Exec(ctx, `DELETE FROM urls WHERE user_id = $1`, other.id) })
}

func TestIntegrationGCRALimiter(t *testing.T) {
	setupIntegration(t)
	rule := rateRule{name: "test_" + fmt.Sprint(time.Now().UnixNano()), burst: 3, every: 300 * time.Millisecond}
	key := "rl:gcra:" + rule.name + ":subject"
	t.Cleanup(func() { redisDB.Del(ctx, key) })

	for i, wantRemaining := range []int64{2, 1, 0} {
		ok, remaining, _, err := allow(ctx, key, rule)
		if err != nil || !ok || remaining != wantRemaining {
			t.Fatalf("request %d: ok=%v remaining=%d err=%v, want ok with %d left", i+1, ok, remaining, err, wantRemaining)
		}
	}
	ok, _, retry, err := allow(ctx, key, rule)
	if err != nil || ok || retry <= 0 || retry > rule.every {
		t.Fatalf("4th request: ok=%v retry=%v err=%v, want denied with retry in (0, %v]", ok, retry, err, rule.every)
	}

	time.Sleep(rule.every + 50*time.Millisecond) // one slot refills
	if ok, _, _, _ := allow(ctx, key, rule); !ok {
		t.Error("request after the refill interval was denied")
	}
	if ok, _, _, _ := allow(ctx, key, rule); ok {
		t.Error("only one slot should have refilled")
	}
}

func TestIntegrationGCRAIsAtomicUnderConcurrency(t *testing.T) {
	setupIntegration(t)
	rule := rateRule{name: "conc_" + fmt.Sprint(time.Now().UnixNano()), burst: 10, every: time.Hour}
	key := "rl:gcra:" + rule.name + ":subject"
	t.Cleanup(func() { redisDB.Del(ctx, key) })

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 60 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _, _, err := allow(ctx, key, rule); err == nil && ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != rule.burst {
		t.Errorf("%d of 60 concurrent requests were allowed, want exactly %d", got, rule.burst)
	}
}

// ------------------------------------------------------------ safe browsing

func TestIntegrationSafeBrowsingVerdictsAreCached(t *testing.T) {
	setupIntegration(t)
	oldSB, oldFail := safeBrowsing, sbFailClosed
	t.Cleanup(func() { safeBrowsing, sbFailClosed = oldSB, oldFail })

	f := newFakeGoogle(t, 200, `{"threats":[{"url":"x","threatTypes":["SOCIAL_ENGINEERING"]}],"cacheDuration":"300s"}`)
	safeBrowsing = f.client()
	sbFailClosed = false

	bad := fmt.Sprintf("https://phish-%d.example.org/login", time.Now().UnixNano())
	for i := 1; i <= 3; i++ {
		err := checkURLSafety(ctx, bad)
		if err == nil || !errors.Is(err, ErrBlockedURL) {
			t.Fatalf("attempt %d: err=%v, want ErrBlockedURL", i, err)
		}
	}
	if f.hits != 1 {
		t.Errorf("Google was called %d times for the same URL, want 1 (the verdict should be cached)", f.hits)
	}

	// clean verdicts are cached too
	f.body = `{}`
	clean := fmt.Sprintf("https://fine-%d.example.org/", time.Now().UnixNano())
	before := f.hits
	for range 3 {
		if err := checkURLSafety(ctx, clean); err != nil {
			t.Fatalf("clean URL rejected: %v", err)
		}
	}
	if f.hits != before+1 {
		t.Errorf("clean URL caused %d Google calls, want 1", f.hits-before)
	}
}

func TestIntegrationSafeBrowsingFailurePolicy(t *testing.T) {
	setupIntegration(t)
	oldSB, oldFail := safeBrowsing, sbFailClosed
	t.Cleanup(func() { safeBrowsing, sbFailClosed = oldSB, oldFail })

	f := newFakeGoogle(t, 503, `unavailable`)
	safeBrowsing = f.client()
	url := fmt.Sprintf("https://outage-%d.example.org/", time.Now().UnixNano())

	sbFailClosed = false
	if err := checkURLSafety(ctx, url); err != nil {
		t.Errorf("fail-open: err=%v, want the link allowed during a Google outage", err)
	}
	sbFailClosed = true
	if err := checkURLSafety(ctx, url); !errors.Is(err, ErrSafetyUnavailable) {
		t.Errorf("fail-closed: err=%v, want ErrSafetyUnavailable", err)
	}

	// and an outage verdict is never cached as "clean"
	f.status, f.body = 200, `{"threats":[{"url":"x","threatTypes":["MALWARE"]}]}`
	sbFailClosed = false
	if err := checkURLSafety(ctx, url); !errors.Is(err, ErrBlockedURL) {
		t.Errorf("after recovery: err=%v, want ErrBlockedURL (the outage must not have been cached as clean)", err)
	}
}

func TestIntegrationSafeBrowsingThroughTheAPI(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	oldSB := safeBrowsing
	t.Cleanup(func() { safeBrowsing = oldSB })

	f := newFakeGoogle(t, 200, `{"threats":[{"url":"x","threatTypes":["MALWARE"]}]}`)
	safeBrowsing = f.client()

	w := call(t, r, "POST", "/api/url/shorten", map[string]string{"long_url": fmt.Sprintf("https://malware-%d.example.org/", time.Now().UnixNano())}, u.token, u.ip)
	wantStatus(t, w, http.StatusUnprocessableEntity)
	if strings.Contains(strings.ToLower(w.Body.String()), "malware") {
		t.Errorf("the response reveals the threat type: %s", w.Body)
	}
}

// ------------------------------------------------------------ cross-cutting

func TestIntegrationSecurityHeadersOnRealRoutes(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)

	for _, path := range []string{"/health", "/api/url/", "/nope123"} {
		w := call(t, r, "GET", path, nil, u.token, u.ip)
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s is missing security headers", path)
		}
	}
	if got := call(t, r, "GET", "/api/url/", nil, u.token, u.ip).Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("API responses Cache-Control = %q, want no-store", got)
	}
	if got := call(t, r, "GET", "/api/url/", nil, "bad-token", u.ip).Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("401 responses Cache-Control = %q, want no-store", got)
	}
}

func TestIntegrationLargeBodiesAreRejectedEverywhere(t *testing.T) {
	r := setupIntegration(t)
	huge := fmt.Sprintf(`{"email":"x@example.test","password":"%s"}`, strings.Repeat("p", 3*maxAuthBody))
	for _, path := range []string{"/api/auth/signup", "/api/auth/login"} {
		wantStatus(t, call(t, r, "POST", path, huge, "", randomIP()), http.StatusRequestEntityTooLarge)
	}
}

func TestIntegrationMigrationsAreIdempotent(t *testing.T) {
	setupIntegration(t)
	files, _ := filepath.Glob("migrations/*.sql")
	sort.Strings(files)
	if err := applyMigrations(files); err != nil {
		t.Fatalf("applying the migrations a second time failed: %v", err)
	}
}

func TestIntegrationCascadeDeleteRemovesUserData(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	createLink(t, r, u, "https://example.com/cascade")

	if _, err := dbPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, u.id); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"urls", "sessions", "api_keys"} {
		var n int
		if err := dbPool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE user_id = $1", u.id).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s still has %d rows for the deleted user (err=%v)", table, n, err)
		}
	}
}

func TestIntegrationInitCacheSelectsDB(t *testing.T) {
	if os.Getenv("CacheHost") == "" {
		t.Skip("CacheHost not set")
	}
	old := redisDB
	t.Cleanup(func() { redisDB = old }) // other tests share this client

	for raw, want := range map[string]int{"": 0, "0": 0, "1": 1} {
		t.Run("CacheDB="+raw, func(t *testing.T) {
			t.Setenv("CacheDB", raw)
			if err := initCache(); err != nil {
				t.Fatal(err)
			}
			defer redisDB.Close()
			if got := redisDB.Options().DB; got != want {
				t.Errorf("DB = %d, want %d", got, want)
			}
		})
	}

	t.Run("out of range", func(t *testing.T) {
		t.Setenv("CacheDB", "100000")
		if err := initCache(); err == nil {
			redisDB.Close()
			t.Fatal("want error for a database index Redis doesn't have")
		}
	})
}

// A locked urls table makes every query on it wait, so a request only finishes
// early if its context reaches the database.
func TestIntegrationURLQueriesStopWithRequest(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	code := createLink(t, r, u, "https://example.com/context")

	tx, err := dbPool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), "LOCK TABLE urls IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, method, path, body string
	}{
		{"create", "POST", "/api/url/shorten", `{"long_url":"https://example.com/new"}`},
		{"get", "GET", "/api/url/shortened/" + code, ""},
		{"list", "GET", "/api/url/", ""},
		{"redirect", "GET", "/" + code, ""},
		{"delete", "DELETE", "/api/url/shortened/" + code, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := redisDB.Set(context.Background(), code, "not json", time.Minute).Err(); err != nil {
				t.Fatal(err)
			}
			reqCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()

			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)).WithContext(reqCtx)
			req.Header.Set("Authorization", "Bearer "+u.token)
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = u.ip + ":4000"
			w := httptest.NewRecorder()

			done := make(chan struct{})
			go func() {
				defer close(done)
				r.ServeHTTP(w, req)
			}()

			select {
			case <-done:
				wantStatus(t, w, http.StatusInternalServerError)
			case <-time.After(5 * time.Second):
				_ = tx.Rollback(context.Background()) // release the query
				<-done
				t.Fatal("request kept waiting on the database after its context ended")
			}

			if tt.name == "delete" {
				n, err := redisDB.Exists(context.Background(), code).Result()
				if err != nil || n != 0 {
					t.Errorf("cache entry left after cancelled delete (n=%d, err=%v)", n, err)
				}
			}
		})
	}
}

func TestIntegrationURLQueries(t *testing.T) {
	r := setupIntegration(t)
	owner, other := newUser(t, r), newUser(t, r)
	c := context.Background()

	now := time.Now().UTC().Truncate(time.Microsecond) // PostgreSQL's precision
	first := &URL{ShortURL: generateRandomCode(codeLength), LongURL: "https://example.com/1", CreatedAt: now, UpdatedAt: now.Add(time.Second), UserID: owner.id}
	second := &URL{ShortURL: generateRandomCode(codeLength), LongURL: "https://example.com/2", CreatedAt: now, UpdatedAt: now, UserID: owner.id}
	for _, u := range []*URL{first, second} {
		if err := insertURL(c, u); err != nil {
			t.Fatal(err)
		}
		if u.ID == 0 {
			t.Fatal("insertURL did not set the ID")
		}
	}

	duplicate := *first
	if err := insertURL(c, &duplicate); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate insert: got %v, want ErrDuplicate", err)
	}

	got, err := getURLByCodeForUser(c, first.ShortURL, owner.id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != first.ID || got.ShortURL != first.ShortURL || got.LongURL != first.LongURL ||
		!got.CreatedAt.Equal(first.CreatedAt) || !got.UpdatedAt.Equal(first.UpdatedAt) || got.UserID != owner.id {
		t.Errorf("got %+v, want %+v", got, first)
	}
	if _, err := getURLByCodeForUser(c, first.ShortURL, other.id); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's get: got %v, want ErrNotFound", err)
	}
	if _, err := getURLByCode(c, first.ShortURL); err != nil {
		t.Errorf("public get: %v", err)
	}
	if _, err := getURLByCode(c, "missing"+first.ShortURL); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing code: got %v, want ErrNotFound", err)
	}

	page, err := listURLsByUser(c, owner.id, 1, 1)
	if err != nil || len(page) != 1 || page[0].ID != first.ID {
		t.Errorf("second page: got %+v, %v; want only the older link", page, err)
	}
	empty, err := listURLsByUser(c, other.id, 10, 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("no links: got %#v, %v; want empty non-nil slice", empty, err)
	}

	if err := deleteURLByCodeForUser(c, first.ShortURL, other.id); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's delete: got %v, want ErrNotFound", err)
	}
	if err := deleteURLByCodeForUser(c, first.ShortURL, owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := getURLByCode(c, first.ShortURL); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: got %v, want ErrNotFound", err)
	}
}

// useRedis swaps the shared client for the duration of a test.
func useRedis(t *testing.T, opts redis.Options, hooks ...redis.Hook) {
	t.Helper()
	old, client := redisDB, redis.NewClient(&opts)
	for _, h := range hooks {
		client.AddHook(h)
	}
	redisDB = client
	t.Cleanup(func() { redisDB = old; _ = client.Close() })
}

// failWrites rejects SET and DEL on one key; everything else reaches Redis.
type failWrites struct{ key string }

func (failWrites) DialHook(next redis.DialHook) redis.DialHook { return next }
func (failWrites) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (f failWrites) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(c context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if (cmd.Name() == "set" || cmd.Name() == "del") && len(args) > 1 && args[1] == f.key {
			err := errors.New("injected redis failure")
			cmd.SetErr(err)
			return err
		}
		return next(c, cmd)
	}
}

func wantRedirect(t *testing.T, r http.Handler, code, long string) {
	t.Helper()
	w := call(t, r, "GET", "/"+code, nil, "", randomIP())
	wantStatus(t, w, http.StatusFound)
	if got := w.Header().Get("Location"); got != long {
		t.Fatalf("Location = %q, want %q", got, long)
	}
}

func deleteLink(t *testing.T, r http.Handler, u testUser, code string) {
	t.Helper()
	wantStatus(t, call(t, r, "DELETE", "/api/url/shortened/"+code, nil, u.token, u.ip), http.StatusOK)
}

func wantGone(t *testing.T, r http.Handler, code string) {
	t.Helper()
	wantStatus(t, call(t, r, "GET", "/"+code, nil, "", randomIP()), http.StatusNotFound)
}

func TestIntegrationRedisOutage(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	const long = "https://example.com/outage"
	code := createLink(t, r, u, long)
	wantRedirect(t, r, code, long) // now cached
	healthy := redisDB

	useRedis(t, redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	wantRedirect(t, r, code, long)
	deleteLink(t, r, u, code)
	wantGone(t, r, code)

	// Redis returns still holding the old entry: it must not be served.
	redisDB = healthy
	if n, err := redisDB.Exists(ctx, code).Result(); err != nil || n != 1 {
		t.Fatalf("precondition: stale entry should remain (n=%d, err=%v)", n, err)
	}
	wantGone(t, r, code)
	if v, _ := redisDB.Get(ctx, code).Result(); v != tombstone {
		t.Errorf("eviction was not retried: cache holds %q", v)
	}
	if _, ok := untrusted.Load(code); ok {
		t.Error("code still marked after a successful retry")
	}
}

func TestIntegrationFailedInvalidation(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	const long = "https://example.com/invalidate"
	code := createLink(t, r, u, long)
	wantRedirect(t, r, code, long)
	t.Cleanup(func() { untrusted.Delete(code) })

	useRedis(t, *redisDB.Options(), failWrites{code})
	deleteLink(t, r, u, code) // PostgreSQL succeeded, so the request does
	if n, _ := redisDB.Exists(ctx, code).Result(); n != 1 {
		t.Fatal("precondition: stale entry should remain")
	}
	wantGone(t, r, code)
	wantGone(t, r, code)
}

func TestIntegrationMalformedCacheData(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	const long = "https://example.com/malformed"
	code := createLink(t, r, u, long)

	for name, bad := range map[string]string{
		"not json":     "not json",
		"empty object": "{}",
		"null":         "null",
		"wrong code":   `{"short_url":"other","long_url":"https://example.com/other"}`,
		"wrong type":   "", // a list instead of a string
	} {
		t.Run(name, func(t *testing.T) {
			redisDB.Del(ctx, code)
			var err error
			if name == "wrong type" {
				err = redisDB.LPush(ctx, code, "x").Err()
			} else {
				err = redisDB.Set(ctx, code, bad, time.Minute).Err()
			}
			if err != nil {
				t.Fatal(err)
			}
			wantRedirect(t, r, code, long)
			got, err := getOneFromCache(ctx, code)
			if err != nil || got.LongURL != long {
				t.Errorf("cache not repaired: %+v, %v", got, err)
			}
		})
	}
}

// A redirect that read the row before a delete must not cache it afterwards.
func TestIntegrationLateCacheFillAfterDelete(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	code := createLink(t, r, u, "https://example.com/race")
	row, err := getURLByCode(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	deleteLink(t, r, u, code)
	if err := setOneToCache(ctx, code, row); err != nil {
		t.Fatal(err)
	}
	wantGone(t, r, code)
}

// hungRedis accepts connections and never replies.
func hungRedis(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	useRedis(t, redis.Options{Addr: l.Addr().String(), ReadTimeout: 10 * time.Second, MaxRetries: -1})
}

func TestIntegrationCancelledCacheOperations(t *testing.T) {
	setupIntegration(t)
	const code = "cancel1"

	ops := map[string]func(context.Context) error{
		"read": func(c context.Context) error {
			_, err := getOneFromCache(c, code)
			return err
		},
		"write": func(c context.Context) error {
			return setOneToCache(c, code, &URL{ShortURL: code, LongURL: "https://example.com"})
		},
		"tombstone": func(c context.Context) error { return evictURL(c, code, true) },
		"delete":    func(c context.Context) error { return evictURL(c, code, false) },
	}

	for name, op := range ops {
		t.Run(name+" already cancelled", func(t *testing.T) {
			t.Cleanup(func() { untrusted.Delete(code) })
			if err := redisDB.Set(ctx, code, "before", time.Minute).Err(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { redisDB.Del(ctx, code) })

			c, cancel := context.WithCancel(context.Background())
			cancel()
			if err := op(c); !errors.Is(err, context.Canceled) {
				t.Errorf("got %v, want context.Canceled", err)
			}
			if v, _ := redisDB.Get(ctx, code).Result(); v != "before" {
				t.Errorf("Redis was changed: %q", v)
			}
		})

		t.Run(name+" cancelled while waiting", func(t *testing.T) {
			t.Cleanup(func() { untrusted.Delete(code) })
			hungRedis(t)
			c, cancel := context.WithCancel(context.Background())
			defer cancel()
			time.AfterFunc(100*time.Millisecond, cancel)

			start := time.Now()
			err := op(c)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("got %v, want context.Canceled", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("took %v after cancellation", d)
			}
			if name == "tombstone" || name == "delete" {
				if _, ok := untrusted.Load(code); !ok {
					t.Error("cancelled eviction must leave the code untrusted")
				}
			}
		})
	}
}

// cancelOnSet cancels the request just as the tombstone is about to be written.
type cancelOnSet struct{ cancel context.CancelFunc }

func (cancelOnSet) DialHook(next redis.DialHook) redis.DialHook { return next }
func (cancelOnSet) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h cancelOnSet) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(c context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "set" {
			h.cancel()
		}
		return next(c, cmd)
	}
}

func TestIntegrationDisconnectAfterDeleteStillEvicts(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	code := createLink(t, r, u, "https://example.com/disconnect")
	wantRedirect(t, r, code, "https://example.com/disconnect")

	c, cancel := context.WithCancel(context.Background())
	defer cancel()
	useRedis(t, *redisDB.Options(), cancelOnSet{cancel})

	if _, err := deleteURL(c, code, u.id); err != nil {
		t.Fatal(err)
	}
	if c.Err() == nil {
		t.Fatal("precondition: request context should be cancelled")
	}
	if v, _ := redisDB.Get(ctx, code).Result(); v != tombstone {
		t.Errorf("cache holds %q, want the tombstone", v)
	}
}

// addSessions inserts n sessions for a user, expiring the given interval from now.
func addSessions(t *testing.T, userID int64, n int, fromNow string) {
	t.Helper()
	_, err := dbPool.Exec(ctx, `INSERT INTO sessions (user_id, token_hash, expires_at)
		SELECT $1, decode(md5(random()::text || g::text), 'hex'), now() + $3::interval
		FROM generate_series(1, $2::int) g`, userID, n, fromNow)
	if err != nil {
		t.Fatal(err)
	}
}

func countSessions(t *testing.T, userID int64) int {
	t.Helper()
	var n int
	if err := dbPool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE user_id = $1`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegrationDeleteExpiredSessionsInBatches(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r) // signup leaves one valid session
	const expired = 2*sessionCleanupBatchSize + 5
	addSessions(t, u.id, expired, "-1 hour")

	n, err := deleteExpiredSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n < expired { // the database may hold other expired rows
		t.Errorf("deleted %d, want at least %d", n, expired)
	}
	if got := countSessions(t, u.id); got != 1 {
		t.Errorf("%d sessions left, want only the valid one", got)
	}
}

func TestIntegrationSessionExpiringNowIsDeleted(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)

	// now() is fixed inside a transaction, so this hits the boundary exactly.
	tx, err := dbPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	var id int64
	err = tx.QueryRow(ctx, `UPDATE sessions SET expires_at = now() WHERE user_id = $1 RETURNING id`, u.id).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deleteSessionBatch(ctx, tx, 1_000_000); err != nil {
		t.Fatal(err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE id = $1)`, id).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("a session expiring exactly now was kept")
	}
}

func TestIntegrationSessionCleanupCancellation(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	addSessions(t, u.id, 1, "-1 hour")

	tx, err := dbPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "LOCK TABLE sessions IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	c, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := deleteExpiredSessions(c); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v to stop", d)
	}

	// The worker must also stop while a run is blocked.
	workerCtx, stop := context.WithCancel(context.Background())
	done := startSessionCleanup(workerCtx, time.Hour)
	time.Sleep(200 * time.Millisecond)
	stop()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestIntegrationSessionCleanupWorkerRepeats(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)

	workerCtx, stop := context.WithCancel(context.Background())
	done := startSessionCleanup(workerCtx, 50*time.Millisecond)
	defer func() { stop(); <-done }()

	for round := 1; round <= 2; round++ {
		addSessions(t, u.id, 1, "-1 hour")
		deadline := time.Now().Add(3 * time.Second)
		for countSessions(t, u.id) != 1 {
			if time.Now().After(deadline) {
				t.Fatalf("round %d: expired session was not removed", round)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// Authentication must not depend on cleanup having run.
func TestIntegrationExpiredSessionIsRejected(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	if _, err := dbPool.Exec(ctx, `UPDATE sessions SET expires_at = now() - interval '1 second' WHERE user_id = $1`, u.id); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(t, r, "GET", "/api/url/", nil, u.token, u.ip), http.StatusUnauthorized)
}

// usePostgres points the app at another address for the duration of a test.
func usePostgres(t *testing.T, addr string) {
	t.Helper()
	pool, err := pgxpool.New(ctx, "postgres://secretuser:secretpass@"+addr+"/secretdb?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	old := dbPool
	dbPool = pool
	t.Cleanup(func() { dbPool = old; pool.Close() })
}

// silentServer accepts connections and never replies.
func silentServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return l.Addr().String()
}

func TestIntegrationHealth(t *testing.T) {
	setupIntegration(t)
	redisDown := func(t *testing.T) { useRedis(t, redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1}) }
	dbDown := func(t *testing.T) { usePostgres(t, "127.0.0.1:1") }

	tests := []struct {
		name   string
		broken []func(*testing.T)
		want   int
	}{
		{name: "healthy", want: http.StatusOK},
		{name: "postgres unavailable", broken: []func(*testing.T){dbDown}, want: http.StatusServiceUnavailable},
		{name: "redis unavailable", broken: []func(*testing.T){redisDown}, want: http.StatusServiceUnavailable},
		{name: "both unavailable", broken: []func(*testing.T){dbDown, redisDown}, want: http.StatusServiceUnavailable},
		{name: "postgres hangs", broken: []func(*testing.T){func(t *testing.T) { usePostgres(t, silentServer(t)) }}, want: http.StatusServiceUnavailable},
		{name: "redis hangs", broken: []func(*testing.T){hungRedis}, want: http.StatusServiceUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, broke := range tt.broken {
				broke(t)
			}
			r := newRouter()

			for path, want := range map[string]int{"/health/live": http.StatusOK, "/health/ready": tt.want, "/health": tt.want} {
				start := time.Now()
				w := call(t, r, "GET", path, nil, "", randomIP())
				wantStatus(t, w, want)

				wantBody := `{"status":"ok"}`
				if want != http.StatusOK {
					wantBody = `{"status":"unavailable"}` // nothing else, so no details leak
				}
				if got := w.Body.String(); got != wantBody {
					t.Errorf("%s body = %s, want %s", path, got, wantBody)
				}
				if d := time.Since(start); d > healthCheckTimeout+time.Second {
					t.Errorf("%s took %v", path, d)
				}
			}
		})
	}
}

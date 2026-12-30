//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func serveWithID(r http.Handler, c context.Context, method, path, id string, u testUser) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil).WithContext(c)
	req.Header.Set(requestIDHeader, id)
	req.Header.Set("Authorization", "Bearer "+u.token)
	req.RemoteAddr = u.ip + ":4000"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestIntegrationDatabaseErrorIsCorrelated(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	code := createLink(t, r, u, "https://example.com/logs")

	tx, err := dbPool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), "LOCK TABLE urls IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	logs := captureLogs(t)
	c, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	w := serveWithID(r, c, "DELETE", "/api/url/shortened/"+code, "corr-db", u)
	wantStatus(t, w, http.StatusInternalServerError)

	failed := logs.find(t, "delete url failed")
	if failed["level"] != "ERROR" || failed["request_id"] != "corr-db" || failed["code"] != code || failed["error"] == nil {
		t.Errorf("error record: %v", failed)
	}
	if access := logs.find(t, "request"); access["request_id"] != "corr-db" || access["status"] != float64(500) {
		t.Errorf("access record: %v", access)
	}
	if strings.Contains(logs.String(), u.token) {
		t.Error("session token was logged")
	}
}

func TestIntegrationCacheErrorIsCorrelated(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	code := createLink(t, r, u, "https://example.com/logs-cache")

	useRedis(t, redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { untrusted.Delete(code) })
	logs := captureLogs(t)
	wantStatus(t, serveWithID(r, context.Background(), "GET", "/"+code, "corr-cache", u), http.StatusFound)

	for _, msg := range []string{"cache read failed", "cache write failed"} {
		if rec := logs.find(t, msg); rec["request_id"] != "corr-cache" || rec["code"] != code {
			t.Errorf("%s: %v", msg, rec)
		}
	}
}

func TestIntegrationAuthSecretsAreNotLogged(t *testing.T) {
	r := setupIntegration(t)
	logs := captureLogs(t)
	u := newUser(t, r)
	ip := randomIP()
	call(t, r, "POST", "/api/auth/login", map[string]string{"email": "nobody@example.test", "password": "plaintext-password-1"}, "", ip)

	usePostgres(t, "127.0.0.1:1") // its DSN holds "secretpass"
	call(t, r, "POST", "/api/auth/login", map[string]string{"email": "nobody@example.test", "password": "plaintext-password-2"}, "", ip)
	call(t, r, "GET", "/api/url/", nil, u.token, u.ip)

	logs.find(t, "login: find user failed")
	logs.find(t, "authentication failed")
	for _, secret := range []string{"plaintext-password", "secretpass", u.token} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("%q was logged", secret)
		}
	}
}

func TestIntegrationSessionCleanupLogsStructured(t *testing.T) {
	r := setupIntegration(t)
	u := newUser(t, r)
	addSessions(t, u.id, 1, "-1 hour")
	logs := captureLogs(t)

	c, stop := context.WithCancel(context.Background())
	done := startSessionCleanup(c, time.Hour)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(logs.String(), "expired sessions deleted") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-done

	if rec := logs.find(t, "expired sessions deleted"); rec["worker"] != "session_cleanup" || rec["count"] == nil {
		t.Errorf("record: %v", rec)
	}
}

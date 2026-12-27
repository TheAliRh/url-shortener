package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func bodyLimitRouter(limit int64) *gin.Engine {
	r := gin.New()
	r.POST("/echo", bodyLimit(limit), func(c *gin.Context) {
		var req struct {
			Name string `json:"name" binding:"required"`
		}
		if !bindJSON(c, &req, "Invalid request") {
			return
		}
		c.JSON(http.StatusOK, gin.H{"name": req.Name})
	})
	return r
}

func TestBodyLimit(t *testing.T) {
	r := bodyLimitRouter(64)
	big := `{"name":"` + strings.Repeat("a", 500) + `"}`

	t.Run("small body passes", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/echo", strings.NewReader(`{"name":"ok"}`))
		if w := serve(r, req); w.Code != 200 {
			t.Errorf("status %d, want 200", w.Code)
		}
	})

	t.Run("declared length over the limit is refused up front", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/echo", strings.NewReader(big))
		w := serve(r, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status %d, want 413", w.Code)
		}
		if w.Header().Get("Connection") != "close" {
			t.Error("413 should ask the server to close the connection")
		}
	})

	t.Run("chunked body over the limit is cut off while reading", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/echo", strings.NewReader(big))
		req.ContentLength = -1 // unknown length, like Transfer-Encoding: chunked
		w := serve(r, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status %d, want 413 (body: %s)", w.Code, w.Body)
		}
	})

	t.Run("malformed JSON is 400, not 413", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/echo", strings.NewReader(`{nope`))
		w := serve(r, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Invalid request") {
			t.Errorf("status %d body %s, want 400 Invalid request", w.Code, w.Body)
		}
	})

	t.Run("missing required field is 400", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/echo", strings.NewReader(`{}`))
		if w := serve(r, req); w.Code != http.StatusBadRequest {
			t.Errorf("status %d, want 400", w.Code)
		}
	})
}

func TestSecurityHeaders(t *testing.T) {
	r := gin.New()
	r.Use(securityHeaders())
	r.GET("/x", func(c *gin.Context) { c.String(200, "ok") })
	r.GET("/api/x", noStore(), func(c *gin.Context) { c.String(200, "ok") })

	w := serve(r, httptest.NewRequest("GET", "/x", nil))
	want := map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "strict-origin-when-cross-origin",
		"Content-Security-Policy": apiCSP,
	}
	for h, v := range want {
		if got := w.Header().Get(h); got != v {
			t.Errorf("%s = %q, want %q", h, got, v)
		}
	}
	if w.Header().Get("Permissions-Policy") == "" {
		t.Error("Permissions-Policy missing")
	}
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS must not be sent over plain HTTP")
	}
	if w.Header().Get("Cache-Control") != "" {
		t.Error("only /api routes should be no-store")
	}

	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	if got := serve(r, req).Header().Get("Strict-Transport-Security"); got != hstsValue {
		t.Errorf("HSTS behind an HTTPS proxy = %q, want %q", got, hstsValue)
	}

	req = httptest.NewRequest("GET", "/x", nil)
	req.TLS = &tls.ConnectionState{}
	if serve(r, req).Header().Get("Strict-Transport-Security") == "" {
		t.Error("HSTS missing on a direct TLS connection")
	}

	if got := serve(r, httptest.NewRequest("GET", "/api/x", nil)).Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("noStore Cache-Control = %q", got)
	}
}

func TestByIP(t *testing.T) {
	key := func(remote string) string {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/", nil)
		c.Request.RemoteAddr = remote
		return byIP(c)
	}

	if key("203.0.113.5:1000") != key("203.0.113.5:2000") {
		t.Error("same IPv4, different port should share a bucket")
	}
	if key("203.0.113.5:1") == key("203.0.113.6:1") {
		t.Error("different IPv4 addresses must not share a bucket")
	}
	if key("[2001:db8:1:2::1]:1") != key("[2001:db8:1:2:ffff::9]:1") {
		t.Error("addresses in the same IPv6 /64 should share a bucket")
	}
	if key("[2001:db8:1:2::1]:1") == key("[2001:db8:1:3::1]:1") {
		t.Error("different IPv6 /64 networks must not share a bucket")
	}
	if key("[::ffff:203.0.113.5]:1") != "203.0.113.5" {
		t.Errorf("IPv4-mapped IPv6 = %q, want the plain IPv4 key", key("[::ffff:203.0.113.5]:1"))
	}
}

func TestByUserFallsBackToIP(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Request.RemoteAddr = "203.0.113.5:1"

	if got := byUser(c); !strings.HasPrefix(got, "ip:") {
		t.Errorf("without a user, byUser = %q, want an ip: fallback (never 'unlimited')", got)
	}
	c.Set(userIDKey, int64(42))
	if got := byUser(c); got != "u42" {
		t.Errorf("with user 42, byUser = %q, want u42", got)
	}
}

func TestStatusFor(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{
		{ErrNotFound, 404},
		{fmt.Errorf("lookup: %w", ErrNotFound), 404},
		{ErrInvalid, 400},
		{ErrUnauthorized, 401},
		{fmt.Errorf("%w: safe browsing: MALWARE", ErrBlockedURL), 422},
		{ErrSafetyUnavailable, 503},
		{errors.New("pq: connection refused to 10.0.0.5"), 500},
	}
	for _, c := range cases {
		status, msg := statusFor(c.err)
		if status != c.status {
			t.Errorf("statusFor(%v) = %d, want %d", c.err, status, c.status)
		}
		if status == 500 && msg != "Internal server error" {
			t.Errorf("500 message %q leaks internals", msg)
		}
	}
}

func TestQueryInt(t *testing.T) {
	get := func(q string) int {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/?"+q, nil)
		return queryInt(c, "limit", 50, 1, 100)
	}
	for q, want := range map[string]int{"": 50, "limit=abc": 50, "limit=10": 10, "limit=0": 1, "limit=-5": 1, "limit=100000": 100} {
		if got := get(q); got != want {
			t.Errorf("queryInt(%q) = %d, want %d", q, got, want)
		}
	}
}

func TestTooManyRequestsSetsRetryAfter(t *testing.T) {
	r := gin.New()
	r.GET("/", func(c *gin.Context) { tooManyRequests(c, 90e9) })
	w := serve(r, httptest.NewRequest("GET", "/", nil))
	if w.Code != 429 || w.Header().Get("Retry-After") != "90" {
		t.Errorf("status %d Retry-After %q, want 429 and 90", w.Code, w.Header().Get("Retry-After"))
	}
}

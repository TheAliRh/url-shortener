package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// records decodes the output, failing on any line that is not JSON.
func (b *safeBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.Lines(b.String()) {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("not JSON: %q", line)
		}
		out = append(out, r)
	}
	return out
}

func captureLogs(t *testing.T) *safeBuffer {
	t.Helper()
	old := slog.Default()
	b := &safeBuffer{}
	slog.SetDefault(newLogger(b))
	t.Cleanup(func() { slog.SetDefault(old) })
	return b
}

func TestRequestID(t *testing.T) {
	tests := []struct {
		name, supplied string
		keep           bool
	}{
		{name: "none"},
		{name: "valid", supplied: "abc-123_DEF.4", keep: true},
		{name: "longest", supplied: strings.Repeat("a", maxRequestIDLen), keep: true},
		{name: "too long", supplied: strings.Repeat("a", maxRequestIDLen+1)},
		{name: "newline", supplied: "a\n{\"level\":\"ERROR\"}"},
		{name: "space", supplied: "a b"},
		{name: "quote", supplied: `a"b`},
		{name: "non-ASCII", supplied: "idé"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			var inHandler string
			r := gin.New()
			r.Use(requestID())
			r.GET("/", func(c *gin.Context) {
				inHandler = requestIDFrom(c.Request.Context())
				slog.With("k", "v").ErrorContext(c.Request.Context(), "failed")
			})

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.supplied != "" {
				req.Header.Set(requestIDHeader, tt.supplied)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			got := w.Header().Get(requestIDHeader)
			if !validRequestID(got) || (got == tt.supplied) != tt.keep {
				t.Fatalf("supplied %q, got %q", tt.supplied, got)
			}
			records := logs.records(t)
			if inHandler != got || len(records) != 1 || records[0]["request_id"] != got {
				t.Errorf("not propagated: handler=%q logs=%v", inHandler, records)
			}
		})
	}
}

func TestGeneratedRequestIDsDiffer(t *testing.T) {
	if a, b := newRequestID(), newRequestID(); a == b || len(a) != 32 {
		t.Errorf("got %q and %q", a, b)
	}
}

func TestPanicAndAccessLogsHoldNoSecrets(t *testing.T) {
	logs := captureLogs(t)
	r := gin.New()
	r.Use(requestID(), accessLog(), recovery())
	r.GET("/boom", func(*gin.Context) { panic("boom") })

	req := httptest.NewRequest(http.MethodGet, "/boom?token=querysecret", nil)
	req.Header.Set("Authorization", "Bearer headersecret")
	req.Header.Set("Cookie", "s=cookiesecret")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	slog.Info("redaction", "password", "attrsecret")

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(logs.String(), "secret") {
		t.Errorf("secret in logs: %s", logs)
	}
	records := logs.records(t)
	if records[0]["msg"] != "panic" || records[1]["status"] != float64(500) ||
		records[0]["request_id"] != records[1]["request_id"] {
		t.Errorf("unexpected records: %v", records)
	}
}

func (b *safeBuffer) find(t *testing.T, msg string) map[string]any {
	t.Helper()
	for _, r := range b.records(t) {
		if r["msg"] == msg {
			return r
		}
	}
	t.Errorf("no %q record in:\n%s", msg, b.String())
	return map[string]any{}
}

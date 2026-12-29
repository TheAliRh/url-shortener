package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// With no database or Redis clients at all, any dependency use would panic (500).
func TestLivenessNeedsNoDependencies(t *testing.T) {
	db, cache := dbPool, redisDB
	dbPool, redisDB = nil, nil
	t.Cleanup(func() { dbPool, redisDB = db, cache })

	w := httptest.NewRecorder()
	newRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health/live", nil))

	if w.Code != http.StatusOK || w.Body.String() != `{"status":"ok"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

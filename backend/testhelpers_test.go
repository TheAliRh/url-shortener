package main

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

// setTestBase points the app at a fake public base URL for the duration of a test.
func setTestBase(t *testing.T, base string) {
	t.Helper()
	oldURL, oldHost := baseURL, baseHost
	t.Setenv("BaseURL", base)
	if err := initBaseURL(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { baseURL, baseHost = oldURL, oldHost })
}

// setBlocklist replaces the in-memory blocklist for the duration of a test.
func setBlocklist(t *testing.T, domains ...string) {
	t.Helper()
	old := blockedHosts.Load()
	set := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		set[d] = struct{}{}
	}
	blockedHosts.Store(&set)
	t.Cleanup(func() { blockedHosts.Store(old) })
}

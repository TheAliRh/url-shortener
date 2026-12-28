package main

import (
	"strings"
	"testing"
)

// Bad values are rejected before any connection is made, so no Redis is needed.
func TestInitCacheRejectsBadCacheDB(t *testing.T) {
	t.Setenv("CacheHost", "localhost")
	t.Setenv("CachePort", "6379")

	for _, raw := range []string{"abc", "-1", "1.5", " 1", "99999999999999999999"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("CacheDB", raw)
			err := initCache()
			if err == nil || !strings.Contains(err.Error(), "invalid CacheDB") {
				t.Fatalf("initCache() with CacheDB=%q: got %v, want invalid CacheDB error", raw, err)
			}
		})
	}
}

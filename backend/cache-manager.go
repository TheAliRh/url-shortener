package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var ctx = context.Background()

const (
	defaultCacheTTL = 24 * time.Hour
	cacheTTLJitter  = 0.10 // spread expiry by ±10% so popular links don't all expire together
)

var cacheTTL = defaultCacheTTL

// A deleted link leaves a tombstone, so that a redirect which read the row just
// before the delete cannot cache it again. It only has to outlive such a request.
const (
	tombstone    = "deleted"
	tombstoneTTL = 5 * time.Minute
)

// untrusted holds codes whose cache entry could not be updated. Redirects for
// them skip the cache. It is per process and is lost on restart.
var untrusted sync.Map // code -> *byte, unique per failure

// evictURL removes code from the cache, or tombstones it if the link is known to be deleted.
func evictURL(code string, deleted bool) error {
	mark := new(byte)
	untrusted.Store(code, mark) // before the call, which may be slow

	var err error
	if deleted {
		err = redisDB.Set(ctx, code, tombstone, tombstoneTTL).Err()
	} else {
		err = redisDB.Del(ctx, code).Err()
	}
	if err != nil {
		return fmt.Errorf("cache evict %q: %w", code, err)
	}
	untrusted.CompareAndDelete(code, mark) // keep a newer failure's mark
	return nil
}

func initCacheTTL() error {
	raw := os.Getenv("CacheTTL")
	if raw == "" {
		return nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Minute {
		return fmt.Errorf("invalid CacheTTL %q: use a duration of at least 1m, for example 24h", raw)
	}
	cacheTTL = d
	return nil
}

func ttlWithJitter() time.Duration {
	spread := float64(cacheTTL) * cacheTTLJitter * (rand.Float64()*2 - 1)
	return cacheTTL + time.Duration(spread)
}

func setOneToCache(key string, value *URL) error {

	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("cache marshal %q: %w", key, err)
	}

	if err := redisDB.SetNX(ctx, key, data, ttlWithJitter()).Err(); err != nil {
		return fmt.Errorf("cache set %q: %w", key, err)
	}

	return nil
}

func getOneFromCache(key string) (*URL, error) {

	response, err := redisDB.Get(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrCacheMiss
		}
		if redis.HasErrorPrefix(err, "WRONGTYPE") {
			return nil, fmt.Errorf("cache get %q: %w: %w", key, ErrCacheCorrupt, err)
		}
		return nil, fmt.Errorf("cache get %q: %w", key, err)
	}

	if response == tombstone {
		return nil, ErrNotFound
	}

	url := &URL{}

	if err := json.Unmarshal([]byte(response), url); err != nil {
		return nil, fmt.Errorf("cache decode %q: %w: %w", key, ErrCacheCorrupt, err)
	}
	// Valid JSON is not enough: "{}" or another link's record must not be served.
	if url.ShortURL != key || url.LongURL == "" {
		return nil, fmt.Errorf("cache decode %q: %w: wrong or missing fields", key, ErrCacheCorrupt)
	}

	return url, nil
}

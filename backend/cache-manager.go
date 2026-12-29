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

// await runs a Redis call and returns as soon as ctx ends. go-redis does not
// interrupt a command already waiting on the socket when ctx is cancelled, so
// an abandoned call finishes in the background, bounded by the client timeouts.
func await[T any](ctx context.Context, call func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}

	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1) // buffered, so an abandoned call can still exit
	go func() {
		value, err := call()
		done <- result{value, err}
	}()

	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// cleanupContext is for cache maintenance that must run even if the client has
// gone, such as evicting a link that is already deleted from the database.
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
}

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
func evictURL(ctx context.Context, code string, deleted bool) error {
	mark := new(byte)
	untrusted.Store(code, mark) // before the call, which may be slow

	client := redisDB // the call may outlive this function
	_, err := await(ctx, func() (int64, error) {
		if deleted {
			return 0, client.Set(ctx, code, tombstone, tombstoneTTL).Err()
		}
		return client.Del(ctx, code).Result()
	})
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

func setOneToCache(ctx context.Context, key string, value *URL) error {

	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("cache marshal %q: %w", key, err)
	}

	client, ttl := redisDB, ttlWithJitter()
	if _, err := await(ctx, func() (bool, error) {
		return client.SetNX(ctx, key, data, ttl).Result()
	}); err != nil {
		return fmt.Errorf("cache set %q: %w", key, err)
	}

	return nil
}

func getOneFromCache(ctx context.Context, key string) (*URL, error) {

	client := redisDB
	response, err := await(ctx, func() (string, error) {
		return client.Get(ctx, key).Result()
	})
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

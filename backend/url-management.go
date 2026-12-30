package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const (
	codeLength      = 7
	maxCodeAttempts = 5
)

// createShortURL validates and safety-checks longURL, then stores it under a new code owned by userID.
func createShortURL(ctx context.Context, longURL string, userID int64) (string, error) {

	longURL, err := validateLongURL(longURL)
	if err != nil {
		return "", err
	}
	if err := checkURLSafety(ctx, longURL); err != nil {
		return "", err
	}

	for attempt := 1; attempt <= maxCodeAttempts; attempt++ {
		code := generateRandomCode(codeLength)

		link, err := shortLink(code)
		if err != nil {
			return "", fmt.Errorf("build short link: %w", err)
		}

		now := time.Now().UTC()
		url := URL{
			ID:        0, // ID will be auto-incremented by the database
			ShortURL:  code,
			LongURL:   longURL,
			CreatedAt: now,
			UpdatedAt: now,
			UserID:    userID,
		}

		// Add the short URL and long URL to the database
		err = insertURL(ctx, &url)
		if err == nil {
			slog.InfoContext(ctx, "short url created", "url", link, "user_id", userID)
			return link, nil
		}

		if !errors.Is(err, ErrDuplicate) {
			return "", fmt.Errorf("create short url: %w", err) // a real failure, don't retry
		}

		slog.WarnContext(ctx, "short code collision, retrying", "attempt", attempt, "max_attempts", maxCodeAttempts)
	}

	return "", fmt.Errorf("create short url: no free code after %d attempts", maxCodeAttempts)
}

// deleteURL removes a link only if userID owns it. A link owned by someone else
// is reported as ErrNotFound, so its existence is not revealed.
func deleteURL(ctx context.Context, shortURL string, userID int64) (string, error) {

	err := deleteURLByCodeForUser(ctx, shortURL, userID)
	if err != nil {
		// A cancelled delete may still have committed, so drop the cached copy to be safe.
		if ctx.Err() != nil {
			cleanupCtx, cancel := cleanupContext(ctx)
			defer cancel()
			if cacheErr := evictURL(cleanupCtx, shortURL, false); cacheErr != nil {
				slog.ErrorContext(ctx, "cache eviction failed", "error", cacheErr, "code", shortURL)
			}
		}
		return "", err
	}

	// Without this the link would keep redirecting from the cache until its TTL runs out.
	cleanupCtx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := evictURL(cleanupCtx, shortURL, true); err != nil {
		slog.ErrorContext(ctx, "cache eviction failed", "error", err, "code", shortURL)
	}

	return "1", nil // the API reports the number of links deleted
}

// getShortURL reads from the database only: the cached copy has no owner, so it cannot prove ownership.
func getShortURL(ctx context.Context, shortURL string, userID int64) (*URL, error) {
	return getURLByCodeForUser(ctx, shortURL, userID)
}

// findURL is the public lookup used by redirects (cache first, then database).
// Cache failures are logged and never fail the lookup.
func findURL(ctx context.Context, shortURL string) (*URL, error) {

	if _, skip := untrusted.Load(shortURL); skip {
		url, err := getURLByCode(ctx, shortURL)
		if err == nil || errors.Is(err, ErrNotFound) {
			// retry the eviction that failed earlier
			if cacheErr := evictURL(ctx, shortURL, err != nil); cacheErr != nil {
				slog.ErrorContext(ctx, "cache eviction retry failed", "error", cacheErr, "code", shortURL)
			}
		}
		return url, err
	}

	cachedURL, err := getOneFromCache(ctx, shortURL)
	switch {
	case err == nil:
		return cachedURL, nil
	case errors.Is(err, ErrNotFound): // tombstone
		return nil, ErrNotFound
	case errors.Is(err, ErrCacheCorrupt):
		slog.ErrorContext(ctx, "corrupt cache entry", "error", err, "code", shortURL)
		if err := evictURL(ctx, shortURL, false); err != nil {
			slog.ErrorContext(ctx, "cache eviction failed", "error", err, "code", shortURL)
		}
	case !errors.Is(err, ErrCacheMiss):
		slog.ErrorContext(ctx, "cache read failed", "error", err, "code", shortURL)
	}

	url, err := getURLByCode(ctx, shortURL)
	if err != nil {
		return nil, err
	}

	// fill the cache for next time (key = the code only, same as getOneFromCache)
	if err := setOneToCache(ctx, shortURL, url); err != nil {
		slog.ErrorContext(ctx, "cache write failed", "error", err, "code", shortURL)
	}

	return url, nil
}

// getAllURLS returns one page of the caller's links, newest first.
func getAllURLS(ctx context.Context, userID int64, limit, offset int) ([]URL, error) {
	return listURLsByUser(ctx, userID, limit, offset)
}

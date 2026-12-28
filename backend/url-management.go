package main

import (
	"context"
	"errors"
	"fmt"
	"log"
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
		err = addOneToDatabase(ctx, url, "urls")
		if err == nil {
			log.Printf("Short URL created: %s for user %d\n", link, userID)
			return link, nil
		}

		if !errors.Is(err, ErrDuplicate) {
			return "", fmt.Errorf("create short url: %w", err) // a real failure, don't retry
		}

		log.Printf("[WARN] short code collision (attempt %d/%d), retrying", attempt, maxCodeAttempts)
	}

	return "", fmt.Errorf("create short url: no free code after %d attempts", maxCodeAttempts)
}

// deleteURL removes a link only if userID owns it. A link owned by someone else
// is reported as ErrNotFound, so its existence is not revealed.
func deleteURL(ctx context.Context, shortURL string, userID int64) (string, error) {

	response, err := deleteOneFromDatabase(ctx, "short_url = $1 AND user_id = $2", "urls", shortURL, userID)
	if err != nil {
		// A cancelled delete may still have committed, so drop the cached copy to be safe.
		if ctx.Err() != nil {
			if cacheErr := deleteOneFromCache(shortURL); cacheErr != nil {
				log.Printf("[ERROR] cache: %v", cacheErr)
			}
		}
		return "", err
	}

	// Without this the link would keep redirecting from the cache until its TTL runs out.
	if err := deleteOneFromCache(shortURL); err != nil {
		log.Printf("[ERROR] cache: %v", err)
	}

	return response, nil
}

// getShortURL reads from the database only: the cached copy has no owner, so it cannot prove ownership.
func getShortURL(ctx context.Context, shortURL string, userID int64) (*URL, error) {
	return getOneFromDatabase(ctx, "urls", "short_url = $1 AND user_id = $2", &URL{}, shortURL, userID)
}

// findURL is the public lookup used by redirects (cache first, then database).
func findURL(ctx context.Context, shortURL string) (*URL, error) {

	cachedURL, err := getOneFromCache(shortURL)
	if err == nil {
		return cachedURL, nil
	}

	if !errors.Is(err, ErrCacheMiss) {
		log.Printf("[ERROR] cache: %v", err)
	}

	url, err := getOneFromDatabase(ctx, "urls", "short_url = $1", &URL{}, shortURL)
	if err != nil {
		return nil, err
	}

	// fill the cache for next time (key = the code only, same as getOneFromCache)
	if err := setOneToCache(shortURL, url); err != nil {
		log.Printf("[ERROR] cache: %v", err)
	}

	return url, nil
}

// getAllURLS returns one page of the caller's links, newest first.
func getAllURLS(ctx context.Context, userID int64, limit, offset int) ([]URL, error) {

	docs, err := getManyFromDatabase(ctx, "user_id = $1 ORDER BY id DESC LIMIT $2 OFFSET $3", "urls", userID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer docs.Close()

	response := []URL{}

	for docs.Next() {

		doc := URL{}

		err := docs.Scan(
			&doc.ID,
			&doc.ShortURL,
			&doc.LongURL,
			&doc.CreatedAt,
			&doc.UpdatedAt,
			&doc.UserID,
		)
		if err != nil {
			return nil, err
		}

		response = append(response, doc)
	}

	return response, docs.Err()
}

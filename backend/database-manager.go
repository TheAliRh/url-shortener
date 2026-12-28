package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// urlColumns lists the urls columns in the order scanURL reads them.
const urlColumns = "id, short_url, long_url, created_at, updated_at, user_id"

const pgUniqueViolation = "23505"

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation
}

// scanURL reads one row selected with urlColumns. pgx.Row is also satisfied by pgx.Rows.
func scanURL(row pgx.Row) (URL, error) {
	var u URL
	err := row.Scan(&u.ID, &u.ShortURL, &u.LongURL, &u.CreatedAt, &u.UpdatedAt, &u.UserID)
	return u, err
}

// insertURL stores url and sets url.ID to the generated id.
// It returns ErrDuplicate if the short code is taken.
func insertURL(ctx context.Context, url *URL) error {
	const query = `INSERT INTO urls (short_url, long_url, created_at, updated_at, user_id)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id`

	err := dbPool.QueryRow(ctx, query,
		url.ShortURL, url.LongURL, url.CreatedAt, url.UpdatedAt, url.UserID,
	).Scan(&url.ID)
	if isUniqueViolation(err) {
		return fmt.Errorf("insert url: %w: %w", ErrDuplicate, err)
	}
	if err != nil {
		return fmt.Errorf("insert url: %w", err)
	}
	return nil
}

// getURLByCodeForUser returns ErrNotFound if the code is missing or owned by someone else.
func getURLByCodeForUser(ctx context.Context, code string, userID int64) (*URL, error) {
	const query = "SELECT " + urlColumns + " FROM urls WHERE short_url = $1 AND user_id = $2"
	return getURL(dbPool.QueryRow(ctx, query, code, userID))
}

// getURLByCode is the public lookup: it does not check ownership.
func getURLByCode(ctx context.Context, code string) (*URL, error) {
	const query = "SELECT " + urlColumns + " FROM urls WHERE short_url = $1"
	return getURL(dbPool.QueryRow(ctx, query, code))
}

func getURL(row pgx.Row) (*URL, error) {
	u, err := scanURL(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get url: %w", err)
	}
	return &u, nil
}

// listURLsByUser returns one page of a user's links, newest first. It never returns a nil slice on success.
func listURLsByUser(ctx context.Context, userID int64, limit, offset int) ([]URL, error) {
	const query = "SELECT " + urlColumns + " FROM urls WHERE user_id = $1 ORDER BY id DESC LIMIT $2 OFFSET $3"

	rows, err := dbPool.Query(ctx, query, userID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list urls: %w", err)
	}
	defer rows.Close()

	urls := []URL{}
	for rows.Next() {
		u, err := scanURL(rows)
		if err != nil {
			return nil, fmt.Errorf("list urls: %w", err)
		}
		urls = append(urls, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list urls: %w", err)
	}
	return urls, nil
}

// deleteURLByCodeForUser returns ErrNotFound if the code is missing or owned by someone else.
func deleteURLByCodeForUser(ctx context.Context, code string, userID int64) error {
	const query = "DELETE FROM urls WHERE short_url = $1 AND user_id = $2"

	tag, err := dbPool.Exec(ctx, query, code, userID)
	if err != nil {
		return fmt.Errorf("delete url: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

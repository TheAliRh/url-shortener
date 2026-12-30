package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

// userIDKey is the gin context key that authRequired() fills with the caller's user ID.
const userIDKey = "userID"

// newAPIKey returns the plaintext key (show it once), its hash, and a display prefix.
func newAPIKey() (plain string, hash []byte, prefix string, err error) {
	plain, hash, err = newToken(apiKeyPrefix)
	if err != nil {
		return "", nil, "", err
	}
	return plain, hash, plain[:10], nil
}

// hashKey is the SHA-256 of a token. Tokens are 256 random bits, so a fast hash
// is enough (unlike passwords, which need argon2id).
func hashKey(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// lookupAPIKey resolves an "sk_..." key to its owner and records the use.
func lookupAPIKey(ctx context.Context, plain string) (int64, error) {
	var userID int64
	err := dbPool.QueryRow(ctx,
		`UPDATE api_keys SET last_used_at = now()
		 WHERE key_hash = $1 AND revoked_at IS NULL
		 RETURNING user_id`, hashKey(plain)).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrUnauthorized
		}
		return 0, fmt.Errorf("lookup api key: %w", err)
	}
	return userID, nil
}

// authRequired accepts "Authorization: Bearer <session token or API key>".
func authRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || token == "" {
			c.Header("WWW-Authenticate", `Bearer realm="api"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			return
		}

		userID, err := authenticate(c.Request.Context(), token)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) {
				c.Header("WWW-Authenticate", `Bearer realm="api"`)
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
				return
			}
			slog.ErrorContext(c.Request.Context(), "authentication failed", "error", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}

		c.Set(userIDKey, userID)
		c.Next()
	}
}

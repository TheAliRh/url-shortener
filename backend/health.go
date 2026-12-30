package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// healthCheckTimeout bounds one readiness check, including both dependencies.
const healthCheckTimeout = 2 * time.Second

// liveHandler only shows that the process can answer. It must not use dependencies.
func liveHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// readyHandler reports whether PostgreSQL and Redis both answer in time.
// Errors are logged, never returned, because they can name hosts and users.
func readyHandler(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), healthCheckTimeout)
	defer cancel()

	// Read the clients here: an abandoned Redis ping may outlive the request.
	db, cache := dbPool, redisDB

	redisErr := make(chan error, 1)
	go func() {
		_, err := await(ctx, func() (string, error) { return cache.Ping(ctx).Result() })
		redisErr <- err
	}()
	dbErr := db.Ping(ctx)

	status, code := "ok", http.StatusOK
	for name, err := range map[string]error{"postgres": dbErr, "redis": <-redisErr} {
		if err != nil {
			slog.ErrorContext(c.Request.Context(), "readiness check failed", "error", err, "dependency", name)
			status, code = "unavailable", http.StatusServiceUnavailable
		}
	}
	c.JSON(code, gin.H{"status": status})
}

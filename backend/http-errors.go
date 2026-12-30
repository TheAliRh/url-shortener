package main

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// HandlerFunc is a Gin handler that reports failure by returning an error.
type HandlerFunc func(c *gin.Context) error

// handle adapts a HandlerFunc to a gin.HandlerFunc. It is the only place that
// logs request errors and decides what the client sees.
func handle(h HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		err := h(c)
		if err == nil {
			return
		}

		status, message := statusFor(err)

		// Client errors (4xx) are expected, so only log server failures
		if status >= http.StatusInternalServerError {
			slog.ErrorContext(c.Request.Context(), "request failed", "error", err, "status", status, "method", c.Request.Method, "route", c.FullPath())
		}

		if c.Writer.Written() {
			return // the handler already started a response, too late to change it
		}

		c.AbortWithStatusJSON(status, gin.H{"error": message})
	}
}

type errorMapping struct {
	target  error
	status  int
	message string
}

var errorMappings = []errorMapping{
	{ErrNotFound, http.StatusNotFound, "Short URL not found"},
	{ErrInvalid, http.StatusBadRequest, "Invalid request"},
	{ErrUnauthorized, http.StatusUnauthorized, "Unauthorized"},
	{ErrBlockedURL, http.StatusUnprocessableEntity, "This link can't be shortened because it may be unsafe."},
	{ErrSafetyUnavailable, http.StatusServiceUnavailable, "Couldn't verify this link right now. Try again shortly."},
}

// statusFor maps an error to an HTTP status and a client-safe message.
func statusFor(err error) (int, string) {
	for _, m := range errorMappings {
		if errors.Is(err, m.target) {
			return m.status, m.message
		}
	}

	// Anything unrecognized is a server problem: never leak its details
	return http.StatusInternalServerError, "Internal server error"
}

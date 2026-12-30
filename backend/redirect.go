package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

func redirectURL(ctx context.Context, shortURL string) (string, error) {

	url, err := findURL(ctx, shortURL)
	if err != nil {
		return "", err
	}
	return url.LongURL, nil
}

func redirectHandler(c *gin.Context) {
	code := c.Param("code")

	if !validCode(code) { // skip the DB for junk like /wp-login.php
		c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
		return
	}

	originalURL, err := redirectURL(c.Request.Context(), code)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
			return
		}
		slog.ErrorContext(c.Request.Context(), "redirect failed", "error", err, "code", code)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
		return
	}

	if isBlockedDestination(originalURL) {
		c.Header("Content-Security-Policy", htmlPageCSP)
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusGone, "text/html; charset=utf-8", []byte(blockedPage))
		return
	}

	c.Redirect(http.StatusFound, originalURL)
}

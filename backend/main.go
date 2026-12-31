package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

func main() {
	slog.SetDefault(newLogger(os.Stderr))
	redis.SetLogger(redisLogger{})
	gin.DebugPrintFunc = func(format string, v ...any) { slog.Debug(fmt.Sprintf(format, v...)) }
	// Load environment variables from .env if available.
	// Deployment platforms may provide environment variables directly.
	err := godotenv.Load()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fatal("loading .env failed", "error", err)
	}

	// Gin's debug mode is opt-in through GIN_MODE.
	gin.SetMode(cmp.Or(os.Getenv("GIN_MODE"), gin.ReleaseMode))

	// "migrate" is an explicit command; starting the server never changes the schema.
	if len(os.Args) > 1 {
		if os.Args[1] != "migrate" {
			fatal("unknown command", "command", os.Args[1], "usage", migrateUsage)
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if err := runMigrateCommand(ctx, os.Args[2:], os.Stdout); err != nil {
			fatal("migrate failed", "error", err)
		}
		return
	}

	addr, err := serverAddressFromEnv()
	if err != nil {
		fatal("invalid configuration", "error", err)
	}

	if err := initBaseURL(); err != nil {
		fatal("invalid configuration", "error", err)
	}

	// Initialize database connection
	err = initDB()
	if err != nil {
		fatal("database setup failed", "error", err)
	}
	defer closeDB()

	// Initialize cache connection
	err = initCache()
	if err != nil {
		fatal("cache setup failed", "error", err)
	}
	defer closeCache()

	if err := initCacheTTL(); err != nil {
		fatal("cache setup failed", "error", err)
	}

	if err := initURLSafety(); err != nil {
		fatal("url safety setup failed", "error", err)
	}

	if err := initAuth(); err != nil {
		fatal("auth setup failed", "error", err)
	}

	cleanupInterval, err := sessionCleanupInterval()
	if err != nil {
		fatal("invalid configuration", "error", err)
	}

	router := newRouter()

	slog.Info("starting server", "address", addr)

	srv := &http.Server{
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelError),
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	// Cancelled on Ctrl+C / SIGTERM, or when main returns.
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	// Deferred calls run last-in first-out, so the worker stops before closeDB.
	cleanupDone := startSessionCleanup(stop, cleanupInterval)
	defer func() {
		cancel()
		<-cleanupDone
	}()

	// Finish in-flight requests before main returns and closes the connections.
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-stop.Done()
		shutdownCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown failed", "error", err)
		}
	}()

	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server failed", "error", err) // not fatal: that would skip the deferred closes
		return
	}
	<-shutdownDone
	slog.Info("server stopped")

}

// newRouter builds the full route tree. Tests call it without the request logger.
func newRouter() *gin.Engine {
	// Routers
	router := gin.New()
	router.Use(requestID(), accessLog(), recovery())
	router.Use(securityHeaders()) // must come before the routes it should protect

	{
		router.GET("/health/live", noStore(), liveHandler)
		router.GET("/health/ready", noStore(), readyHandler)
		router.GET("/health", noStore(), readyHandler) // kept for existing callers

		router.GET("/favicon.ico", func(c *gin.Context) { c.Status(http.StatusNoContent) })

		router.GET("/:code", rateLimit(ruleRedirectIP, byIP), redirectHandler)
	}

	api := router.Group("/api", noStore(), bodyLimit(maxAPIBody), rateLimit(ruleAPIIP, byIP))

	auth := api.Group("/auth", bodyLimit(maxAPIBody))
	{
		auth.POST("/signup", signupHandler)
		auth.POST("/login", loginHandler)
		auth.POST("/logout", authRequired(), logoutHandler)
	}

	url := api.Group("/url", authRequired(), rateLimit(ruleAPIUser, byUser))
	{
		url.POST("/shorten", rateLimit(ruleCreateIP, byIP), rateLimit(ruleCreateUser, byUser), func(c *gin.Context) { // Endpoint for creating short URL

			var req struct {
				LongURL string `json:"long_url" binding:"required"`
			}
			if !bindJSON(c, &req, "Invalid request") {
				return
			}

			userID := c.GetInt64(userIDKey)

			// Create the short URL using the provided long URL
			shortURL, err := createShortURL(c.Request.Context(), req.LongURL, userID)
			if err != nil {
				switch {
				case errors.Is(err, ErrInvalid):
					c.JSON(http.StatusBadRequest, gin.H{"error": "Only valid http and https URLs are allowed"})
				case errors.Is(err, ErrBlockedURL):
					c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "This link can't be shortened because it may be unsafe."})
				case errors.Is(err, ErrSafetyUnavailable):
					c.Header("Retry-After", "30")
					c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Couldn't verify this link right now. Try again shortly."})
				default:
					slog.ErrorContext(c.Request.Context(), "create url failed", "error", err)
					c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				}
				return
			}

			c.JSON(http.StatusOK, gin.H{"short_url": shortURL})
		})

		url.DELETE("/shortened/:shortURL", func(c *gin.Context) { // Endpoint for removing a single short url
			shortURL := c.Param("shortURL")

			userID := c.GetInt64(userIDKey)
			resp, err := deleteURL(c.Request.Context(), shortURL, userID)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
					return
				} else {
					slog.ErrorContext(c.Request.Context(), "delete url failed", "error", err, "code", shortURL)
					c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
					return
				}
			}
			c.JSON(http.StatusOK, gin.H{"message": resp})
		})
		url.GET("/shortened/:shortURL", func(c *gin.Context) { // Endpoint for retrieving long URL
			shortURL := c.Param("shortURL")

			// Retrieve the long URL associated with the provided short URL
			userID := c.GetInt64(userIDKey)
			URLdoc, err := getShortURL(c.Request.Context(), shortURL, userID)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
				} else {
					slog.ErrorContext(c.Request.Context(), "get url failed", "error", err, "code", shortURL)
					c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				}
				return
			}

			c.JSON(http.StatusOK, gin.H{"url": URLdoc})
		})
		url.GET("/", func(c *gin.Context) { // Endpoint for getting all of the urls

			userID := c.GetInt64(userIDKey)
			limit := queryInt(c, "limit", 50, 1, 100)
			offset := queryInt(c, "offset", 0, 0, 1_000_000)

			resp, err := getAllURLS(c.Request.Context(), userID, limit, offset)
			if err != nil {
				slog.ErrorContext(c.Request.Context(), "list urls failed", "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				return
			}

			c.JSON(http.StatusOK, gin.H{"urls": resp})
		})

	}

	// By default no proxy is trusted and only the TCP address is used.
	var proxies []string
	if raw := os.Getenv("TrustedProxies"); raw != "" {
		proxies = strings.Split(raw, ",")
	}
	if err := router.SetTrustedProxies(proxies); err != nil {
		fatal("proxy setup failed", "error", err)
	}

	return router
}

// queryInt reads an integer query parameter, falling back to def and clamping to [lo, hi].
func queryInt(c *gin.Context, name string, def, lo, hi int) int {
	n, err := strconv.Atoi(c.Query(name))
	if err != nil {
		return def
	}
	return min(max(n, lo), hi)
}

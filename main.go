package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

func main() {
	// Load environment variables from .env file
	err := godotenv.Load()
	if err != nil {
		log.Fatalf("[FATAL] No .env file: %v", err)
	}
	port := os.Getenv("Port")
	host := os.Getenv("Host")

	if err := initBaseURL(); err != nil {
		log.Fatalf("[FATAL] config: %v", err)
	}

	// Initialize database connection
	err = initDB()
	if err != nil {
		log.Fatalf("[FATAL] database: %v", err)
	}
	defer closeDB()

	// Initialize cache connection
	err = initCache()
	if err != nil {
		log.Fatalf("[FATAL] cache: %v", err)
	}
	defer closeCache()

	if err := initCacheTTL(); err != nil {
		log.Fatalf("[FATAL] cache: %v", err)
	}
	if err := initAuth(); err != nil {
		log.Fatalf("[FATAL] auth: %v", err)
	}
	if err := initURLSafety(); err != nil {
		log.Fatalf("[FATAL] url safety: %v", err)
	}

	// Routers
	router := gin.Default()
	if err := router.SetTrustedProxies(nil); err != nil { // not behind a proxy: use the TCP address only
		log.Fatalf("[FATAL] proxies: %v", err)
	}
	router.Use(securityHeaders())

	router.GET("/health", func(c *gin.Context) { // Endpoint for health check
		c.JSON(200, gin.H{"status": "ok"})
	})
	router.GET("/favicon.ico", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	// Public short links: /<code>
	router.GET("/:code", rateLimit(ruleRedirectIP, byIP), redirectHandler)

	api := router.Group("/api", noStore(), bodyLimit(maxAPIBody), rateLimit(ruleAPIIP, byIP))

	auth := api.Group("/auth", bodyLimit(maxAuthBody))
	{
		auth.POST("/signup", signupHandler)
		auth.POST("/login", loginHandler)
		auth.POST("/logout", authRequired(), logoutHandler)
	}

	url := api.Group("/url", authRequired(), rateLimit(ruleAPIUser, byUser))
	{
		url.POST("/shorten", rateLimit(ruleCreateIP, byIP), rateLimit(ruleCreateUser, byUser), func(c *gin.Context) { // Endpoint for creating short URL

			var req UserRequest

			// Bind the incoming JSON to the UserRequest struct and validate it
			if !bindJSON(c, &req, "Invalid request") {
				return
			}

			// Create the short URL using the provided long URL
			shortURL, err := createShortURL(c.Request.Context(), req.LongURL, c.GetInt64(userIDKey))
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
					log.Printf("[ERROR] create: %v", err)
					c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				}
				return
			}

			c.JSON(http.StatusOK, gin.H{"short_url": shortURL})
		})

		url.DELETE("/shortened/:shortURL", func(c *gin.Context) { // Endpoint for removing a single short url
			shortURL := c.Param("shortURL")

			resp, err := deleteURL(shortURL, c.GetInt64(userIDKey))
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
					return
				}
				log.Printf("[ERROR] delete: %v", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				return
			}
			c.JSON(http.StatusOK, gin.H{"message": resp})
		})

		url.GET("/shortened/:shortURL", func(c *gin.Context) { // Endpoint for retrieving long URL
			shortURL := c.Param("shortURL")

			URLdoc, err := getShortURL(shortURL, c.GetInt64(userIDKey))
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
				} else {
					log.Printf("[ERROR] get: %v", err)
					c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				}
				return
			}

			c.JSON(http.StatusOK, gin.H{"url": URLdoc})
		})

		url.GET("/", func(c *gin.Context) { // Endpoint for listing the caller's urls (paginated)
			limit := queryInt(c, "limit", 50, 1, 100)
			offset := queryInt(c, "offset", 0, 0, 1_000_000)

			resp, err := getAllURLS(c.GetInt64(userIDKey), limit, offset)
			if err != nil {
				log.Printf("[ERROR] list: %v", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				return
			}

			c.JSON(http.StatusOK, gin.H{"urls": resp})
		})
	}

	srv := &http.Server{
		Addr:              host + ":" + port,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	// Graceful shutdown: on Ctrl+C / SIGTERM finish in-flight requests, then let the deferred closeDB/closeCache run.
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	go func() {
		<-stop.Done()
		shutdownCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("[ERROR] shutdown: %v", err)
		}
	}()

	log.Printf("Starting server on port %v...\n", port)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("[ERROR] server: %v", err)
		return
	}
	log.Print("Server stopped")
}

// queryInt reads an integer query parameter, falling back to def and clamping to [lo, hi].
func queryInt(c *gin.Context, name string, def, lo, hi int) int {
	n, err := strconv.Atoi(c.Query(name))
	if err != nil {
		return def
	}
	return min(max(n, lo), hi)
}

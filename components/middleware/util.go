package middleware

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

func ConcurrencyLimiter(maxConcurrent int) gin.HandlerFunc {
	l := newLimiter(maxConcurrent, "")
	return func(c *gin.Context) { l.run(c, c.Next) }
}

// limiter caps concurrent requests. With a key it runs at most once per
// request, so a group that installs it twice (RequireLogin plus
// HandlerFuncs) doesn't take two slots and stall itself under load.
type limiter struct {
	sem chan struct{}
	key string
}

func newLimiter(maxConcurrent int, key string) *limiter {
	return &limiter{sem: make(chan struct{}, maxConcurrent), key: key}
}

func (l *limiter) run(c *gin.Context, next func()) {
	if l.key != "" {
		if _, done := c.Get(l.key); done {
			next()
			return
		}
		c.Set(l.key, true)
	}
	select {
	case l.sem <- struct{}{}:
		defer func() { <-l.sem }()
		next()
	case <-time.After(1 * time.Second):
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"error": "server busy",
		})
	}
}

// Default per-request limits: at most DefaultMaxConcurrent requests in
// flight across every group that uses them, each with a
// DefaultRequestTimeout deadline on its context.
const (
	DefaultMaxConcurrent  = 100
	DefaultRequestTimeout = 30 * time.Second
)

var defaultLimiter = newLimiter(DefaultMaxConcurrent, "middleware.defaultLimiter")

// HandlerFuncs applies the default limits as separate handlers. RequireLogin
// and its variants already apply them, so a group that uses those doesn't
// need these too (installing both is harmless: the limit is taken once).
var HandlerFuncs = []gin.HandlerFunc{
	func(c *gin.Context) { defaultLimiter.run(c, c.Next) },
	RequestTimeout(DefaultRequestTimeout),
}

// withDefaults runs next under the default limits.
func withDefaults(c *gin.Context, next func()) {
	defaultLimiter.run(c, func() {
		ctx, cancel := context.WithTimeout(c.Request.Context(), DefaultRequestTimeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		next()
	})
}

func ErrorHandlerMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		// Check if any error was set but not handled
		if len(c.Errors) > 0 && !c.Writer.Written() {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"error": "internal server error",
			})
		}
	}
}

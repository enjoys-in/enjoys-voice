package middleware

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/response"
)

// RateLimit allows each client IP limit requests per fixed window, counted in
// the shared cache so every API instance enforces the same budget. A cache
// outage lets requests through.
func RateLimit(c cache.Cache, name string, limit int, window time.Duration) gin.HandlerFunc {
	prefix := "ratelimit:" + name + ":"
	return func(ctx *gin.Context) {
		slot := strconv.FormatInt(time.Now().UnixNano()/int64(window), 10)
		n, err := c.IncrBy(ctx.Request.Context(), prefix+ctx.ClientIP()+":"+slot, 1, 2*window)
		if err == nil && n > int64(limit) {
			ctx.Header("Retry-After", strconv.Itoa(int(window.Seconds())))
			response.Error(ctx, http.StatusTooManyRequests, "Too many requests")
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}

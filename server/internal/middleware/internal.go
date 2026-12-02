package middleware

import (
	"crypto/subtle"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/gin-gonic/gin"
)

const InternalKeyHeader = "X-Internal-Key"

// RequireInternalKey guards service-to-service routes with the shared
// INTERNAL_API_KEY. An empty key denies every request.
func RequireInternalKey(key string) gin.HandlerFunc {
	expected := []byte(key)
	return func(c *gin.Context) {
		got := []byte(c.GetHeader(InternalKeyHeader))
		if len(expected) == 0 || subtle.ConstantTimeCompare(got, expected) != 1 {
			response.Unauthorized(c, "Invalid internal key")
			c.Abort()
			return
		}
		c.Next()
	}
}

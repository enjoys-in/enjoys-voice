package handler

import (
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/transfer"
	"github.com/enjoys-in/enjoys-voice/api/internal/response"
)

// ParkHandler lists parked calls → GET /park.
type ParkHandler struct {
	kv redis.Cmdable
}

func NewParkHandler(kv redis.Cmdable) *ParkHandler { return &ParkHandler{kv: kv} }

func (h *ParkHandler) List(c *gin.Context) {
	out, err := transfer.ListParked(c.Request.Context(), h.kv)
	if err != nil {
		response.Internal(c, err.Error())
		return
	}
	response.OK(c, out)
}

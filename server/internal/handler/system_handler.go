package handler

import (
	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

// SystemHandler serves the live system views the apps used to get from the
// Node engine: the user directory with presence, engine health, live call
// metrics and the call configuration.
type SystemHandler struct {
	svc service.SystemService
}

func NewSystemHandler(svc service.SystemService) *SystemHandler {
	return &SystemHandler{svc: svc}
}

// Directory → GET /directory
func (h *SystemHandler) Directory(c *gin.Context) {
	users, err := h.svc.Directory(c.Request.Context())
	if err != nil {
		response.Internal(c, err.Error())
		return
	}
	response.OK(c, users)
}

// Health → GET /system/health
func (h *SystemHandler) Health(c *gin.Context) {
	response.OK(c, h.svc.Health(c.Request.Context()))
}

// Metrics → GET /metrics
func (h *SystemHandler) Metrics(c *gin.Context) {
	snap, err := h.svc.Metrics(c.Request.Context())
	if err != nil {
		response.Internal(c, err.Error())
		return
	}
	response.OK(c, snap)
}

// Config → GET /system/config
func (h *SystemHandler) Config(c *gin.Context) {
	response.OK(c, h.svc.Config())
}

package handler

import (
	"github.com/enjoys-in/enjoys-voice/api/internal/smsrelay"
	"github.com/gin-gonic/gin"
)

type SMSRelayHandler struct {
	hub *smsrelay.Hub
}

func NewSMSRelayHandler(hub *smsrelay.Hub) *SMSRelayHandler {
	return &SMSRelayHandler{hub: hub}
}

// Connect upgrades the relay phone's WebSocket and blocks while it is attached.
func (h *SMSRelayHandler) Connect(c *gin.Context) {
	h.hub.Serve(c.Writer, c.Request)
}

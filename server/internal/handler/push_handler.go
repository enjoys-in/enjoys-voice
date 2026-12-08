package handler

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

// PushHandler lets the mobile app register the device that should ring for
// the signed-in user's calls. The extension always comes from the JWT.
type PushHandler struct {
	svc service.PushTokenService
}

func NewPushHandler(svc service.PushTokenService) *PushHandler {
	return &PushHandler{svc: svc}
}

type pushTokenRequest struct {
	Token    string `json:"token"`
	Platform string `json:"platform"`
}

// Register → POST /push/register {token, platform}
func (h *PushHandler) Register(c *gin.Context) {
	ext, req, ok := h.parse(c)
	if !ok {
		return
	}
	if err := h.svc.Register(c.Request.Context(), ext, req.Token, req.Platform); err != nil {
		h.fail(c, err)
		return
	}
	response.Created(c, "Device registered", gin.H{"registered": true})
}

// Unregister → POST /push/unregister {token}
func (h *PushHandler) Unregister(c *gin.Context) {
	ext, req, ok := h.parse(c)
	if !ok {
		return
	}
	if err := h.svc.Unregister(c.Request.Context(), ext, req.Token); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, gin.H{"unregistered": true})
}

func (h *PushHandler) parse(c *gin.Context) (string, pushTokenRequest, bool) {
	var req pushTokenRequest
	ext := c.GetString("extension")
	if ext == "" {
		response.Unauthorized(c, "Missing extension")
		return "", req, false
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request body")
		return "", req, false
	}
	return ext, req, true
}

func (h *PushHandler) fail(c *gin.Context, err error) {
	if errors.Is(err, service.ErrPushTokenInvalid) {
		response.BadRequest(c, err.Error())
		return
	}
	response.Internal(c, err.Error())
}

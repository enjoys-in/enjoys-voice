package handler

import (
	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

func (h *AuthHandler) WithSipCredentials(s service.SipCredentialService) *AuthHandler {
	h.sipCreds = s
	return h
}

// RotateSipPassword issues a new SIP password for the caller's own extension;
// devices using the old one must re-register with it.
func (h *AuthHandler) RotateSipPassword(c *gin.Context) {
	ext, _ := c.Get("extension")
	extStr, _ := ext.(string)
	if extStr == "" {
		response.Unauthorized(c, "Not authenticated")
		return
	}
	if h.sipCreds == nil {
		response.Internal(c, "SIP credentials are not configured")
		return
	}
	pw, err := h.sipCreds.Rotate(c.Request.Context(), extStr)
	if err != nil {
		response.Internal(c, "Could not rotate SIP password")
		return
	}
	response.OK(c, gin.H{"password": pw})
}

// sipConfig is the SIP connection info returned to the user's own clients.
func (h *AuthHandler) sipConfig(c *gin.Context, ext string) gin.H {
	cfg := gin.H{
		"wsUrl":        h.sip.WsURL(),
		"sipWsUrl":     h.sip.SipWsURL(),
		"domain":       h.sip.Domain,
		"trunkEnabled": h.sip.TrunkEnabled,
	}
	if h.sipCreds != nil {
		if pw, err := h.sipCreds.Password(c.Request.Context(), ext); err == nil {
			cfg["password"] = pw
		}
	}
	return cfg
}

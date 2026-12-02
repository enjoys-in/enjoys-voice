package handler

import (
	"errors"
	"log"
	"net/http"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/enjoys-in/enjoys-voice/api/internal/tts"
	"github.com/gin-gonic/gin"
)

type TtsHandler struct {
	ttsSvc service.TtsService
}

func NewTtsHandler(ts service.TtsService) *TtsHandler {
	return &TtsHandler{ttsSvc: ts}
}

type ttsRenderRequest struct {
	Text      string `json:"text" binding:"required"`
	Voice     string `json:"voice"`
	Ephemeral bool   `json:"ephemeral"`
}

// Render returns the IVR-sound-dir relative path of the cached prompt,
// synthesizing it on first use.
func (h *TtsHandler) Render(c *gin.Context) {
	var req ttsRenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "text is required")
		return
	}

	file, err := h.ttsSvc.Render(c.Request.Context(), req.Text, req.Voice, req.Ephemeral)
	switch {
	case err == nil:
		response.OK(c, gin.H{"file": file})
	case errors.Is(err, tts.ErrDisabled):
		response.Error(c, http.StatusServiceUnavailable, "TTS synthesis is not configured")
	case errors.Is(err, service.ErrTtsEmptyText),
		errors.Is(err, service.ErrTtsTextTooLong),
		errors.Is(err, service.ErrTtsInvalidVoice):
		response.BadRequest(c, err.Error())
	default:
		log.Printf("tts render: %v", err)
		response.Error(c, http.StatusBadGateway, "TTS synthesis failed")
	}
}

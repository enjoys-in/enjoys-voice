package handler

import (
	"errors"
	"log"
	"net/http"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/gin-gonic/gin"
)

type TtsHandler struct {
	ttsSvc service.TtsService
	// PreviewLimit throttles previews, which cloud providers bill for.
	PreviewLimit gin.HandlerFunc
}

func NewTtsHandler(ts service.TtsService, previewLimit gin.HandlerFunc) *TtsHandler {
	return &TtsHandler{ttsSvc: ts, PreviewLimit: previewLimit}
}

type ttsRenderRequest struct {
	Text      string `json:"text" binding:"required"`
	Provider  string `json:"provider"`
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
	file, err := h.ttsSvc.Render(c.Request.Context(), req.Text, req.Provider, req.Voice, req.Ephemeral)
	if err != nil {
		ttsError(c, err, "TTS synthesis failed")
		return
	}
	response.OK(c, gin.H{"file": file})
}

func (h *TtsHandler) Providers(c *gin.Context) {
	response.OK(c, h.ttsSvc.Providers())
}

func (h *TtsHandler) Voices(c *gin.Context) {
	voices, err := h.ttsSvc.Voices(c.Request.Context(), c.Query("provider"))
	if err != nil {
		ttsError(c, err, "Could not list voices")
		return
	}
	response.OK(c, voices)
}

type ttsPreviewRequest struct {
	Text     string `json:"text" binding:"required"`
	Provider string `json:"provider"`
	Voice    string `json:"voice"`
	Language string `json:"language"`
}

// Preview returns the spoken sample as audio/wav.
func (h *TtsHandler) Preview(c *gin.Context) {
	var req ttsPreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "text is required")
		return
	}
	wav, err := h.ttsSvc.Preview(c.Request.Context(), req.Text, req.Provider, req.Voice, req.Language)
	if err != nil {
		ttsError(c, err, "TTS synthesis failed")
		return
	}
	c.Data(http.StatusOK, "audio/wav", wav)
}

// ttsError maps provider and input errors; anything else is the provider's
// failure, reported as failed.
func ttsError(c *gin.Context, err error, failed string) {
	switch {
	case errors.Is(err, tts.ErrNotConfigured):
		response.Error(c, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, tts.ErrUnknownProvider),
		errors.Is(err, service.ErrTtsEmptyText),
		errors.Is(err, service.ErrTtsTextTooLong),
		errors.Is(err, service.ErrTtsInvalidVoice):
		response.BadRequest(c, err.Error())
	default:
		log.Printf("tts: %v", err)
		response.Error(c, http.StatusBadGateway, failed)
	}
}

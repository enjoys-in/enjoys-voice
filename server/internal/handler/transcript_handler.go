package handler

import (
	"errors"
	"net/http"

	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/gin-gonic/gin"
)

type TranscriptHandler struct {
	transcriptSvc service.TranscriptService
}

func NewTranscriptHandler(ts service.TranscriptService) *TranscriptHandler {
	return &TranscriptHandler{transcriptSvc: ts}
}

// ForCall → GET /transcripts/:callId (participants of the call, or admins).
func (h *TranscriptHandler) ForCall(c *gin.Context) {
	lines, err := h.transcriptSvc.ForCall(c.Request.Context(), c.Param("callId"), c.GetString("extension"), middleware.IsAdmin(c))
	switch {
	case err == nil:
		response.OK(c, lines)
	case errors.Is(err, service.ErrCallNotFound):
		response.NotFound(c, "Call not found")
	case errors.Is(err, service.ErrTranscriptForbidden):
		response.Error(c, http.StatusForbidden, "Not a participant of this call")
	default:
		response.Internal(c, "Failed to load transcript")
	}
}

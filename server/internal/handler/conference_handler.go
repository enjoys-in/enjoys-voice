package handler

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

// ConferenceHandler serves the Control Plane Conferences tab (admin): live
// rooms and their controls, booked rooms and recordings.
type ConferenceHandler struct {
	svc service.ConferenceService
}

func NewConferenceHandler(svc service.ConferenceService) *ConferenceHandler {
	return &ConferenceHandler{svc: svc}
}

func writeConferenceErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrConferenceNotFound):
		response.NotFound(c, "Not found")
	case errors.Is(err, service.ErrConferenceInvalid):
		response.BadRequest(c, err.Error())
	case errors.Is(err, service.ErrConferenceOffline), errors.Is(err, service.ErrConferenceFailed):
		response.Conflict(c, err.Error())
	default:
		response.Internal(c, err.Error())
	}
}

func (h *ConferenceHandler) Live(c *gin.Context) {
	out, err := h.svc.Live(c.Request.Context())
	if err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.OK(c, out)
}

func (h *ConferenceHandler) Control(c *gin.Context) {
	var in service.ConferenceControl
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	if err := h.svc.Control(c.Request.Context(), c.GetString("extension"), c.Param("room"), in); err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.Success(c, "Done", nil)
}

func (h *ConferenceHandler) ListScheduled(c *gin.Context) {
	out, err := h.svc.ListScheduled(c.Request.Context())
	if err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.OK(c, out)
}

func (h *ConferenceHandler) Schedule(c *gin.Context) {
	var in service.ScheduledConferenceInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	out, err := h.svc.Schedule(c.Request.Context(), c.GetString("extension"), &in)
	if err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.Created(c, "Conference booked", out)
}

func (h *ConferenceHandler) UpdateScheduled(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var in service.ScheduledConferenceInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	out, err := h.svc.UpdateScheduled(c.Request.Context(), id, &in)
	if err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.Success(c, "Conference updated", out)
}

func (h *ConferenceHandler) DeleteScheduled(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	if err := h.svc.DeleteScheduled(c.Request.Context(), id); err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.Success(c, "Conference deleted", nil)
}

func (h *ConferenceHandler) Recordings(c *gin.Context) {
	out, err := h.svc.Recordings(c.Request.Context(), c.Query("room"))
	if err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.OK(c, out)
}

// RecordingAudio streams the raw WAV (not enveloped).
func (h *ConferenceHandler) RecordingAudio(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	p, err := h.svc.RecordingFile(c.Request.Context(), id)
	if err != nil {
		writeConferenceErr(c, err)
		return
	}
	c.Header("Content-Type", "audio/wav")
	c.File(p)
}

func (h *ConferenceHandler) DeleteRecording(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	if err := h.svc.DeleteRecording(c.Request.Context(), id); err != nil {
		writeConferenceErr(c, err)
		return
	}
	response.Success(c, "Recording deleted", nil)
}

package handler

import (
	"errors"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

func writeRoutingErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrRingGroupNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		response.NotFound(c, "Not found")
	case errors.Is(err, service.ErrRingGroupTaken), errors.Is(err, service.ErrBlockedCallerDup):
		response.Conflict(c, err.Error())
	case errors.Is(err, service.ErrRoutingInvalid):
		response.BadRequest(c, err.Error())
	default:
		response.Internal(c, err.Error())
	}
}

func idParam(c *gin.Context) (uint, bool) {
	id, ok := parseID(c.Param("id"))
	if !ok {
		response.BadRequest(c, "Invalid id")
	}
	return id, ok
}

// RingGroupHandler manages ring groups (admin); anyone signed in may list
// them to pick one as a routing destination.
type RingGroupHandler struct {
	svc service.RingGroupService
}

func NewRingGroupHandler(svc service.RingGroupService) *RingGroupHandler {
	return &RingGroupHandler{svc: svc}
}

func (h *RingGroupHandler) List(c *gin.Context) {
	out, err := h.svc.List(c.Request.Context())
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.OK(c, out)
}

func (h *RingGroupHandler) Get(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	g, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.OK(c, g)
}

func (h *RingGroupHandler) Create(c *gin.Context) {
	var in service.RingGroupInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	g, err := h.svc.Create(c.Request.Context(), &in)
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.Created(c, "Ring group created", g)
}

func (h *RingGroupHandler) Update(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var in service.RingGroupInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	g, err := h.svc.Update(c.Request.Context(), id, &in)
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.Success(c, "Ring group updated", g)
}

func (h *RingGroupHandler) Delete(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), id); err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.Success(c, "Ring group deleted", nil)
}

// FollowMeHandler serves a user's follow-me list → /follow-me/:ext.
type FollowMeHandler struct {
	svc service.FollowMeService
}

func NewFollowMeHandler(svc service.FollowMeService) *FollowMeHandler {
	return &FollowMeHandler{svc: svc}
}

func (h *FollowMeHandler) Get(c *gin.Context) {
	f, err := h.svc.Get(c.Request.Context(), c.Param("ext"))
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.OK(c, f)
}

func (h *FollowMeHandler) Set(c *gin.Context) {
	var in service.FollowMeView
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	f, err := h.svc.Set(c.Request.Context(), c.Param("ext"), &in)
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.Success(c, "Follow-me saved", f)
}

// BlockedCallerHandler manages the company-wide block list (admin).
type BlockedCallerHandler struct {
	svc service.BlockedCallerService
}

func NewBlockedCallerHandler(svc service.BlockedCallerService) *BlockedCallerHandler {
	return &BlockedCallerHandler{svc: svc}
}

func (h *BlockedCallerHandler) List(c *gin.Context) {
	out, err := h.svc.List(c.Request.Context())
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.OK(c, out)
}

func (h *BlockedCallerHandler) Add(c *gin.Context) {
	var in service.BlockedCallerInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	b, err := h.svc.Add(c.Request.Context(), c.GetString("extension"), &in)
	if err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.Created(c, "Caller blocked", b)
}

func (h *BlockedCallerHandler) Remove(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	if err := h.svc.Remove(c.Request.Context(), id); err != nil {
		writeRoutingErr(c, err)
		return
	}
	response.Success(c, "Caller unblocked", nil)
}

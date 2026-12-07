package handler

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

// CallQueueHandler manages call queues (admin) and serves their history.
type CallQueueHandler struct {
	svc service.CallQueueService
}

func NewCallQueueHandler(svc service.CallQueueService) *CallQueueHandler {
	return &CallQueueHandler{svc: svc}
}

// List → GET /queues
func (h *CallQueueHandler) List(c *gin.Context) {
	out, err := h.svc.List(c.Request.Context())
	if err != nil {
		response.Internal(c, err.Error())
		return
	}
	response.OK(c, out)
}

// Get → GET /queues/:id
func (h *CallQueueHandler) Get(c *gin.Context) {
	id, ok := queueID(c)
	if !ok {
		return
	}
	q, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		writeQueueErr(c, err)
		return
	}
	response.OK(c, q)
}

// Create → POST /queues
func (h *CallQueueHandler) Create(c *gin.Context) {
	var in service.QueueInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	q, err := h.svc.Create(c.Request.Context(), &in)
	if err != nil {
		writeQueueErr(c, err)
		return
	}
	response.Created(c, "Queue created", q)
}

// Update → PUT /queues/:id
func (h *CallQueueHandler) Update(c *gin.Context) {
	id, ok := queueID(c)
	if !ok {
		return
	}
	var in service.QueueInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	q, err := h.svc.Update(c.Request.Context(), id, &in)
	if err != nil {
		writeQueueErr(c, err)
		return
	}
	response.Success(c, "Queue updated", q)
}

// Delete → DELETE /queues/:id
func (h *CallQueueHandler) Delete(c *gin.Context) {
	id, ok := queueID(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), id); err != nil {
		writeQueueErr(c, err)
		return
	}
	response.Success(c, "Queue deleted", nil)
}

// Stats → GET /queues/stats?days=7
func (h *CallQueueHandler) Stats(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
	out, err := h.svc.Stats(c.Request.Context(), days)
	if err != nil {
		response.Internal(c, err.Error())
		return
	}
	response.OK(c, out)
}

func queueID(c *gin.Context) (uint, bool) {
	id, ok := parseID(c.Param("id"))
	if !ok {
		response.BadRequest(c, "Invalid queue id")
	}
	return id, ok
}

func writeQueueErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrQueueNotFound):
		response.NotFound(c, err.Error())
	case errors.Is(err, service.ErrQueueSlugTaken):
		response.Conflict(c, err.Error())
	case errors.Is(err, service.ErrQueueInvalid):
		response.BadRequest(c, err.Error())
	default:
		response.Internal(c, err.Error())
	}
}

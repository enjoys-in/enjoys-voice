package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/response"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
)

const widgetMaxBody = 4 << 10

// WidgetHandler serves the public click-to-call widget API. Browsers
// authenticate with the publishable key, bound to the key's Origins and IPs;
// backends use the secret key as a Bearer token.
type WidgetHandler struct {
	svc service.WidgetService
	// Limit throttles the public routes per client IP.
	Limit gin.HandlerFunc
}

func NewWidgetHandler(svc service.WidgetService, limit gin.HandlerFunc) *WidgetHandler {
	return &WidgetHandler{svc: svc, Limit: limit}
}

type widgetRequest struct {
	PublicKey      string `json:"publicKey"`
	Key            string `json:"key"`
	CustomerNumber string `json:"customerNumber"`
	To             string `json:"to"`
}

// Config → POST /widget/config
func (h *WidgetHandler) Config(c *gin.Context) {
	in := readWidgetRequest(c)
	out, err := h.svc.Config(c.Request.Context(), in.publicKey(c), c.GetHeader("Origin"), c.ClientIP())
	if err != nil {
		widgetFail(c, err)
		return
	}
	response.OK(c, out)
}

// Session → POST /widget/session
func (h *WidgetHandler) Session(c *gin.Context) {
	in := readWidgetRequest(c)
	out, err := h.svc.Session(c.Request.Context(), in.publicKey(c), c.GetHeader("Origin"), c.ClientIP())
	if err != nil {
		widgetFail(c, err)
		return
	}
	response.Created(c, "Created", out)
}

// Token → POST /widget/token
func (h *WidgetHandler) Token(c *gin.Context) {
	in := readWidgetRequest(c)
	out, err := h.svc.Token(c.Request.Context(), in.publicKey(c), bearer(c))
	if err != nil {
		widgetFail(c, err)
		return
	}
	response.Created(c, "Created", out)
}

// Callback → POST /widget/callback
func (h *WidgetHandler) Callback(c *gin.Context) {
	in := readWidgetRequest(c)
	customer := in.CustomerNumber
	if customer == "" {
		customer = in.To
	}
	out, err := h.svc.Callback(c.Request.Context(), in.publicKey(c), bearer(c), customer)
	if err != nil {
		widgetFail(c, err)
		return
	}
	response.Created(c, "Created", out)
}

// readWidgetRequest reads the optional JSON body; an empty body is fine since
// the key may come in the X-Api-Key header.
func readWidgetRequest(c *gin.Context) widgetRequest {
	var in widgetRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, widgetMaxBody)
	_ = c.ShouldBindJSON(&in)
	return in
}

func (r widgetRequest) publicKey(c *gin.Context) string {
	for _, k := range []string{r.PublicKey, r.Key, c.GetHeader("X-Api-Key")} {
		if k = strings.TrimSpace(k); k != "" {
			return k
		}
	}
	return ""
}

func bearer(c *gin.Context) string {
	auth := c.GetHeader("Authorization")
	if len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func widgetFail(c *gin.Context, err error) {
	var we *service.WidgetError
	if errors.As(err, &we) {
		response.Error(c, we.Status, we.Message)
		return
	}
	response.Internal(c, "Widget request failed")
}

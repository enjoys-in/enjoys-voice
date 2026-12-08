package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/enjoys-in/enjoys-voice/api/internal/cloudtrunk"
	"github.com/enjoys-in/enjoys-voice/api/internal/response"
)

// CloudTrunkHandler exposes the PSTN providers' REST APIs to admins:
// placing calls, sending texts and forking live calls' audio.
type CloudTrunkHandler struct {
	providers map[string]cloudtrunk.Provider
}

func NewCloudTrunkHandler(providers map[string]cloudtrunk.Provider) *CloudTrunkHandler {
	return &CloudTrunkHandler{providers: providers}
}

type cloudTrunkStatus struct {
	Name    string          `json:"name"`
	Enabled bool            `json:"enabled"`
	SIP     *cloudtrunk.SIP `json:"sip,omitempty"`
}

func (h *CloudTrunkHandler) status(name string) cloudTrunkStatus {
	p, ok := h.providers[name]
	if !ok {
		return cloudTrunkStatus{Name: name}
	}
	sip := p.SIP()
	return cloudTrunkStatus{Name: name, Enabled: true, SIP: &sip}
}

// List → GET /cloud-trunks
func (h *CloudTrunkHandler) List(c *gin.Context) {
	out := make([]cloudTrunkStatus, 0, len(cloudtrunk.Names))
	for _, n := range cloudtrunk.Names {
		out = append(out, h.status(n))
	}
	response.OK(c, out)
}

// Get → GET /cloud-trunks/:provider
func (h *CloudTrunkHandler) Get(c *gin.Context) {
	name := c.Param("provider")
	for _, n := range cloudtrunk.Names {
		if n == name {
			response.OK(c, h.status(name))
			return
		}
	}
	response.NotFound(c, "Unknown provider")
}

func (h *CloudTrunkHandler) provider(c *gin.Context) (cloudtrunk.Provider, bool) {
	p, ok := h.providers[c.Param("provider")]
	if !ok {
		response.Error(c, http.StatusServiceUnavailable, "Provider not enabled")
	}
	return p, ok
}

type originateRequest struct {
	To           string `json:"to" binding:"required"`
	From         string `json:"from"`
	AnswerURL    string `json:"answerUrl"`
	Instructions string `json:"instructions"`
}

// Originate → POST /cloud-trunks/:provider/originate
func (h *CloudTrunkHandler) Originate(c *gin.Context) {
	p, ok := h.provider(c)
	if !ok {
		return
	}
	var in originateRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "to is required")
		return
	}
	res, err := p.Originate(c.Request.Context(), cloudtrunk.Call{
		To: in.To, From: or(in.From, p.SIP().CallerID), AnswerURL: in.AnswerURL, Instructions: in.Instructions,
	})
	h.reply(c, res, err)
}

type smsRequest struct {
	To   string `json:"to" binding:"required"`
	From string `json:"from"`
	Text string `json:"text" binding:"required"`
}

// SMS → POST /cloud-trunks/:provider/sms
func (h *CloudTrunkHandler) SMS(c *gin.Context) {
	p, ok := h.provider(c)
	if !ok {
		return
	}
	var in smsRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "to and text are required")
		return
	}
	res, err := p.SendSMS(c.Request.Context(), in.To, or(in.From, p.SIP().CallerID), in.Text)
	h.reply(c, res, err)
}

type streamRequest struct {
	CallID        string            `json:"callId" binding:"required"`
	WSURL         string            `json:"wsUrl" binding:"required"`
	Track         string            `json:"track"`
	Name          string            `json:"name"`
	Bidirectional bool              `json:"bidirectional"`
	ContentType   string            `json:"contentType"`
	Parameters    map[string]string `json:"parameters"`
}

// Stream → POST /cloud-trunks/:provider/stream
func (h *CloudTrunkHandler) Stream(c *gin.Context) {
	p, ok := h.provider(c)
	if !ok {
		return
	}
	var in streamRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		response.BadRequest(c, "callId and wsUrl are required")
		return
	}
	if !strings.HasPrefix(in.WSURL, "wss://") {
		response.BadRequest(c, "wsUrl must be a secure wss:// URL")
		return
	}
	res, err := p.StartStream(c.Request.Context(), in.CallID, cloudtrunk.Stream{
		WSURL: in.WSURL, Track: in.Track, Name: in.Name, Bidirectional: in.Bidirectional,
		ContentType: in.ContentType, Parameters: in.Parameters,
	})
	h.reply(c, res, err)
}

func (h *CloudTrunkHandler) reply(c *gin.Context, res cloudtrunk.Result, err error) {
	var api *cloudtrunk.APIError
	switch {
	case err == nil:
		response.Created(c, "Created", res)
	case errors.Is(err, cloudtrunk.ErrMissing), errors.Is(err, cloudtrunk.ErrUnsupported):
		response.BadRequest(c, err.Error())
	case errors.As(err, &api):
		response.Error(c, http.StatusBadGateway, api.Error())
	default:
		response.Error(c, http.StatusBadGateway, "Provider request failed")
	}
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

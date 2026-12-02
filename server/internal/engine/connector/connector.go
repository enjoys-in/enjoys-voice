// Package connector runs the IVR integrations stored in the connectors table.
package connector

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

type Loader func(ctx context.Context, id uint) (*models.Connector, error)

type Handler interface {
	Kind() string
	Send(ctx context.Context, config json.RawMessage, payload any) (any, error)
}

// Runner resolves a connector by id and dispatches to its handler. Failures
// are logged and reported as not OK so the call flow always continues.
type Runner struct {
	load     Loader
	handlers map[string]Handler
	log      *slog.Logger
}

func NewRunner(load Loader, log *slog.Logger, handlers ...Handler) *Runner {
	r := &Runner{load: load, log: log, handlers: make(map[string]Handler, len(handlers))}
	for _, h := range handlers {
		r.handlers[h.Kind()] = h
	}
	return r
}

func (r *Runner) Run(ctx context.Context, connectorID, kind string, payload any, callID string) ivr.ConnectorResult {
	log := r.log.With("connector", connectorID, "kind", kind, "call_id", callID)
	id, err := strconv.ParseUint(connectorID, 10, 64)
	if err != nil || id == 0 {
		log.Warn("ivr connector not selected")
		return ivr.ConnectorResult{}
	}
	h, ok := r.handlers[kind]
	if !ok {
		log.Warn("ivr connector kind not supported")
		return ivr.ConnectorResult{}
	}
	c, err := r.load(ctx, uint(id))
	switch {
	case err != nil || c == nil:
		log.Warn("ivr connector not found", "err", err)
		return ivr.ConnectorResult{}
	case c.Type != kind:
		log.Warn("ivr connector has another type", "type", c.Type)
		return ivr.ConnectorResult{}
	case !c.Enabled:
		log.Warn("ivr connector disabled", "name", c.Name)
		return ivr.ConnectorResult{}
	}
	data, err := h.Send(ctx, json.RawMessage(c.Config), payload)
	if err != nil {
		log.Warn("ivr connector failed", "name", c.Name, "err", err)
		return ivr.ConnectorResult{}
	}
	log.Info("ivr connector sent", "name", c.Name)
	return ivr.ConnectorResult{OK: true, Data: data}
}

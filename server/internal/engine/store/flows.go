// Package store is the engine's data access, compatible with what the Node
// engine reads and writes so both can run against the same data.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

const flowCacheTTL = 24 * time.Hour

// Flows loads enabled IVR flows by entry extension through the shared cache
// ("ivr:<hash>", JSON graph, "" = no flow) that the API clears on every save.
type Flows struct {
	db    *gorm.DB
	cache cache.Cache
}

func NewFlows(db *gorm.DB, c cache.Cache) *Flows { return &Flows{db: db, cache: c} }

// Has reports whether extension is the entry of an enabled IVR flow.
func (f *Flows) Has(ctx context.Context, extension string) (bool, error) {
	flow, err := f.Load(ctx, extension)
	return flow != nil && flow.Enabled, err
}

func (f *Flows) Load(ctx context.Context, extension string) (*ivr.Flow, error) {
	key := cache.IvrKey(extension)
	if v, err := f.cache.Get(ctx, key); err == nil {
		if v != "" {
			var flow ivr.Flow
			if json.Unmarshal([]byte(v), &flow) == nil {
				return &flow, nil
			}
		} else if ok, _ := f.cache.Exists(ctx, key); ok {
			return nil, nil
		}
	}

	var row models.IvrFlow
	err := f.db.WithContext(ctx).Where("extension = ? AND enabled = ?", extension, true).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		_ = f.cache.Set(ctx, key, "", flowCacheTTL)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	flow, err := ivr.ParseFlow(row.ID, row.Name, row.Extension, row.Enabled, row.Graph)
	if err != nil {
		return nil, err
	}
	flow.Voice = ivr.Voice{Provider: row.TtsProvider, ID: row.TtsVoice}
	flow.Owner = row.OwnerExtension
	if b, err := json.Marshal(flow); err == nil {
		_ = f.cache.Set(ctx, key, string(b), flowCacheTTL)
	}
	return flow, nil
}

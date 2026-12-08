package queues

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
)

const (
	catalogPoll    = 3 * time.Second
	catalogRefresh = 5 * time.Minute
)

// Source loads every enabled queue.
type Source interface {
	Queues(ctx context.Context) ([]acd.Queue, error)
}

// Versions reads the queue config version that the API bumps on each save.
type Versions interface {
	Get(ctx context.Context, key string) (string, error)
}

// Catalog is the set of configured queues, reloaded when the config version
// changes (and every few minutes in case a change was missed).
type Catalog struct {
	src      Source
	ver      Versions
	log      *slog.Logger
	cur      atomic.Pointer[catalogState]
	onReload func()
}

type catalogState struct {
	byID  map[string]acd.Queue
	order []string
}

func NewCatalog(src Source, ver Versions, log *slog.Logger) *Catalog {
	c := &Catalog{src: src, ver: ver, log: log.With("component", "queue-catalog")}
	c.set(nil)
	return c
}

// StaticCatalog is a fixed set of queues.
func StaticCatalog(defs ...acd.Queue) *Catalog {
	c := &Catalog{log: slog.Default()}
	c.set(defs)
	return c
}

func (c *Catalog) set(defs []acd.Queue) {
	st := &catalogState{byID: make(map[string]acd.Queue, len(defs)), order: make([]string, 0, len(defs))}
	for _, q := range defs {
		if _, dup := st.byID[q.ID]; dup {
			continue
		}
		st.byID[q.ID] = q
		st.order = append(st.order, q.ID)
	}
	c.cur.Store(st)
}

func (c *Catalog) Queue(id string) (acd.Queue, bool) {
	q, ok := c.cur.Load().byID[strings.ToLower(id)]
	return q, ok
}

// IDs lists the queues in display order.
func (c *Catalog) IDs() []string { return slices.Clone(c.cur.Load().order) }

// QueuesFor lists the queues ext is an agent of.
func (c *Catalog) QueuesFor(ext string) []string {
	st := c.cur.Load()
	var out []string
	for _, id := range st.order {
		if slices.Contains(st.byID[id].Agents, ext) {
			out = append(out, id)
		}
	}
	return out
}

// Load reads the queues from the source now.
func (c *Catalog) Load(ctx context.Context) error {
	defs, err := c.src.Queues(ctx)
	if err != nil {
		return err
	}
	c.set(defs)
	if c.onReload != nil {
		c.onReload()
	}
	return nil
}

// Run keeps the catalog current until ctx ends.
func (c *Catalog) Run(ctx context.Context) {
	if c.src == nil {
		return
	}
	version, loaded := "", time.Time{}
	reload := func() {
		var v string
		var err error
		if c.ver != nil {
			v, err = c.ver.Get(ctx, acd.ConfigVersionKey)
		}
		if err != nil && ctx.Err() == nil {
			c.log.Warn("queue config version unreadable", "err", err)
		}
		if err == nil && v == version && !loaded.IsZero() && time.Since(loaded) < catalogRefresh {
			return
		}
		if err := c.Load(ctx); err != nil {
			if ctx.Err() == nil {
				c.log.Warn("queue catalog reload failed", "err", err)
			}
			return
		}
		version, loaded = v, time.Now()
		c.log.Debug("queue catalog loaded", "queues", len(c.IDs()))
	}
	reload()
	t := time.NewTicker(catalogPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			reload()
		}
	}
}

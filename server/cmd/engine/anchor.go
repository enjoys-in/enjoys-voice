package main

import (
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/extension"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// internalAnchor anchors extension-to-extension media on FreeSWITCH when
// ANCHOR_INTERNAL_CALLS is on; nil keeps media directly between devices.
func internalAnchor(cfg config.EngineConfig, sip func() *drachtio.Client, media func() *mrf.MediaServer) extension.Anchor {
	if !cfg.Routing.AnchorInternal {
		return nil
	}
	return &extension.MediaAnchor{SIP: sip, Media: media}
}

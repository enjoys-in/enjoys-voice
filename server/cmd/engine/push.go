package main

import (
	"context"
	"log/slog"
	"os"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/extension"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/push"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

// newPusher wakes mobile apps through FCM, or returns nil when push is off.
// A broken key file disables push rather than stopping the engine.
func newPusher(cfg config.PushConfig, db *gorm.DB, log *slog.Logger) extension.Pusher {
	if !cfg.Enabled {
		return nil
	}
	key, err := os.ReadFile(cfg.CredentialsFile)
	if err != nil {
		log.Error("push disabled: cannot read the FCM service account (FCM_SERVICE_ACCOUNT_FILE)", "err", err)
		return nil
	}
	fcm, err := push.NewFCM(context.Background(), key, store.NewPushTokens(db), log)
	if err != nil {
		log.Error("push disabled", "err", err)
		return nil
	}
	log.Info("push enabled", "always", cfg.Always, "wake_wait", cfg.WakeWait)
	return fcm
}

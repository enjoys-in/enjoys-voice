package store

import (
	"context"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/push"
)

// PushTokens reads the devices the API registered for push.
type PushTokens struct {
	db *gorm.DB
}

func NewPushTokens(db *gorm.DB) *PushTokens { return &PushTokens{db: db} }

func (p *PushTokens) ForExtension(ctx context.Context, ext string) ([]push.Token, error) {
	var rows []struct {
		Token    string
		Platform string
	}
	if err := p.db.WithContext(ctx).Raw(`SELECT token, platform FROM push_tokens WHERE extension = ?`, ext).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]push.Token, len(rows))
	for i, r := range rows {
		out[i] = push.Token{Value: r.Token, Platform: r.Platform}
	}
	return out, nil
}

// Remove drops a token FCM reported as no longer registered.
func (p *PushTokens) Remove(ctx context.Context, token string) error {
	return p.db.WithContext(ctx).Exec(`DELETE FROM push_tokens WHERE token = ?`, token).Error
}

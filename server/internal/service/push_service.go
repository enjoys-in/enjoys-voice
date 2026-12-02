package service

import (
	"context"
	"strings"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

const maxPushTokenLength = 512

type pushTokenService struct {
	repo repository.PushTokenRepository
}

func NewPushTokenService(repo repository.PushTokenRepository) PushTokenService {
	return &pushTokenService{repo: repo}
}

func (s *pushTokenService) Register(ctx context.Context, ext, token, platform string) error {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > maxPushTokenLength {
		return ErrPushTokenInvalid
	}
	switch platform {
	case models.PushAndroid, models.PushIOS, models.PushIOSVoIP:
	default:
		return ErrPushTokenInvalid
	}
	return s.repo.Save(ctx, &models.PushToken{Token: token, Extension: ext, Platform: platform})
}

func (s *pushTokenService) Unregister(ctx context.Context, ext, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrPushTokenInvalid
	}
	return s.repo.Delete(ctx, ext, token)
}

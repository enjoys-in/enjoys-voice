package service

import (
	"context"
	"errors"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/internal/sipsecret"
)

type SipCredentialService interface {
	// Password returns the extension's SIP password, creating one on first use.
	Password(ctx context.Context, ext string) (string, error)
	Rotate(ctx context.Context, ext string) (string, error)
}

type sipCredentialService struct {
	repo repository.SipCredentialRepository
	box  *sipsecret.Box
}

func NewSipCredentialService(repo repository.SipCredentialRepository, box *sipsecret.Box) SipCredentialService {
	return &sipCredentialService{repo: repo, box: box}
}

func (s *sipCredentialService) Password(ctx context.Context, ext string) (string, error) {
	if ext == "" {
		return "", errors.New("sip credential: empty extension")
	}
	if pw, ok, err := s.load(ctx, ext); err != nil || ok {
		return pw, err
	}
	sealed, err := s.box.Seal(sipsecret.Generate())
	if err != nil {
		return "", err
	}
	now := time.Now()
	// A concurrent first request may win the insert; read back whichever was stored.
	if err := s.repo.CreateIfMissing(ctx, &models.SipCredential{Extension: ext, SecretEnc: sealed, CreatedAt: now, UpdatedAt: now}); err != nil {
		return "", err
	}
	pw, _, err := s.load(ctx, ext)
	return pw, err
}

func (s *sipCredentialService) Rotate(ctx context.Context, ext string) (string, error) {
	if ext == "" {
		return "", errors.New("sip credential: empty extension")
	}
	pw := sipsecret.Generate()
	sealed, err := s.box.Seal(pw)
	if err != nil {
		return "", err
	}
	now := time.Now()
	if err := s.repo.Replace(ctx, &models.SipCredential{Extension: ext, SecretEnc: sealed, CreatedAt: now, UpdatedAt: now}); err != nil {
		return "", err
	}
	return pw, nil
}

func (s *sipCredentialService) load(ctx context.Context, ext string) (string, bool, error) {
	c, err := s.repo.Get(ctx, ext)
	if err != nil || c == nil {
		return "", false, err
	}
	pw, err := s.box.Open(c.SecretEnc)
	if err != nil {
		return "", false, err
	}
	return pw, true, nil
}

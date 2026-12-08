package service

import (
	"context"
	"errors"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

var (
	ErrCallNotFound        = errors.New("call not found")
	ErrTranscriptForbidden = errors.New("not a participant of this call")
)

type transcriptService struct {
	transcripts repository.TranscriptRepository
	calls       repository.CallRepository
}

func NewTranscriptService(t repository.TranscriptRepository, c repository.CallRepository) TranscriptService {
	return &transcriptService{transcripts: t, calls: c}
}

func (s *transcriptService) ForCall(ctx context.Context, callID, ext string, isAdmin bool) ([]models.CallTranscript, error) {
	call, err := s.calls.GetByCallID(ctx, callID)
	if err != nil {
		return nil, ErrCallNotFound
	}
	if !isAdmin && !isCallParticipant(call, ext) {
		return nil, ErrTranscriptForbidden
	}
	return s.transcripts.ListByCallID(ctx, callID)
}

func isCallParticipant(call *models.CallRecord, ext string) bool {
	if ext == "" {
		return false
	}
	return call.FromExt == ext || call.ToExt == ext || call.From == ext || call.To == ext
}

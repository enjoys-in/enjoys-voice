package service

import (
	"context"
	"errors"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

type fakeCalls struct {
	repository.CallRepository
	calls map[string]models.CallRecord
}

func (f fakeCalls) GetByCallID(_ context.Context, id string) (*models.CallRecord, error) {
	c, ok := f.calls[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return &c, nil
}

type fakeTranscripts struct{}

func (fakeTranscripts) ListByCallID(_ context.Context, id string) ([]models.CallTranscript, error) {
	return []models.CallTranscript{{CallID: id, Speaker: "caller", Text: "hello"}}, nil
}

func TestTranscriptAccess(t *testing.T) {
	svc := NewTranscriptService(fakeTranscripts{}, fakeCalls{calls: map[string]models.CallRecord{
		"c1": {CallID: "c1", From: "+919000000001", To: "5000", FromExt: "1001"},
	}})
	ctx := context.Background()

	cases := map[string]struct {
		callID, ext string
		admin       bool
		err         error
	}{
		"participant via owner ext": {"c1", "1001", false, nil},
		"participant via raw leg":   {"c1", "5000", false, nil},
		"admin":                     {"c1", "9999", true, nil},
		"stranger":                  {"c1", "1002", false, ErrTranscriptForbidden},
		"unknown call":              {"nope", "1001", true, ErrCallNotFound},
		"empty extension":           {"c1", "", false, ErrTranscriptForbidden},
	}
	for name, tc := range cases {
		lines, err := svc.ForCall(ctx, tc.callID, tc.ext, tc.admin)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.err)
		}
		if tc.err == nil && len(lines) != 1 {
			t.Errorf("%s: lines = %v", name, lines)
		}
	}
}

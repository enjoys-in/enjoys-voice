package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

type fakeSounds struct {
	mu   sync.Mutex
	next uint
	rows map[uint]models.Sound
}

func (f *fakeSounds) Create(_ context.Context, s *models.Sound) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	s.ID = f.next
	f.rows[s.ID] = *s
	return nil
}

func (f *fakeSounds) GetByExtension(context.Context, string) ([]models.Sound, error) { return nil, nil }

func (f *fakeSounds) GetByID(_ context.Context, id uint) (*models.Sound, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return &s, nil
}

func (f *fakeSounds) Delete(_ context.Context, id uint) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, id)
	return nil
}

func (f *fakeSounds) DeleteAll(context.Context, string) error { return nil }

func (f *fakeSounds) CountByPath(_ context.Context, p string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, s := range f.rows {
		if s.Path == p {
			n++
		}
	}
	return n, nil
}

type fakeUsers struct{ repository.UserRepository }

func (fakeUsers) GetByExtension(_ context.Context, ext string) (*models.User, error) {
	return &models.User{ID: 1, Extension: ext}, nil
}

func newSoundFixture(t *testing.T) (*soundService, *fakeSounds, string) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, IvrLibDir), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := &fakeSounds{rows: map[uint]models.Sound{}}
	svc := NewSoundService(repo, fakeUsers{}, &memCache{data: map[string]string{}}, dir).(*soundService)
	return svc, repo, dir
}

func tempUpload(t *testing.T, dir, content string) string {
	f, err := os.CreateTemp(filepath.Join(dir, IvrLibDir), ".upload-*.wav")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(content)
	_ = f.Close()
	return f.Name()
}

func libFiles(t *testing.T, dir string) []string {
	entries, err := os.ReadDir(filepath.Join(dir, IvrLibDir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestUploadIvrDeduplicatesIdenticalAudio(t *testing.T) {
	svc, _, dir := newSoundFixture(t)
	ctx := context.Background()

	a, err := svc.UploadIvr(ctx, "1001", "welcome.mp3", tempUpload(t, dir, "same-audio"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.UploadIvr(ctx, "1002", "hello.wav", tempUpload(t, dir, "same-audio"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := svc.UploadIvr(ctx, "1001", "other.wav", tempUpload(t, dir, "different"))
	if err != nil {
		t.Fatal(err)
	}

	if a.Filename != b.Filename || a.Path != b.Path || a.ID == b.ID {
		t.Fatalf("identical audio should share a file but keep separate rows: %+v %+v", a, b)
	}
	if c.Filename == a.Filename {
		t.Fatal("different audio must not share a file")
	}
	if got := libFiles(t, dir); len(got) != 2 {
		t.Fatalf("library files = %v, want 2 (temp files consumed)", got)
	}
}

func TestDeleteRemovesSharedFileOnlyWithLastReference(t *testing.T) {
	svc, _, dir := newSoundFixture(t)
	ctx := context.Background()

	a, _ := svc.UploadIvr(ctx, "1001", "a.wav", tempUpload(t, dir, "shared"))
	b, _ := svc.UploadIvr(ctx, "1002", "b.wav", tempUpload(t, dir, "shared"))

	if err := svc.Delete(ctx, a.ID, "1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.Path); err != nil {
		t.Fatalf("shared file removed while still referenced: %v", err)
	}
	if err := svc.Delete(ctx, b.ID, "1002"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.Path); !os.IsNotExist(err) {
		t.Fatalf("file should be removed with its last reference, stat err = %v", err)
	}
}

func TestDeleteChecksOwnershipAndRemovesLegacyFiles(t *testing.T) {
	svc, repo, dir := newSoundFixture(t)
	ctx := context.Background()

	legacy := filepath.Join(dir, "1001_ivr_old.wav")
	_ = os.WriteFile(legacy, []byte("x"), 0o644)
	_ = repo.Create(ctx, &models.Sound{Extension: "1001", Type: "ivr", Filename: "1001/old.wav", Path: legacy})

	if err := svc.Delete(ctx, 1, "1002"); !errors.Is(err, errSoundNotFound) {
		t.Fatalf("foreign delete err = %v", err)
	}
	if err := svc.Delete(ctx, 1, "1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("legacy per-upload file should still be removed on delete")
	}
}

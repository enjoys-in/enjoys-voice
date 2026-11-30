package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

var errSoundNotFound = errors.New("sound not found")

// IvrLibDir is the content-addressed IVR prompt library under the IVR sound
// dir: identical audio uploaded by any number of users is stored once.
const IvrLibDir = "lib"

type soundService struct {
	soundRepo repository.SoundRepository
	userRepo  repository.UserRepository
	cache     cache.Cache
	ivrDir    string
	// libMu makes "place file + insert row" and "delete row + remove unreferenced
	// file" atomic with respect to each other, so a shared file is never removed
	// while a concurrent upload starts referencing it.
	libMu sync.Mutex
}

func NewSoundService(sr repository.SoundRepository, ur repository.UserRepository, c cache.Cache, ivrDir string) SoundService {
	return &soundService{soundRepo: sr, userRepo: ur, cache: c, ivrDir: ivrDir}
}

// UploadIvr stores a normalized prompt (a temp file inside the library dir)
// under lib/<sha256>.wav, reusing an existing copy of the same audio, and
// records it for ext. The temp file is always consumed.
func (s *soundService) UploadIvr(ctx context.Context, ext, originalName, normalizedPath string) (*models.Sound, error) {
	sum, err := fileSHA256(normalizedPath)
	if err != nil {
		_ = os.Remove(normalizedPath)
		return nil, err
	}
	name := path.Join(IvrLibDir, sum+".wav")
	dst := filepath.Join(s.ivrDir, filepath.FromSlash(name))

	s.libMu.Lock()
	defer s.libMu.Unlock()

	if _, err := os.Stat(dst); err == nil {
		_ = os.Remove(normalizedPath)
	} else if err := os.Rename(normalizedPath, dst); err != nil {
		_ = os.Remove(normalizedPath)
		return nil, err
	}

	sound, err := s.Upload(ctx, ext, "ivr", name, originalName, dst)
	if err != nil {
		s.removeIfUnreferenced(ctx, dst)
		return nil, err
	}
	return sound, nil
}

func (s *soundService) Upload(ctx context.Context, ext string, soundType string, filename string, originalName string, path string) (*models.Sound, error) {
	user, err := s.userRepo.GetByExtension(ctx, ext)
	if err != nil {
		return nil, err
	}

	sound := &models.Sound{
		UserID:    user.ID,
		Extension: ext,
		Type:      soundType,
		Filename:  filename,
		Original:  originalName,
		Path:      path,
	}

	if err := s.soundRepo.Create(ctx, sound); err != nil {
		return nil, err
	}

	// Invalidate sounds cache
	_ = s.cache.Del(ctx, cache.SoundsKey(ext))
	return sound, nil
}

func (s *soundService) GetByExtension(ctx context.Context, ext string) ([]models.Sound, error) {
	// Try cache
	cached, err := s.cache.Get(ctx, cache.SoundsKey(ext))
	if err == nil && cached != "" {
		var sounds []models.Sound
		if json.Unmarshal([]byte(cached), &sounds) == nil {
			return sounds, nil
		}
	}

	sounds, err := s.soundRepo.GetByExtension(ctx, ext)
	if err != nil {
		return nil, err
	}

	data, _ := json.Marshal(sounds)
	_ = s.cache.Set(ctx, cache.SoundsKey(ext), string(data), cache.DefaultTTL)

	return sounds, nil
}

// Delete removes a sound owned by ext. It verifies ownership (IDOR guard),
// best-effort removes the file from disk, deletes the row, and invalidates the
// per-extension sounds cache. A sound that is missing or owned by another
// extension is reported as not found so callers cannot probe for foreign ids.
func (s *soundService) Delete(ctx context.Context, id uint, ext string) error {
	sound, err := s.soundRepo.GetByID(ctx, id)
	if err != nil || sound.Extension != ext {
		return errSoundNotFound
	}

	s.libMu.Lock()
	defer s.libMu.Unlock()

	if err := s.soundRepo.Delete(ctx, id); err != nil {
		return err
	}
	// Library files are shared; only the last reference removes the file.
	if sound.Path != "" {
		s.removeIfUnreferenced(ctx, sound.Path)
	}
	_ = s.cache.Del(ctx, cache.SoundsKey(ext))
	return nil
}

// removeIfUnreferenced deletes a sound file no row points at any more.
// Best-effort: a lookup error keeps the file. Caller holds libMu.
func (s *soundService) removeIfUnreferenced(ctx context.Context, filePath string) {
	if n, err := s.soundRepo.CountByPath(ctx, filePath); err == nil && n == 0 {
		_ = os.Remove(filePath)
	}
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

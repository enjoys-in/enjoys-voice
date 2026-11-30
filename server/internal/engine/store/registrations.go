package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/sipsecret"
)

const registrationPrefix = "sip:reg:"

type RegistrationSource struct {
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// Registration is stored as JSON under sip:reg:<ext> with the binding's
// expiry as TTL, the format the Node engine's Redis store uses.
type Registration struct {
	Contact string              `json:"contact"`
	Expires int                 `json:"expires"`
	UA      string              `json:"ua,omitempty"`
	Source  *RegistrationSource `json:"source,omitempty"`
}

type Registrations struct {
	cache cache.Cache
}

func NewRegistrations(c cache.Cache) *Registrations { return &Registrations{cache: c} }

func (r *Registrations) Save(ctx context.Context, ext string, reg Registration) error {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(reg); err != nil {
		return err
	}
	return r.cache.Set(ctx, registrationPrefix+ext, strings.TrimSuffix(b.String(), "\n"), time.Duration(reg.Expires)*time.Second)
}

func (r *Registrations) Remove(ctx context.Context, ext string) error {
	return r.cache.Del(ctx, registrationPrefix+ext)
}

func (r *Registrations) Get(ctx context.Context, ext string) (*Registration, error) {
	v, err := r.cache.Get(ctx, registrationPrefix+ext)
	if err != nil || v == "" {
		return nil, err
	}
	var reg Registration
	if err := json.Unmarshal([]byte(v), &reg); err != nil {
		return nil, err
	}
	return &reg, nil
}

// Active reports whether ext has a live registration.
func (r *Registrations) Active(ctx context.Context, ext string) (bool, error) {
	return r.cache.Exists(ctx, registrationPrefix+ext)
}

// SipPasswords reads the per-user SIP passwords the API issues.
type SipPasswords struct {
	db  *gorm.DB
	box *sipsecret.Box
}

func NewSipPasswords(db *gorm.DB, box *sipsecret.Box) *SipPasswords {
	return &SipPasswords{db: db, box: box}
}

func (s *SipPasswords) Password(ctx context.Context, ext string) (string, error) {
	var sealed string
	err := s.db.WithContext(ctx).Raw(`SELECT secret_enc FROM sip_credentials WHERE extension = ?`, ext).Scan(&sealed).Error
	if err != nil || sealed == "" {
		return "", err
	}
	return s.box.Open(sealed)
}

type UserDirectory struct {
	db *gorm.DB
}

func NewUserDirectory(db *gorm.DB) *UserDirectory { return &UserDirectory{db: db} }

func (u *UserDirectory) Exists(ctx context.Context, ext string) (bool, error) {
	var n int64
	err := u.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM users WHERE extension = ?`, ext).Scan(&n).Error
	return n > 0, err
}

// Name is the display name of the user on ext, "" when there is none.
func (u *UserDirectory) Name(ctx context.Context, ext string) (string, error) {
	var name string
	err := u.db.WithContext(ctx).Raw(`SELECT name FROM users WHERE extension = ? LIMIT 1`, ext).Scan(&name).Error
	return name, err
}

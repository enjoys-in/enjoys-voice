// Package sipauth authenticates SIP requests with digest credentials and
// guards the engine against abusive sources.
package sipauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"github.com/icholy/digest"

	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const NonceTTL = 5 * time.Minute

var (
	ErrNoCredentials  = errors.New("no credentials")
	ErrBadCredentials = errors.New("invalid credentials")
	ErrStaleNonce     = errors.New("stale nonce")
)

type Passwords interface {
	Password(ctx context.Context, ext string) (string, error)
}

// Auth verifies RFC 3261 §22 / RFC 7616 digest credentials (MD5, qop=auth:
// what SIP.js and the mobile client support) against users' SIP passwords.
// Nonces are stateless, a timestamp signed with HMAC, so any engine instance
// sharing the key verifies a nonce another one issued.
type Auth struct {
	realm     string
	key       []byte
	ttl       time.Duration
	now       func() time.Time
	passwords Passwords
}

func New(realm string, key []byte, passwords Passwords) *Auth {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("enjoys-voice/sip-nonce"))
	return &Auth{realm: realm, key: mac.Sum(nil), ttl: NonceTTL, now: time.Now, passwords: passwords}
}

// Verify checks the Authorization header of a request from user.
func (a *Auth) Verify(ctx context.Context, method, user, header string) error {
	if strings.TrimSpace(header) == "" {
		return ErrNoCredentials
	}
	c, err := digest.ParseCredentials(header)
	if err != nil || c.Username != user || c.Realm != a.realm {
		return ErrBadCredentials
	}
	if alg := strings.ToUpper(c.Algorithm); alg != "" && alg != "MD5" {
		return ErrBadCredentials
	}
	if err := a.checkNonce(c.Nonce); err != nil {
		return err
	}
	pw, err := a.passwords.Password(ctx, user)
	if err != nil || pw == "" {
		return ErrBadCredentials
	}
	chal := &digest.Challenge{Realm: a.realm, Nonce: c.Nonce, Algorithm: c.Algorithm}
	if c.QOP != "" {
		chal.QOP = []string{c.QOP}
	}
	want, err := digest.Digest(chal, digest.Options{
		Method:   method,
		URI:      c.URI,
		Username: user,
		Password: pw,
		Cnonce:   c.Cnonce,
		Count:    c.Nc,
	})
	if err != nil || subtle.ConstantTimeCompare([]byte(want.Response), []byte(c.Response)) != 1 {
		return ErrBadCredentials
	}
	return nil
}

// Reject is the response to a request that failed Verify: a 401 challenge
// (marked stale for an expired nonce) or 403 for wrong credentials.
func (a *Auth) Reject(err error) (int, drachtio.Headers) {
	switch {
	case errors.Is(err, ErrNoCredentials):
		return 401, drachtio.Headers{"WWW-Authenticate": a.challenge(false)}
	case errors.Is(err, ErrStaleNonce):
		return 401, drachtio.Headers{"WWW-Authenticate": a.challenge(true)}
	default:
		return 403, nil
	}
}

func (a *Auth) challenge(stale bool) string {
	return (&digest.Challenge{
		Realm:     a.realm,
		Nonce:     a.nonce(a.now()),
		Algorithm: "MD5",
		QOP:       []string{"auth"},
		Stale:     stale,
	}).String()
}

func (a *Auth) nonce(t time.Time) string {
	b := make([]byte, 8, 24)
	binary.BigEndian.PutUint64(b, uint64(t.Unix()))
	return base64.RawURLEncoding.EncodeToString(append(b, a.sign(b)...))
}

func (a *Auth) checkNonce(n string) error {
	raw, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil || len(raw) != 24 || !hmac.Equal(raw[8:], a.sign(raw[:8])) {
		return ErrBadCredentials
	}
	issued := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0)
	if age := a.now().Sub(issued); age < -time.Minute || age > a.ttl {
		return ErrStaleNonce
	}
	return nil
}

func (a *Auth) sign(ts []byte) []byte {
	mac := hmac.New(sha256.New, a.key)
	mac.Write(ts)
	mac.Write([]byte(a.realm))
	return mac.Sum(nil)[:16]
}

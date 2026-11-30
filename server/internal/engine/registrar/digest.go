package registrar

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"github.com/icholy/digest"
)

var (
	errNoCredentials  = errors.New("no credentials")
	errBadCredentials = errors.New("invalid credentials")
	errStaleNonce     = errors.New("stale nonce")
)

// digestAuth issues and checks RFC 3261 §22 / RFC 7616 digest challenges
// (MD5, qop=auth: what SIP.js and the mobile client support). Nonces are
// stateless: a timestamp signed with HMAC, so any engine instance sharing the
// key can verify one another issued.
type digestAuth struct {
	realm string
	key   []byte
	ttl   time.Duration
	now   func() time.Time
}

func newDigestAuth(realm string, key []byte, ttl time.Duration) *digestAuth {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("enjoys-voice/sip-nonce"))
	return &digestAuth{realm: realm, key: mac.Sum(nil), ttl: ttl, now: time.Now}
}

func (d *digestAuth) challenge(stale bool) string {
	return (&digest.Challenge{
		Realm:     d.realm,
		Nonce:     d.nonce(d.now()),
		Algorithm: "MD5",
		QOP:       []string{"auth"},
		Stale:     stale,
	}).String()
}

// verify checks an Authorization header for user against password and
// returns the authenticated username.
func (d *digestAuth) verify(header, method, user string, password func(string) (string, error)) error {
	if strings.TrimSpace(header) == "" {
		return errNoCredentials
	}
	c, err := digest.ParseCredentials(header)
	if err != nil || c.Username != user || c.Realm != d.realm {
		return errBadCredentials
	}
	if a := strings.ToUpper(c.Algorithm); a != "" && a != "MD5" {
		return errBadCredentials
	}
	if err := d.checkNonce(c.Nonce); err != nil {
		return err
	}
	pw, err := password(user)
	if err != nil || pw == "" {
		return errBadCredentials
	}
	chal := &digest.Challenge{Realm: d.realm, Nonce: c.Nonce, Algorithm: c.Algorithm}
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
		return errBadCredentials
	}
	return nil
}

func (d *digestAuth) nonce(t time.Time) string {
	b := make([]byte, 8, 24)
	binary.BigEndian.PutUint64(b, uint64(t.Unix()))
	return base64.RawURLEncoding.EncodeToString(append(b, d.sign(b)...))
}

func (d *digestAuth) checkNonce(n string) error {
	raw, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil || len(raw) != 24 || !hmac.Equal(raw[8:], d.sign(raw[:8])) {
		return errBadCredentials
	}
	issued := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0)
	if age := d.now().Sub(issued); age < -time.Minute || age > d.ttl {
		return errStaleNonce
	}
	return nil
}

func (d *digestAuth) sign(ts []byte) []byte {
	mac := hmac.New(sha256.New, d.key)
	mac.Write(ts)
	mac.Write([]byte(d.realm))
	return mac.Sum(nil)[:16]
}

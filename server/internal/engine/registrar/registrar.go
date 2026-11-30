// Package registrar handles SIP REGISTER (RFC 3261 §10) with digest
// authentication, storing bindings where the Node engine reads them.
package registrar

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/sipauth"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

const (
	minExpires     = 60
	maxExpires     = 3600
	defaultExpires = 3600
)

type Users interface {
	Exists(ctx context.Context, ext string) (bool, error)
}

type Bindings interface {
	Save(ctx context.Context, ext string, r store.Registration) error
	Remove(ctx context.Context, ext string) error
}

type Registrar struct {
	users    Users
	bindings Bindings
	auth     *sipauth.Auth
	guard    *sipauth.Guard
	presence func(ext string)
	log      *slog.Logger
}

// New creates a registrar. A nil auth accepts REGISTER without credentials.
func New(users Users, bindings Bindings, auth *sipauth.Auth, guard *sipauth.Guard, log *slog.Logger) *Registrar {
	return &Registrar{users: users, bindings: bindings, auth: auth, guard: guard, log: log.With("component", "registrar")}
}

// OnPresence calls fn after ext registers, refreshes or unregisters.
func (r *Registrar) OnPresence(fn func(ext string)) { r.presence = fn }

func (r *Registrar) presenceChanged(ext string) {
	if r.presence != nil {
		r.presence(ext)
	}
}

// request is the part of a REGISTER the registrar decides on.
type request struct {
	IP            string
	Port          int
	Protocol      string
	User          string
	Contact       string
	Expires       int
	Authorization string
	UserAgent     string
}

type reply struct {
	Status  int
	Headers drachtio.Headers
}

func (r *Registrar) Handle(ctx context.Context, req *drachtio.Request, res *drachtio.Response) {
	in := request{
		IP:            req.Meta.Address,
		Port:          req.Meta.Port,
		Protocol:      req.Meta.Protocol,
		User:          aorUser(req.Header("To")),
		Contact:       req.Header("Contact"),
		Expires:       requestedExpires(req.Header("Expires"), req.Header("Contact")),
		Authorization: req.Header("Authorization"),
		UserAgent:     req.Header("User-Agent"),
	}
	out := r.process(ctx, in)
	_ = res.Send(out.Status, "", &drachtio.SendOptions{Headers: out.Headers})
}

func (r *Registrar) process(ctx context.Context, in request) reply {
	if r.guard.Banned(in.IP) {
		return reply{Status: 403}
	}
	if !r.guard.Allow(in.IP) {
		r.guard.Offense(in.IP, "register_flood")
		return reply{Status: 429}
	}
	if in.User == "" {
		return reply{Status: 400}
	}

	if r.auth != nil {
		if err := r.auth.Verify(ctx, "REGISTER", in.User, in.Authorization); err != nil {
			if errors.Is(err, sipauth.ErrBadCredentials) {
				r.guard.Offense(in.IP, "register_auth")
				r.log.Warn("register rejected: bad credentials", "user", in.User, "ip", in.IP)
			}
			status, headers := r.auth.Reject(err)
			return reply{Status: status, Headers: headers}
		}
	}

	exists, err := r.users.Exists(ctx, in.User)
	if err != nil {
		r.log.Error("register user lookup failed", "user", in.User, "err", err)
		return reply{Status: 500}
	}
	if !exists {
		r.guard.Offense(in.IP, "unknown_register")
		return reply{Status: 403}
	}

	if in.Expires == 0 || strings.TrimSpace(in.Contact) == "*" {
		if err := r.bindings.Remove(ctx, in.User); err != nil {
			r.log.Error("unregister failed", "user", in.User, "err", err)
			return reply{Status: 500}
		}
		r.log.Info("unregistered", "user", in.User, "ip", in.IP)
		r.presenceChanged(in.User)
		return reply{Status: 200, Headers: drachtio.Headers{"Expires": "0"}}
	}
	if in.Expires < minExpires {
		return reply{Status: 423, Headers: drachtio.Headers{"Min-Expires": strconv.Itoa(minExpires)}}
	}
	if in.Contact == "" {
		return reply{Status: 400}
	}

	expires := min(in.Expires, maxExpires)
	err = r.bindings.Save(ctx, in.User, store.Registration{
		Contact: in.Contact,
		Expires: expires,
		UA:      in.UserAgent,
		Source:  &store.RegistrationSource{Address: in.IP, Port: in.Port, Protocol: in.Protocol},
	})
	if err != nil {
		r.log.Error("register store failed", "user", in.User, "err", err)
		return reply{Status: 500}
	}
	r.guard.Success(in.IP)
	r.log.Info("registered", "user", in.User, "ip", in.IP, "expires", expires)
	r.presenceChanged(in.User)
	return reply{Status: 200, Headers: drachtio.Headers{"Contact": in.Contact, "Expires": strconv.Itoa(expires)}}
}

// aorUser is the user part of the To header: the address-of-record being
// registered (RFC 3261 §10.2).
func aorUser(to string) string {
	_, rest, ok := strings.Cut(to, "sip:")
	if !ok {
		_, rest, ok = strings.Cut(to, "sips:")
	}
	if !ok {
		return ""
	}
	user, _, ok := strings.Cut(rest, "@")
	if !ok {
		return ""
	}
	user, _, _ = strings.Cut(user, ";")
	return user
}

// requestedExpires reads the Expires header, else a Contact expires
// parameter, else the default (RFC 3261 §10.2.1.1).
func requestedExpires(header, contact string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(header)); err == nil && n >= 0 {
		return n
	}
	lower := strings.ToLower(contact)
	if i := strings.Index(lower, ";expires="); i >= 0 {
		v := lower[i+len(";expires="):]
		if j := strings.IndexAny(v, ";,> "); j >= 0 {
			v = v[:j]
		}
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return defaultExpires
}

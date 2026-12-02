package dispatch

import (
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// WidgetHeader carries the click-to-call widget's capability token.
const WidgetHeader = "X-Widget-Token"

const widgetLeeway = 5 * time.Second

// WidgetClaims are the claims of a widget token minted by the API: the one
// destination the call may reach and the caller ID it presents.
type WidgetClaims struct {
	Type        string `json:"type"`
	KeyID       int64  `json:"keyId"`
	Owner       string `json:"owner"`
	Destination string `json:"destination"`
	CallerID    string `json:"callerId"`
	// RouteType is trunk (the default), ivr or extension.
	RouteType string `json:"routeType"`
	jwt.RegisteredClaims
}

func (c *WidgetClaims) route() string {
	if c.RouteType == "" {
		return "trunk"
	}
	return c.RouteType
}

// Allows reports whether the token's destination is the number dialled, by
// digits, letting one side carry a country code the other lacks.
func (c *WidgetClaims) Allows(numbers ...string) bool {
	want := digitsOf(c.Destination)
	for _, n := range numbers {
		if sameNumber(want, digitsOf(n)) {
			return true
		}
	}
	return false
}

// WidgetVerifier checks widget tokens signed with the shared JWT secret.
type WidgetVerifier struct {
	secret []byte
	parser *jwt.Parser
}

func NewWidgetVerifier(secret, issuer string) *WidgetVerifier {
	opts := []jwt.ParserOption{jwt.WithValidMethods([]string{"HS256"}), jwt.WithLeeway(widgetLeeway), jwt.WithExpirationRequired()}
	if issuer != "" {
		opts = append(opts, jwt.WithIssuer(issuer))
	}
	return &WidgetVerifier{secret: []byte(secret), parser: jwt.NewParser(opts...)}
}

// Verify returns the claims of a valid widget token, or nil.
func (v *WidgetVerifier) Verify(token string) *WidgetClaims {
	token = strings.TrimSpace(token)
	if v == nil || token == "" {
		return nil
	}
	var c WidgetClaims
	if _, err := v.parser.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return v.secret, nil }); err != nil {
		return nil
	}
	if c.Type != "widget" || c.Destination == "" {
		return nil
	}
	return &c
}

func digitsOf(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func sameNumber(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	return len(short) >= 7 && strings.HasSuffix(long, short)
}

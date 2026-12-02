package service

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

// WidgetTokenTTL is how long a widget capability token lives.
const WidgetTokenTTL = 120 * time.Second

const (
	widgetCapPrefix = "widget:cap:"
	widgetCapTTL    = 48 * time.Hour
	widgetDay       = "2006-01-02"
)

var phoneNumber = regexp.MustCompile(`^\+?\d{6,15}$`)

// WidgetError is a refusal with the HTTP status it maps to.
type WidgetError struct {
	Status  int
	Message string
}

func (e *WidgetError) Error() string { return e.Message }

var (
	errWidgetOff      = &WidgetError{http.StatusServiceUnavailable, "Widget not available"}
	errKeyRequired    = &WidgetError{http.StatusBadRequest, "publicKey is required"}
	errSecretRequired = &WidgetError{http.StatusBadRequest, "publicKey and a Bearer secret are required"}
	errKeyUnknown     = &WidgetError{http.StatusNotFound, "Unknown API key"}
	errKeyInactive    = &WidgetError{http.StatusForbidden, "API key is disabled"}
	errOrigin         = &WidgetError{http.StatusForbidden, "Origin not allowed for this API key"}
	errClientIP       = &WidgetError{http.StatusForbidden, "Client IP not allowed for this API key"}
	errDailyCap       = &WidgetError{http.StatusTooManyRequests, "Daily call cap reached"}
	errBadSecret      = &WidgetError{http.StatusUnauthorized, "Invalid API secret"}
	errEngineDown     = &WidgetError{http.StatusServiceUnavailable, "Call engine not available"}
)

// WidgetConnect tells the widget where and how to reach SIP over WebSocket.
type WidgetConnect struct {
	SipWsURL   string      `json:"sipWsUrl"`
	Domain     string      `json:"domain"`
	IceServers []IceServer `json:"iceServers"`
}

type WidgetConfig struct {
	Destination string `json:"destination"`
	Label       string `json:"label"`
	CallerID    string `json:"callerId"`
	WidgetConnect
}

type WidgetSession struct {
	Token       string `json:"token"`
	ExpiresIn   int    `json:"expiresIn"`
	Destination string `json:"destination"`
	CallerID    string `json:"callerId"`
	WidgetConnect
}

type WidgetCallback struct {
	CallID         string `json:"callId"`
	Status         string `json:"status"`
	Destination    string `json:"destination"`
	CustomerNumber string `json:"customerNumber"`
	CallerID       string `json:"callerId"`
}

// widgetClaims match what the engine's widget verifier accepts.
type widgetClaims struct {
	Type        string `json:"type"`
	KeyID       int64  `json:"keyId"`
	Owner       string `json:"owner"`
	Destination string `json:"destination"`
	CallerID    string `json:"callerId"`
	RouteType   string `json:"routeType"`
	jwt.RegisteredClaims
}

type widgetService struct {
	keys   repository.APIKeyRepository
	cache  cache.Cache
	cfg    *config.Config
	ice    []IceServer
	client *http.Client
	now    func() time.Time
}

func NewWidgetService(keys repository.APIKeyRepository, c cache.Cache, cfg *config.Config) WidgetService {
	return &widgetService{
		keys:   keys,
		cache:  c,
		cfg:    cfg,
		ice:    parseIceServers(cfg.Widget.IceServers),
		client: &http.Client{Timeout: 5 * time.Second},
		now:    time.Now,
	}
}

func (s *widgetService) Config(ctx context.Context, publicKey, origin, ip string) (*WidgetConfig, error) {
	k, err := s.validate(ctx, publicKey, origin, ip)
	if err != nil {
		return nil, err
	}
	if s.capReached(ctx, k) {
		return nil, errDailyCap
	}
	return &WidgetConfig{Destination: k.DestinationNumber, Label: k.Label, CallerID: k.CallerID, WidgetConnect: s.connect()}, nil
}

func (s *widgetService) Session(ctx context.Context, publicKey, origin, ip string) (*WidgetSession, error) {
	k, err := s.validate(ctx, publicKey, origin, ip)
	if err != nil {
		return nil, err
	}
	return s.session(ctx, k)
}

func (s *widgetService) Token(ctx context.Context, publicKey, secret string) (*WidgetSession, error) {
	k, err := s.verifySecret(ctx, publicKey, secret)
	if err != nil {
		return nil, err
	}
	return s.session(ctx, k)
}

// Callback asks the call engine to dial the key's destination and the
// customer's number and bridge them.
func (s *widgetService) Callback(ctx context.Context, publicKey, secret, customerNumber string) (*WidgetCallback, error) {
	k, err := s.verifySecret(ctx, publicKey, secret)
	if err != nil {
		return nil, err
	}
	if customerNumber == "" {
		return nil, &WidgetError{http.StatusBadRequest, "customerNumber is required"}
	}
	if widgetRoute(k) != models.RouteTypeTrunk {
		return nil, &WidgetError{http.StatusBadRequest, "Callback bridge requires a trunk-routed key"}
	}
	customer := cleanNumber(customerNumber)
	if !phoneNumber.MatchString(customer) {
		return nil, &WidgetError{http.StatusBadRequest, "Invalid customerNumber"}
	}
	if s.cfg.EngineURL == "" {
		return nil, errEngineDown
	}
	if err := s.reserve(ctx, k); err != nil {
		return nil, err
	}
	callID, err := s.placeCallback(ctx, k, customer)
	if err != nil {
		s.release(ctx, k)
		return nil, err
	}
	s.touch(ctx, k)
	return &WidgetCallback{CallID: callID, Status: "originating", Destination: k.DestinationNumber, CustomerNumber: customer, CallerID: k.CallerID}, nil
}

func (s *widgetService) session(ctx context.Context, k *models.APIKey) (*WidgetSession, error) {
	if err := s.reserve(ctx, k); err != nil {
		return nil, err
	}
	token, err := s.mint(k)
	if err != nil {
		s.release(ctx, k)
		return nil, err
	}
	s.touch(ctx, k)
	return &WidgetSession{
		Token:         token,
		ExpiresIn:     int(WidgetTokenTTL.Seconds()),
		Destination:   k.DestinationNumber,
		CallerID:      k.CallerID,
		WidgetConnect: s.connect(),
	}, nil
}

// validate checks a publishable key against its Origin and IP allow-lists. A
// key in dev mode skips both for loopback callers.
func (s *widgetService) validate(ctx context.Context, publicKey, origin, ip string) (*models.APIKey, error) {
	if !s.cfg.Widget.Enabled {
		return nil, errWidgetOff
	}
	if publicKey == "" {
		return nil, errKeyRequired
	}
	k, err := s.lookup(ctx, publicKey)
	if err != nil {
		return nil, err
	}
	if k.DevMode && isLocalRequest(origin, ip) {
		return k, nil
	}
	if !originAllowed(splitCSVList(k.AllowedOrigins), origin) {
		return nil, errOrigin
	}
	if !ipAllowed(splitCSVList(k.AllowedIPs), ip) {
		return nil, errClientIP
	}
	return k, nil
}

// verifySecret authenticates a server-to-server caller by the key's secret.
func (s *widgetService) verifySecret(ctx context.Context, publicKey, secret string) (*models.APIKey, error) {
	if !s.cfg.Widget.Enabled {
		return nil, errWidgetOff
	}
	if publicKey == "" || secret == "" {
		return nil, errSecretRequired
	}
	k, err := s.lookup(ctx, publicKey)
	if err != nil {
		return nil, err
	}
	if k.SecretHash == "" || subtle.ConstantTimeCompare([]byte(sha256Hex(secret)), []byte(strings.ToLower(k.SecretHash))) != 1 {
		return nil, errBadSecret
	}
	return k, nil
}

func (s *widgetService) lookup(ctx context.Context, publicKey string) (*models.APIKey, error) {
	k, err := s.keys.GetByPublicKey(ctx, publicKey)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errKeyUnknown
	}
	if err != nil {
		return nil, err
	}
	if !k.Active {
		return nil, errKeyInactive
	}
	return k, nil
}

func (s *widgetService) capKey(k *models.APIKey) string {
	return widgetCapPrefix + strconv.FormatUint(uint64(k.ID), 10) + ":" + s.now().UTC().Format(widgetDay)
}

func (s *widgetService) capReached(ctx context.Context, k *models.APIKey) bool {
	if k.DailyCap <= 0 {
		return false
	}
	v, err := s.cache.Get(ctx, s.capKey(k))
	if err != nil {
		return false
	}
	n, _ := strconv.Atoi(v)
	return n >= k.DailyCap
}

// reserve counts a call against the key's UTC-day cap, shared by every API
// instance, refusing it once the cap is used up.
func (s *widgetService) reserve(ctx context.Context, k *models.APIKey) error {
	if k.DailyCap <= 0 {
		return nil
	}
	n, err := s.cache.IncrBy(ctx, s.capKey(k), 1, widgetCapTTL)
	if err != nil {
		return err
	}
	if n > int64(k.DailyCap) {
		return errDailyCap
	}
	return nil
}

func (s *widgetService) release(ctx context.Context, k *models.APIKey) {
	if k.DailyCap > 0 {
		_, _ = s.cache.IncrBy(context.WithoutCancel(ctx), s.capKey(k), -1, widgetCapTTL)
	}
}

func (s *widgetService) touch(ctx context.Context, k *models.APIKey) {
	_ = s.keys.TouchLastUsed(context.WithoutCancel(ctx), k.ID, s.now())
}

func (s *widgetService) mint(k *models.APIKey) (string, error) {
	now := s.now()
	c := widgetClaims{
		Type:        "widget",
		KeyID:       int64(k.ID),
		Owner:       k.OwnerExtension,
		Destination: k.DestinationNumber,
		CallerID:    k.CallerID,
		RouteType:   widgetRoute(k),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.cfg.JWTIssuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(WidgetTokenTTL)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(s.cfg.JWTSecret))
}

func (s *widgetService) connect() WidgetConnect {
	return WidgetConnect{
		SipWsURL:   s.cfg.Sip.SipWsURL(),
		Domain:     s.cfg.Sip.Domain,
		IceServers: iceServers(s.ice, s.cfg.Widget.TurnSecret, s.cfg.Widget.TurnTTL, s.now()),
	}
}

// placeCallback hands the callback to the engine, which dials both legs.
func (s *widgetService) placeCallback(ctx context.Context, k *models.APIKey, customer string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"destination":    k.DestinationNumber,
		"customerNumber": customer,
		"callerId":       k.CallerID,
		"owner":          k.OwnerExtension,
		"keyId":          k.ID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.EngineURL+"/internal/callback", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(middleware.InternalKeyHeader, s.cfg.InternalAPIKey)
	res, err := s.client.Do(req)
	if err != nil {
		return "", errEngineDown
	}
	defer res.Body.Close()
	var out struct {
		CallID string `json:"callId"`
		Error  string `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode == http.StatusAccepted && out.CallID != "" {
		return out.CallID, nil
	}
	msg := out.Error
	if msg == "" {
		msg = "Callback could not be placed"
	}
	status := http.StatusServiceUnavailable
	if res.StatusCode == http.StatusBadRequest {
		status = http.StatusBadRequest
	}
	return "", &WidgetError{status, msg}
}

func cleanNumber(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '+' || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s)
}

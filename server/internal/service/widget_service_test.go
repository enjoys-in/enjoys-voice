package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
)

type fakeKeys struct {
	repository.APIKeyRepository
	byPublic map[string]*models.APIKey
	touched  int
}

func (f *fakeKeys) GetByPublicKey(_ context.Context, pk string) (*models.APIKey, error) {
	if k, ok := f.byPublic[pk]; ok {
		cp := *k
		return &cp, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeKeys) TouchLastUsed(context.Context, uint, time.Time) error {
	f.touched++
	return nil
}

const testSecret = "sk_live_secret"

func newWidget(t *testing.T, engineURL string, keys ...*models.APIKey) (*widgetService, *fakeKeys) {
	t.Helper()
	repo := &fakeKeys{byPublic: map[string]*models.APIKey{}}
	for _, k := range keys {
		repo.byPublic[k.PublicKey] = k
	}
	cfg := &config.Config{
		JWTSecret:      "jwt-secret",
		JWTIssuer:      "enjoys-voice",
		EngineURL:      engineURL,
		InternalAPIKey: "internal",
		Sip:            config.SipConfig{Domain: "voice.test", PublicIP: "203.0.113.1", SipWsPort: "5065"},
		Widget:         config.WidgetConfig{Enabled: true},
	}
	return NewWidgetService(repo, &memCache{data: map[string]string{}}, cfg).(*widgetService), repo
}

func trunkKey() *models.APIKey {
	return &models.APIKey{
		ID: 7, OwnerExtension: "1001", Label: "Sales", PublicKey: "pk_live_a", SecretHash: sha256Hex(testSecret),
		AllowedOrigins: "https://acme.com", AllowedIPs: "198.51.100.0/24",
		DestinationNumber: "+15551234567", CallerID: "+15550000000", RouteType: "trunk", Active: true,
	}
}

func status(err error) int {
	var we *WidgetError
	if errors.As(err, &we) {
		return we.Status
	}
	return 0
}

func TestWidgetPolicy(t *testing.T) {
	if !originAllowed([]string{"https://Acme.com/"}, "https://acme.com") || originAllowed(nil, "https://acme.com") || originAllowed([]string{"https://acme.com"}, "") {
		t.Fatal("origin")
	}
	if originAllowed([]string{"https://acme.com"}, "https://acme.com:8443") {
		t.Fatal("a different port is a different origin")
	}
	cases := []struct {
		allowed []string
		ip      string
		want    bool
	}{
		{nil, "1.2.3.4", true},
		{[]string{"198.51.100.0/24"}, "198.51.100.9", true},
		{[]string{"198.51.100.0/24"}, "::ffff:198.51.100.9", true},
		{[]string{"198.51.100.0/24"}, "198.51.101.9", false},
		{[]string{"203.0.113.4"}, "203.0.113.4", true},
		{[]string{"2001:db8::/32"}, "2001:db8::1", true},
		{[]string{"203.0.113.4"}, "", false},
	}
	for _, c := range cases {
		if got := ipAllowed(c.allowed, c.ip); got != c.want {
			t.Errorf("ipAllowed(%v, %q) = %v", c.allowed, c.ip, got)
		}
	}
	if !isLocalRequest("", "127.0.0.5") || !isLocalRequest("", "::1") || !isLocalRequest("http://localhost:5173", "203.0.113.9") {
		t.Fatal("loopback must count as local")
	}
	if isLocalRequest("https://localhost.evil.com", "203.0.113.9") || isLocalRequest("", "10.0.0.1") {
		t.Fatal("remote must not count as local")
	}
}

func TestWidgetValidate(t *testing.T) {
	inactive := trunkKey()
	inactive.PublicKey, inactive.Active = "pk_off", false
	dev := trunkKey()
	dev.PublicKey, dev.DevMode = "pk_dev", true
	s, _ := newWidget(t, "", trunkKey(), inactive, dev)
	ctx := context.Background()

	for _, c := range []struct {
		key, origin, ip string
		want            int
	}{
		{"", "https://acme.com", "198.51.100.2", http.StatusBadRequest},
		{"pk_none", "https://acme.com", "198.51.100.2", http.StatusNotFound},
		{"pk_off", "https://acme.com", "198.51.100.2", http.StatusForbidden},
		{"pk_live_a", "https://evil.com", "198.51.100.2", http.StatusForbidden},
		{"pk_live_a", "https://acme.com", "192.0.2.1", http.StatusForbidden},
		{"pk_dev", "https://evil.com", "192.0.2.1", http.StatusForbidden},
		{"pk_dev", "http://localhost:3000", "127.0.0.1", 0},
		{"pk_live_a", "https://acme.com", "198.51.100.2", 0},
	} {
		_, err := s.Config(ctx, c.key, c.origin, c.ip)
		if status(err) != c.want || (c.want == 0 && err != nil) {
			t.Errorf("%s %s %s: %v", c.key, c.origin, c.ip, err)
		}
	}

	s.cfg.Widget.Enabled = false
	if _, err := s.Config(ctx, "pk_live_a", "https://acme.com", "198.51.100.2"); status(err) != http.StatusServiceUnavailable {
		t.Fatalf("disabled widget: %v", err)
	}
}

func TestWidgetSessionTokenAndCap(t *testing.T) {
	k := trunkKey()
	k.DailyCap = 2
	s, repo := newWidget(t, "", k)
	ctx := context.Background()

	sess, err := s.Session(ctx, "pk_live_a", "https://acme.com", "198.51.100.2")
	if err != nil {
		t.Fatal(err)
	}
	claims := dispatch.NewWidgetVerifier("jwt-secret", "enjoys-voice").Verify(sess.Token)
	if claims == nil || claims.Type != "widget" || claims.KeyID != 7 || claims.Owner != "1001" || claims.Destination != "+15551234567" || claims.CallerID != "+15550000000" || claims.RouteType != "trunk" {
		t.Fatalf("the engine must accept the token: %+v", claims)
	}
	if sess.ExpiresIn != 120 || sess.SipWsURL != "ws://203.0.113.1:5065" || sess.Domain != "voice.test" || len(sess.IceServers) == 0 {
		t.Fatalf("session %+v", sess)
	}

	if _, err := s.Token(ctx, "pk_live_a", testSecret); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, "pk_live_a", "https://acme.com", "198.51.100.2"); status(err) != http.StatusTooManyRequests {
		t.Fatalf("third call over a cap of 2: %v", err)
	}
	if _, err := s.Config(ctx, "pk_live_a", "https://acme.com", "198.51.100.2"); status(err) != http.StatusTooManyRequests {
		t.Fatalf("config once the cap is used: %v", err)
	}
	if repo.touched != 2 {
		t.Fatalf("last used stamped %d times", repo.touched)
	}

	s.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
	if _, err := s.Session(ctx, "pk_live_a", "https://acme.com", "198.51.100.2"); err != nil {
		t.Fatalf("the cap resets each UTC day: %v", err)
	}
}

func TestWidgetSecret(t *testing.T) {
	s, _ := newWidget(t, "", trunkKey())
	ctx := context.Background()
	if _, err := s.Token(ctx, "pk_live_a", ""); status(err) != http.StatusBadRequest {
		t.Fatalf("missing secret: %v", err)
	}
	if _, err := s.Token(ctx, "pk_live_a", "sk_live_wrong"); status(err) != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %v", err)
	}
}

func TestWidgetCallback(t *testing.T) {
	var got map[string]any
	reply := http.StatusAccepted
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/callback" || r.Header.Get("X-Internal-Key") != "internal" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(reply)
		if reply == http.StatusAccepted {
			_, _ = w.Write([]byte(`{"callId":"cb-1","status":"originating"}`))
			return
		}
		_, _ = w.Write([]byte(`{"error":"destination and customerNumber must be phone numbers"}`))
	}))
	defer engine.Close()

	k := trunkKey()
	k.DailyCap = 1
	ivrKey := trunkKey()
	ivrKey.PublicKey, ivrKey.RouteType = "pk_ivr", "ivr"
	s, _ := newWidget(t, engine.URL, k, ivrKey)
	ctx := context.Background()

	if _, err := s.Callback(ctx, "pk_ivr", testSecret, "+15557654321"); status(err) != http.StatusBadRequest {
		t.Fatalf("ivr key: %v", err)
	}
	if _, err := s.Callback(ctx, "pk_live_a", testSecret, "12"); status(err) != http.StatusBadRequest {
		t.Fatalf("short number: %v", err)
	}

	reply = http.StatusBadRequest
	if _, err := s.Callback(ctx, "pk_live_a", testSecret, "+1 (555) 765-4321"); status(err) != http.StatusBadRequest {
		t.Fatalf("engine refusal: %v", err)
	}

	reply = http.StatusAccepted
	out, err := s.Callback(ctx, "pk_live_a", testSecret, "+1 (555) 765-4321")
	if err != nil {
		t.Fatalf("a refused callback must not use up the cap: %v", err)
	}
	if out.CallID != "cb-1" || out.Status != "originating" || out.CustomerNumber != "+15557654321" {
		t.Fatalf("result %+v", out)
	}
	if got["destination"] != "+15551234567" || got["customerNumber"] != "+15557654321" || got["callerId"] != "+15550000000" || got["owner"] != "1001" || got["keyId"] != float64(7) {
		t.Fatalf("engine got %v", got)
	}
	if _, err := s.Callback(ctx, "pk_live_a", testSecret, "+15557654321"); status(err) != http.StatusTooManyRequests {
		t.Fatalf("cap: %v", err)
	}

	engine.Close()
	s2, _ := newWidget(t, engine.URL, trunkKey())
	if _, err := s2.Callback(ctx, "pk_live_a", testSecret, "+15557654321"); status(err) != http.StatusServiceUnavailable {
		t.Fatalf("engine down: %v", err)
	}
}

func TestIceServers(t *testing.T) {
	if got := parseIceServers("not json"); len(got) != 1 || string(got[0].URLs) != `"stun:stun.l.google.com:19302"` {
		t.Fatalf("fallback %v", got)
	}
	servers := parseIceServers(`[{"urls":"stun:stun.example.com"},{"urls":["turn:t.example.com:3478","turns:t.example.com:5349"],"username":"static","credential":"static"}]`)
	if got := iceServers(servers, "", time.Hour, time.Now()); got[1].Username != "static" {
		t.Fatal("without a TURN secret the static credentials stay")
	}

	now := time.Unix(1_700_000_000, 0)
	got := iceServers(servers, "coturn", time.Hour, now)
	mac := hmac.New(sha1.New, []byte("coturn"))
	mac.Write([]byte("1700003600"))
	if got[1].Username != "1700003600" || got[1].Credential != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("turn credential %+v", got[1])
	}
	if got[0].Username != "" || servers[1].Username != "static" {
		t.Fatal("STUN entries and the configured list must be left alone")
	}
}

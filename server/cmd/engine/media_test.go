package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/token"
)

func TestLoggedIn(t *testing.T) {
	api := token.NewManager("jwt-secret", "enjoys-voice", time.Hour, time.Hour)
	pair, err := api.Generate(7, "1001")
	if err != nil {
		t.Fatal(err)
	}
	identify := loggedIn(token.NewManager("jwt-secret", "", 0, 0))
	req := func(cookie string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "token", Value: cookie})
		}
		return r
	}
	if ext, ok := identify(req(pair.AccessToken)); !ok || ext != "1001" {
		t.Fatalf("access token: %q %v", ext, ok)
	}
	if _, ok := identify(req(pair.RefreshToken)); ok {
		t.Fatal("a refresh token must not sign a browser in")
	}
	if _, ok := identify(req("")); ok {
		t.Fatal("no cookie")
	}
	forged, _ := token.NewManager("other-secret", "", time.Hour, time.Hour).Generate(7, "1001")
	if _, ok := identify(req(forged.AccessToken)); ok {
		t.Fatal("a token signed with another secret must be refused")
	}
}

package service

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestNormalizeMobile(t *testing.T) {
	cases := map[string]string{
		"9876543210":        "+919876543210",
		"98765 43210":       "+919876543210",
		"919876543210":      "+919876543210",
		"+91 98765-43210":   "+919876543210",
		"0014155550100":     "+14155550100",
		"+1 (415) 555-0100": "+14155550100",
		"1001":              "1001",
	}
	for in, want := range cases {
		if got := normalizeMobile(in); got != want {
			t.Errorf("normalizeMobile(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsIndianMobile(t *testing.T) {
	for in, want := range map[string]bool{
		"+919876543210": true,
		"+915876543210": false,
		"+14155550100":  false,
		"+91987654321":  false,
	} {
		if got := isIndianMobile(in); got != want {
			t.Errorf("isIndianMobile(%q) = %v", in, got)
		}
	}
}

type fakeSMS struct {
	on   bool
	fail bool
	sent []string
}

func (f *fakeSMS) SMSEnabled() bool { return f.on }
func (f *fakeSMS) SendSMS(_ context.Context, to, _ string) error {
	if f.fail {
		return errors.New("radio off")
	}
	f.sent = append(f.sent, to)
	return nil
}

func TestSMSRouterPrefersRelayForIndia(t *testing.T) {
	relay, twilio := &fakeSMS{on: true}, &fakeSMS{on: true}
	r := NewSMSRouter(relay, twilio)
	_ = r.SendSMS(context.Background(), "+919876543210", "x")
	_ = r.SendSMS(context.Background(), "+14155550100", "x")
	if len(relay.sent) != 1 || len(twilio.sent) != 1 {
		t.Fatalf("relay=%v twilio=%v", relay.sent, twilio.sent)
	}

	relay.on = false
	_ = r.SendSMS(context.Background(), "+919876543210", "x")
	if len(twilio.sent) != 2 {
		t.Fatal("offline relay should fall back to twilio")
	}
}

func TestFallbackSenderTriesNext(t *testing.T) {
	wa, sms := &fakeSMS{on: true, fail: true}, &fakeSMS{on: true}
	s := NewFallbackSender(wa, sms)
	if err := s.SendSMS(context.Background(), "+919876543210", "x"); err != nil || len(sms.sent) != 1 {
		t.Fatalf("err=%v sms=%v", err, sms.sent)
	}

	sms.fail = true
	if err := s.SendSMS(context.Background(), "+919876543210", "x"); !errors.Is(err, ErrOTPUnavailable) {
		t.Fatalf("all senders failing: got %v, want ErrOTPUnavailable", err)
	}

	wa.on, sms.on = false, false
	if s.SMSEnabled() {
		t.Fatal("no enabled sender should report disabled")
	}
}

func TestAccountMessage(t *testing.T) {
	got := accountMessage("3210001", nationalNumber("+919876543210"), "x7Kp3mQa9z")
	want := "Your account is ready.\nExtension: 3210001\nLogin: 9876543210 or 3210001\nPassword: x7Kp3mQa9z"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if msg := accountMessage("1", "9", ""); strings.Contains(msg, "Password") {
		t.Fatalf("chosen password must not be sent: %q", msg)
	}
}

func TestGenPassword(t *testing.T) {
	a, err := genPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := genPassword()
	if len(a) != 10 || a == b {
		t.Fatalf("got %q and %q", a, b)
	}
	if strings.Trim(a, passwordChars) != "" {
		t.Fatalf("%q has characters outside the alphabet", a)
	}
}

func TestOTPDailyLimit(t *testing.T) {
	sms := &fakeSMS{on: true}
	s := &otpService{sms: sms, cache: &memCache{data: map[string]string{}}, daily: 2}
	ctx := context.Background()
	sms.fail = true
	if err := s.issue(ctx, "signup", "+919000000009"); err == nil {
		t.Fatal("failed send should error")
	}
	sms.fail = false
	for _, m := range []string{"+919000000001", "+919000000002"} {
		if err := s.issue(ctx, "signup", m); err != nil {
			t.Fatalf("issue %s: %v", m, err)
		}
	}
	if err := s.issue(ctx, "signup", "+919000000003"); !errors.Is(err, ErrOTPDailyLimit) {
		t.Fatalf("third code: got %v, want ErrOTPDailyLimit", err)
	}
	if len(sms.sent) != 2 {
		t.Fatalf("sent %d codes, want 2", len(sms.sent))
	}
}

func TestOTPIndiaOnly(t *testing.T) {
	s := &otpService{sms: &fakeSMS{on: true}, cache: &memCache{data: map[string]string{}}}
	if err := s.RequestLoginOTP(context.Background(), "+14155550100"); !errors.Is(err, ErrOTPIndiaOnly) {
		t.Fatalf("got %v, want ErrOTPIndiaOnly", err)
	}
}

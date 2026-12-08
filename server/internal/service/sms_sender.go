package service

import (
	"context"
	"errors"
	"fmt"
	"log"
)

type fallbackSender []SMSSender

// NewFallbackSender delivers through the first enabled sender that succeeds,
// e.g. WhatsApp first and SMS when WhatsApp is down.
func NewFallbackSender(senders ...SMSSender) SMSSender { return fallbackSender(senders) }

func (f fallbackSender) SMSEnabled() bool {
	for _, s := range f {
		if s.SMSEnabled() {
			return true
		}
	}
	return false
}

func (f fallbackSender) SendSMS(ctx context.Context, to, body string) error {
	var errs []error
	for _, s := range f {
		if !s.SMSEnabled() {
			continue
		}
		err := s.SendSMS(ctx, to, body)
		if err == nil {
			return nil
		}
		log.Printf("[otp] delivery failed, trying next sender: %v", err)
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return ErrOTPUnavailable
	}
	return fmt.Errorf("%w: %w", ErrOTPUnavailable, errors.Join(errs...))
}

type smsRouter struct {
	india  SMSSender
	global SMSSender
}

// NewSMSRouter sends +91 numbers through india (the phone relay) while it is
// connected and everything else, or India when the phone is offline, through
// global (Twilio).
func NewSMSRouter(india, global SMSSender) SMSSender {
	return &smsRouter{india: india, global: global}
}

func (r *smsRouter) SMSEnabled() bool {
	return r.india.SMSEnabled() || r.global.SMSEnabled()
}

func (r *smsRouter) SendSMS(ctx context.Context, to, body string) error {
	if isIndianMobile(to) && r.india.SMSEnabled() {
		return r.india.SendSMS(ctx, to, body)
	}
	if r.global.SMSEnabled() {
		return r.global.SendSMS(ctx, to, body)
	}
	return ErrOTPUnavailable
}

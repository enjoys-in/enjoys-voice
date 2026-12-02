package service

import "context"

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

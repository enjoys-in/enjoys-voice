package cloudtrunk

import (
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
)

// Names lists the providers, in display order.
var Names = []string{"twilio", "telnyx", "plivo", "vonage"}

// FromConfig builds the providers turned on with <VENDOR>_ENABLED=true.
func FromConfig(c config.CloudTrunksConfig) (map[string]Provider, error) {
	sip := func(t config.CloudTrunkConfig) SIP {
		return SIP{Host: t.SIPHost, Port: t.SIPPort, Transport: t.Transport, Username: t.SIPUser, Password: t.SIPPassword, CallerID: t.CallerID}
	}
	out := map[string]Provider{}
	if c.Twilio.Enabled {
		out["twilio"] = NewTwilio(c.Twilio.AccountID, c.Twilio.Secret, sip(c.Twilio))
	}
	if c.Telnyx.Enabled {
		out["telnyx"] = NewTelnyx(c.Telnyx.Key, c.Telnyx.ConnectionID, sip(c.Telnyx))
	}
	if c.Plivo.Enabled {
		out["plivo"] = NewPlivo(c.Plivo.AccountID, c.Plivo.Secret, sip(c.Plivo))
	}
	if c.Vonage.Enabled {
		v, err := NewVonage(c.Vonage.AppID, c.Vonage.PrivateKey, c.Vonage.Key, c.Vonage.Secret, sip(c.Vonage))
		if err != nil {
			return nil, err
		}
		out["vonage"] = v
	}
	return out, nil
}

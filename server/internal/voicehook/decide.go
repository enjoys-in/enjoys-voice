// Package voicehook answers cloud trunk (Twilio or Plivo) voice webhooks:
// it decides what an incoming call to a user's number does and replies with
// the provider's call-control XML, and stores the voicemails left there.
package voicehook

import "context"

// Actions a call can take, first match wins:
//
//	no user owns the number            reject
//	the caller is on the owner's block list   reject
//	the user is online                 bridge (ring their browser)
//	they forward when unavailable      forward
//	AI agents are on and one answers   ai
//	voicemail is on                    voicemail
//	otherwise                          reject
const (
	Bridge    = "bridge"
	AI        = "ai"
	Forward   = "forward"
	Voicemail = "voicemail"
	Reject    = "reject"
)

type Decision struct {
	Action string
	// Owner is the user whose number was called; Target is who answers it.
	Owner   string
	Target  string
	Forward string
	AgentID string
	Reason  string
}

// Lookup reads what the decision needs.
type Lookup interface {
	InboundRoute(ctx context.Context, number string) (owner, target string, err error)
	Blocked(ctx context.Context, ext, number string) (bool, error)
	Online(ctx context.Context, ext string) (bool, error)
	ForwardUnavailable(ctx context.Context, ext string) (string, error)
	// AgentFor is the agent answering for owner on number: a routing rule
	// sending number to an agent, else the owner's default agent; "" for none.
	AgentFor(ctx context.Context, owner, number string) (string, error)
}

type Policy struct {
	AI        bool
	Voicemail bool
}

func Decide(ctx context.Context, l Lookup, p Policy, called, caller string) (Decision, error) {
	owner, target, err := l.InboundRoute(ctx, called)
	if err != nil {
		return Decision{}, err
	}
	if owner == "" {
		return Decision{Action: Reject, Reason: "no-owner"}, nil
	}
	d := Decision{Owner: owner, Target: target}
	if caller != "" {
		blocked, err := l.Blocked(ctx, owner, caller)
		if err != nil {
			return Decision{}, err
		}
		if blocked {
			d.Action, d.Reason = Reject, "blocked"
			return d, nil
		}
	}
	for _, ext := range []string{target, owner} {
		online, err := l.Online(ctx, ext)
		if err != nil {
			return Decision{}, err
		}
		if online {
			d.Action = Bridge
			return d, nil
		}
	}
	fwd, err := l.ForwardUnavailable(ctx, owner)
	if err != nil {
		return Decision{}, err
	}
	if fwd != "" {
		d.Action, d.Forward = Forward, fwd
		return d, nil
	}
	if p.AI {
		if d.AgentID, err = l.AgentFor(ctx, owner, called); err != nil {
			return Decision{}, err
		}
		if d.AgentID != "" {
			d.Action = AI
			return d, nil
		}
	}
	switch {
	case p.Voicemail:
		d.Action = Voicemail
	default:
		d.Action, d.Reason = Reject, "unavailable"
	}
	return d, nil
}

package drachtio

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/icholy/digest"
)

// retryWithAuth answers a 401/407 challenge by re-sending the request with
// credentials (RFC 3261 §22.2 / §22.3, digest per RFC 7616 / RFC 8760).
// Responses to the new transaction flow into the original request's queue,
// so the caller waiting on it sees them transparently. A second challenge is
// passed to the caller rather than retried.
func (c *Client) retryWithAuth(cn *conn, orig *SentRequest, challenge *ReceivedResponse) {
	replacement, err := c.resendWithCredentials(cn, orig, challenge)
	orig.finishAuth(replacement)
	if err != nil {
		c.log.Warn("digest authentication failed", "method", orig.Method, "uri", orig.Recipient.String(), "err", err)
		orig.responses.push(challenge)
	}
}

func (c *Client) resendWithCredentials(cn *conn, orig *SentRequest, chal *ReceivedResponse) (*SentRequest, error) {
	user, pass := orig.params.Auth.Username, orig.params.Auth.Password
	if fn := orig.params.Auth.Credentials; fn != nil {
		var err error
		if user, pass, err = fn(orig, chal); err != nil {
			return nil, err
		}
	}

	challengeHeader, authHeader := "WWW-Authenticate", "Authorization"
	if chal.StatusCode == 407 {
		challengeHeader, authHeader = "Proxy-Authenticate", "Proxy-Authorization"
	}
	dc, err := strongestChallenge(chal, challengeHeader)
	if err != nil {
		return nil, err
	}

	// The digest-uri is the Request-URI (RFC 3261 §22.4).
	uri := orig.Recipient.String()
	cred, err := digest.Digest(dc, digest.Options{
		Method:   string(orig.Method),
		URI:      uri,
		Username: user,
		Password: pass,
		Count:    1,
	})
	if err != nil {
		return nil, err
	}

	p := orig.params
	p.Headers = orig.params.Headers.Clone()
	// Same Call-ID and From tag, CSeq incremented (RFC 3261 §22.2).
	cseq := orig.CSeq()
	if cseq == nil {
		return nil, errors.New("sent request has no CSeq")
	}
	p.Headers["CSeq"] = fmt.Sprintf("%d %s", cseq.SeqNo+1, cseq.MethodName)
	p.Headers["Call-ID"] = callID(orig.Request)
	p.Headers.Del("From")
	p.Headers["From"] = orig.Header("From")
	p.Headers[authHeader] = cred.String()

	// When the Request-URI names a host (not an IP literal) and no proxy was
	// used, pin the retry to the server that challenged us, so DNS cannot
	// route it elsewhere (drachtio-srf behaviour).
	if p.Proxy == "" && net.ParseIP(strings.Trim(orig.Recipient.Host, "[]")) == nil {
		proxy := fmt.Sprintf("sip:%s:%d", chal.Meta.Address, chal.Meta.Port)
		if t, ok := orig.Recipient.UriParams.Get("transport"); ok && t != "" {
			proxy += ";transport=" + strings.ToLower(t)
		}
		p.Proxy = proxy
	}

	ctx, cancel := c.withTimeout(context.Background())
	defer cancel()
	return c.sendRequest(ctx, p, sendExtras{
		conn:          cn,
		sink:          orig.responses,
		authAttempted: true,
		createsDialog: orig.createsDialog,
		onUpdate:      orig.updateHandler(),
	})
}

// algorithmRank orders digest algorithms by preference (RFC 8760 §2.4: a UAC
// should use the strongest algorithm it supports).
var algorithmRank = map[string]int{"": 1, "MD5": 1, "SHA-256": 3, "SHA-512-256": 2}

// strongestChallenge parses every digest challenge in the named header and
// returns the strongest one this client can answer.
func strongestChallenge(res *ReceivedResponse, header string) (*digest.Challenge, error) {
	var best *digest.Challenge
	for _, h := range res.GetHeaders(header) {
		ch, err := digest.ParseChallenge(h.Value())
		if err != nil || !digest.CanDigest(ch) {
			continue
		}
		rank, ok := algorithmRank[strings.ToUpper(ch.Algorithm)]
		if !ok {
			continue
		}
		if best == nil || rank > algorithmRank[strings.ToUpper(best.Algorithm)] {
			best = ch
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no supported digest challenge in %s", header)
	}
	return best, nil
}

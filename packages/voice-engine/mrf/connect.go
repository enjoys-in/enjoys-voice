package mrf

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/drachtio"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/internal/uid"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/sdp"
)

// EndpointOptions configures endpoint creation.
type EndpointOptions struct {
	// RemoteSDP is the far end's offer. Empty creates an inactive endpoint
	// (3pcc) whose media is set later with Modify.
	RemoteSDP string
	// Codecs, in order of preference (e.g. "PCMU", "opus").
	Codecs []string
	// Headers to add to the INVITE sent to FreeSWITCH.
	Headers drachtio.Headers
	// IPv6 uses the profile's IPv6 address.
	IPv6 bool
	// TLS signals to FreeSWITCH over the profile's TLS address.
	TLS bool
	// SRTP requests secure media for a 3pcc endpoint (X-Secure-RTP).
	SRTP bool
}

// CreateEndpoint allocates a media endpoint on FreeSWITCH.
func (ms *MediaServer) CreateEndpoint(ctx context.Context, opts EndpointOptions) (*Endpoint, error) {
	if opts.RemoteSDP != "" && sdp.HasSecureAudio(opts.RemoteSDP) {
		return nil, ErrSecureMedia
	}
	remote := opts.RemoteSDP
	if remote != "" {
		remote = sdp.PreferCodecs(remote, opts.Codecs)
	}
	headers := opts.Headers.Clone()
	if remote == "" && opts.SRTP {
		headers["X-Secure-RTP"] = "true"
	}

	id := uid.New()
	ch := ms.expect(id)
	dlg, err := ms.invite(ctx, id, opts.IPv6, opts.TLS, headers, remote)
	if err != nil {
		ms.forget(id)
		return nil, err
	}
	conn, err := ms.awaitConn(ctx, ch)
	if err != nil {
		ms.forget(id)
		ms.release(dlg)
		return nil, err
	}
	var codecs []string
	if remote != "" {
		codecs = opts.Codecs
	}
	ep, err := newEndpoint(ctx, conn, dlg, ms, codecs)
	if err != nil {
		ms.release(dlg)
		return nil, err
	}
	return ep, nil
}

// ConnectOptions configures ConnectCaller.
type ConnectOptions struct {
	EndpointOptions
	// ResponseHeaders are added to the 200 OK sent to the caller.
	ResponseHeaders drachtio.Headers
}

// ConnectCaller answers an incoming INVITE with media from a new endpoint,
// returning the endpoint and the caller's dialog.
//
// For plain RTP the endpoint is created first and its SDP answers the caller.
// For SRTP offers the caller must be answered with FreeSWITCH's SDP before the
// endpoint is usable (the DTLS handshake needs both sides), so the caller is
// answered as soon as FreeSWITCH answers and the endpoint is completed when
// its event socket connects, whichever order those happen in.
func (ms *MediaServer) ConnectCaller(ctx context.Context, req *drachtio.Request, opts ConnectOptions) (*Endpoint, *drachtio.Dialog, error) {
	offer := opts.RemoteSDP
	if offer == "" {
		offer = req.BodyString()
	}

	if !sdp.HasSecureAudio(offer) {
		eo := opts.EndpointOptions
		eo.RemoteSDP = offer
		ep, err := ms.CreateEndpoint(ctx, eo)
		if err != nil {
			return nil, nil, err
		}
		dlg, err := ms.srf.CreateUAS(ctx, req, drachtio.UASOptions{
			LocalSDP: ep.Local().SDP,
			Headers:  opts.ResponseHeaders,
		})
		if err != nil {
			ms.releaseEndpoint(ep)
			return nil, nil, err
		}
		return ep, dlg, nil
	}

	id := uid.New()
	ch := ms.expect(id)
	fsDlg, err := ms.invite(ctx, id, opts.IPv6, opts.TLS, opts.Headers, offer)
	if err != nil {
		ms.forget(id)
		return nil, nil, err
	}

	// Answer the caller now, with FreeSWITCH's SDP, while the event socket
	// connection may still be on its way.
	type uasResult struct {
		dlg *drachtio.Dialog
		err error
	}
	uasCh := make(chan uasResult, 1)
	go func() {
		d, err := ms.srf.CreateUAS(ctx, req, drachtio.UASOptions{
			LocalSDP: fsDlg.Remote().SDP,
			Headers:  opts.ResponseHeaders,
		})
		uasCh <- uasResult{d, err}
	}()

	conn, connErr := ms.awaitConn(ctx, ch)
	uas := <-uasCh
	if connErr != nil || uas.err != nil {
		ms.forget(id)
		if conn != nil {
			conn.Close()
		}
		if uas.dlg != nil {
			ms.release(uas.dlg)
		}
		ms.release(fsDlg)
		if uas.err != nil {
			return nil, nil, uas.err
		}
		return nil, nil, connErr
	}

	ep, err := newEndpoint(ctx, conn, fsDlg, ms, nil)
	if err != nil {
		ms.release(uas.dlg)
		ms.release(fsDlg)
		return nil, nil, err
	}
	// Media details are only complete once the secure session is set up.
	if err := ep.Refresh(ctx); err != nil {
		ms.log.Debug("could not refresh secure endpoint media details", "uuid", ep.UUID, "err", err)
	}
	return ep, uas.dlg, nil
}

// invite sends the INVITE that creates a FreeSWITCH channel for endpoint id.
func (ms *MediaServer) invite(ctx context.Context, id string, ipv6, tls bool, headers drachtio.Headers, localSDP string) (*drachtio.Dialog, error) {
	addrs := ms.SIP()
	addr := addrs.IPv4UDP
	switch {
	case ipv6 && tls:
		addr = addrs.IPv6TLS
	case ipv6:
		addr = addrs.IPv6UDP
	case tls:
		addr = addrs.IPv4TLS
	}
	if addr == "" {
		return nil, ErrNotReady
	}
	uri := "sip:drachtio@" + addr
	if tls {
		uri = "sips:drachtio@" + addr + ";transport=tls"
	}
	h := headers.Clone()
	h["User-Agent"] = userAgentPrefix + id
	h["X-esl-outbound"] = ms.advertised
	return ms.srf.CreateUAC(ctx, uri, drachtio.UACOptions{Headers: h, LocalSDP: localSDP})
}

// release ends a dialog in the background with a bounded wait.
func (ms *MediaServer) release(d *drachtio.Dialog) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := d.Destroy(ctx, nil); err != nil {
			ms.log.Debug("dialog release failed", "dialog", d.ID, "err", err)
		}
	}()
}

func (ms *MediaServer) releaseEndpoint(ep *Endpoint) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ep.Destroy(ctx)
	}()
}

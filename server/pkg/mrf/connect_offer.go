package mrf

import (
	"context"

	"github.com/enjoys-in/enjoys-voice/api/internal/uid"
)

// ConnectOffer creates an endpoint for an offer that arrived in a callee's
// 2xx to our offerless INVITE (late offer), e.g. a browser that must be
// offered WebRTC media FreeSWITCH can't produce itself. FreeSWITCH's answer
// is handed to ack, which sends it in the callee's ACK; as with
// ConnectCaller, a secure (DTLS) offer needs that answer delivered before
// the endpoint's event socket connects, so both happen together.
func (ms *MediaServer) ConnectOffer(ctx context.Context, offer string, opts EndpointOptions, ack func(answer string) error) (*Endpoint, error) {
	id := uid.New()
	ch := ms.expect(id)
	fsDlg, err := ms.invite(ctx, id, opts.IPv6, opts.TLS, opts.Headers, offer)
	if err != nil {
		ms.forget(id)
		return nil, err
	}

	ackErr := make(chan error, 1)
	go func() { ackErr <- ack(fsDlg.Remote().SDP) }()

	conn, connErr := ms.awaitConn(ctx, ch)
	if aerr := <-ackErr; aerr != nil || connErr != nil {
		ms.forget(id)
		if conn != nil {
			conn.Close()
		}
		ms.release(fsDlg)
		if aerr != nil {
			return nil, aerr
		}
		return nil, connErr
	}

	ep, err := newEndpoint(ctx, conn, fsDlg, ms, nil)
	if err != nil {
		ms.release(fsDlg)
		return nil, err
	}
	// Media details are only complete once the secure session is set up.
	if err := ep.Refresh(ctx); err != nil {
		ms.log.Debug("could not refresh secure endpoint media details", "uuid", ep.UUID, "err", err)
	}
	return ep, nil
}

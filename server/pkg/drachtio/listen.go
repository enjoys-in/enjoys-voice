package drachtio

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
)

// Listen runs the client in drachtio's "outbound connection" mode: instead of
// the application dialling drachtio-server, drachtio-server opens a
// connection to the application (per its <request-handlers> configuration),
// typically one per call. Each connection is authenticated like a dialled
// one; no routes are registered because drachtio already chose this
// application. Listen blocks until Close (or a listener error).
//
// Use either Connect or Listen on a Client, not both.
func (c *Client) Listen(addr string) error {
	var (
		ln  net.Listener
		err error
	)
	if c.cfg.TLS != nil {
		ln, err = tls.Listen("tcp", addr, c.cfg.TLS)
	} else {
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		return err
	}
	return c.Serve(ln)
}

// Serve is Listen on an existing listener.
func (c *Client) Serve(ln net.Listener) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = ln.Close()
		return ErrClosed
	}
	if c.cur != nil || c.listener != nil {
		c.mu.Unlock()
		_ = ln.Close()
		return errors.New("drachtio: client is already connected or listening")
	}
	c.listener = ln
	c.mu.Unlock()
	c.log.Info("listening for drachtio-server connections", "address", ln.Addr().String())

	for {
		nc, err := ln.Accept()
		if err != nil {
			c.mu.Lock()
			closed := c.closed
			c.mu.Unlock()
			if closed {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.acceptInbound(nc)
		}()
	}
}

// acceptInbound authenticates a connection drachtio opened and tracks it
// until it closes.
func (c *Client) acceptInbound(nc net.Conn) {
	cn, info, err := c.authenticate(context.Background(), nc)
	if err != nil {
		c.log.Warn("drachtio inbound connection failed", "remote", nc.RemoteAddr(), "err", err)
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		cn.shutdown(ErrClosed)
		return
	}
	c.inbound[cn] = struct{}{}
	if len(c.inbound) == 1 {
		close(c.ready)
	}
	onConnect := c.onConnect
	c.mu.Unlock()
	if c.cfg.EnablePing && versionAtLeast(info.Version, 0, 8, 2) {
		go c.pingLoop(cn)
	}
	if onConnect != nil {
		go onConnect(info)
	}

	<-cn.done
	c.mu.Lock()
	delete(c.inbound, cn)
	if len(c.inbound) == 0 && c.cur == nil {
		c.ready = make(chan struct{})
	}
	c.mu.Unlock()
}

// EndSession closes the drachtio connection a request arrived on, in listen
// mode, once the application is finished with that call (drachtio-srf's
// endSession). In outbound mode it does nothing.
func (c *Client) EndSession(req *Request) {
	c.mu.Lock()
	_, inbound := c.inbound[req.conn]
	c.mu.Unlock()
	if inbound {
		req.conn.shutdown(nil)
	}
}

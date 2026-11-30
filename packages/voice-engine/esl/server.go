package esl

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"
)

// connectTimeout bounds the "connect" handshake on an outbound connection.
const connectTimeout = 5 * time.Second

// Server accepts outbound event socket connections: the dialplan
// application `socket <host:port> async full` connects one per channel.
type Server struct {
	ln      net.Listener
	log     *slog.Logger
	handler func(*Conn)

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// Listen starts listening for outbound connections. handler is called, on a
// short-lived goroutine, with each connection once its channel data has been
// received; it should hand the connection off and return.
func Listen(addr string, log *slog.Logger, handler func(*Conn)) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	return &Server{ln: ln, log: log, handler: handler}, nil
}

// Addr is the listening address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Serve accepts connections until Close.
func (s *Server) Serve() error {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handshake(nc)
		}()
	}
}

func (s *Server) handshake(nc net.Conn) {
	c := newConn(nc, s.log)
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	// "connect" returns the channel's data as the reply headers.
	data, err := c.SendCommand(ctx, "connect")
	if err != nil {
		s.log.Warn("esl: outbound connect failed", "remote", nc.RemoteAddr(), "err", err)
		c.Close()
		return
	}
	c.mu.Lock()
	c.channelData = data
	c.mu.Unlock()
	s.handler(c)
}

// Close stops accepting connections (existing ones are left open).
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	err := s.ln.Close()
	s.wg.Wait()
	return err
}

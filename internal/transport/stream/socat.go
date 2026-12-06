package stream

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// SocatProxy exposes a Port over TCP on demand, pausing normal polling while a client
// (such as MPP Solar's official SolarPower software) is connected.
type SocatProxy struct {
	listenAddr string
	port       Port
	portLock   *sync.Mutex
	active     atomic.Bool
	logger     *slog.Logger
}

func NewSocatProxy(listenAddr string, port Port, portLock *sync.Mutex, logger *slog.Logger) *SocatProxy {
	if logger == nil {
		logger = slog.Default()
	}
	return &SocatProxy{
		listenAddr: listenAddr,
		port:       port,
		portLock:   portLock,
		logger:     logger,
	}
}

// Active reports whether a raw TCP passthrough client is currently connected.
func (s *SocatProxy) Active() bool {
	return s.active.Load()
}

// Run starts listening for passthrough TCP clients until ctx is canceled.
func (s *SocatProxy) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	s.logger.Info("socat passthrough listening", "addr", s.listenAddr)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			s.logger.Warn("socat accept error", "err", err)
			continue
		}
		if !s.active.CompareAndSwap(false, true) {
			s.logger.Warn("socat rejecting second client", "remote", conn.RemoteAddr())
			_ = conn.Close()
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

func (s *SocatProxy) handleConn(ctx context.Context, conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.active.Store(false)
		s.logger.Info("socat client disconnected", "remote", conn.RemoteAddr())
	}()

	s.logger.Info("socat client connected; pausing poller", "remote", conn.RemoteAddr())

	s.portLock.Lock()
	defer s.portLock.Unlock()

	if err := s.port.Open(); err != nil {
		s.logger.Error("socat failed to open port", "err", err)
		return
	}
	_ = s.port.SetReadTimeout(200 * time.Millisecond)

	var wg sync.WaitGroup
	wg.Add(2)

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	// TCP -> Serial
	go func() {
		defer wg.Done()
		_, _ = io.Copy(s.port, conn)
	}()

	// Serial -> TCP
	go func() {
		defer wg.Done()
		buf := make([]byte, 512)
		for {
			if ctx.Err() != nil {
				return
			}
			n, err := s.port.Read(buf)
			if n > 0 {
				if _, werr := conn.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
		}
	}()

	wg.Wait()
	close(done)
}

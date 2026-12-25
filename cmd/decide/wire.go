package main

import (
	"context"
	"net"
	"sync/atomic"
)

// wire passes bytes on to a server and counts the round trips.
type wire struct {
	l     net.Listener
	trips atomic.Int64
}

func listen(ctx context.Context, server string) (*wire, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	w := &wire{l: l}
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return // closed
			}
			go w.pass(ctx, client, server)
		}
	}()
	return w, nil
}

func (w *wire) addr() string { return w.l.Addr().String() }
func (w *wire) close()       { w.l.Close() }

func (w *wire) pass(ctx context.Context, client net.Conn, server string) {
	defer client.Close()
	backend, err := (&net.Dialer{}).DialContext(ctx, "tcp", server)
	if err != nil {
		return
	}
	defer backend.Close()
	var answered atomic.Bool
	answered.Store(true)
	go func() {
		defer client.Close()
		copyEach(client, backend, func() { answered.Store(true) })
	}()
	copyEach(backend, client, func() {
		if answered.Swap(false) {
			w.trips.Add(1)
		}
	})
}

// copyEach copies until one side is gone, and calls seen before it passes
// anything on.
func copyEach(to, from net.Conn, seen func()) {
	b := make([]byte, 64<<10)
	for {
		n, err := from.Read(b)
		if n > 0 {
			seen()
			if _, err := to.Write(b[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

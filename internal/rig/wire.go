package rig

import (
	"context"
	"io"
	"net"
	"sync"
	"time"
)

// Wire leads one node to a backend, and can be long or cut. While it is, connections end
// and new ones are closed at once.
type Wire struct {
	Addr string // for the node
	to   string
	half time.Duration // of the delay
	mu   sync.Mutex
	cut  bool
	open map[net.Conn]bool
}

// NewWire leads to an address until ctx ends. The delay is for a question and
// its answer together.
func NewWire(ctx context.Context, to string, delay time.Duration) (*Wire, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	w := &Wire{Addr: l.Addr().String(), to: to, half: delay / 2, open: map[net.Conn]bool{}}
	context.AfterFunc(ctx, func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return // the program is over
			}
			go w.lead(ctx, c)
		}
	}()
	return w, nil
}

func (w *Wire) lead(ctx context.Context, from net.Conn) {
	defer from.Close()
	time.Sleep(2 * w.half) // to connect is a question too
	to, err := (&net.Dialer{}).DialContext(ctx, "tcp", w.to)
	if err != nil {
		return
	}
	defer to.Close()
	w.mu.Lock()
	if w.cut {
		w.mu.Unlock()
		return
	}
	w.open[from] = true
	w.mu.Unlock()
	go func() {
		w.carry(to, from)
		to.Close()
	}()
	w.carry(from, to)
	w.mu.Lock()
	delete(w.open, from)
	w.mu.Unlock()
}

// carry copies until one side ends. What is sent arrives after half of the
// delay, but any number of bytes can be under way.
func (w *Wire) carry(to, from net.Conn) {
	if w.half == 0 {
		_, _ = io.Copy(to, from)
		return
	}
	type part struct {
		data []byte
		due  time.Time
	}
	way := make(chan part, 1024)
	go func() {
		defer close(way)
		for {
			data := make([]byte, 16<<10)
			n, err := from.Read(data)
			if n > 0 {
				way <- part{data[:n], time.Now().Add(w.half)}
			}
			if err != nil {
				return
			}
		}
	}()
	for p := range way {
		time.Sleep(time.Until(p.due))
		if _, err := to.Write(p.data); err != nil {
			go func() { // until the caller has closed both
				for range way { //nolint:revive // nobody wants it
				}
			}()
			return
		}
	}
}

// Cut cuts the wire, or mends it.
func (w *Wire) Cut(cut bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cut = cut
	if cut {
		for c := range w.open {
			c.Close()
		}
	}
}

package seki

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// node answers as answer says, and counts how often it was asked.
type node struct {
	pb.UnimplementedDecisionServiceServer
	asked  atomic.Int32
	answer func(ctx context.Context, n int32) (*pb.DecideResponse, error)
}

func (n *node) Decide(ctx context.Context, _ *pb.DecideRequest) (*pb.DecideResponse, error) {
	return n.answer(ctx, n.asked.Add(1))
}

func (n *node) client(t *testing.T, f Fallback) (c *Client, stop func()) {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	pb.RegisterDecisionServiceServer(s, n)
	go func() { _ = s.Serve(l) }() // ends with Stop
	t.Cleanup(s.Stop)
	c, err = New(Options{Address: l.Addr().String(), Plaintext: true, Fallback: f, Timeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, s.Stop
}

// Without any node, each fallback decides, and quickly.
func TestAllNodesGone(t *testing.T) {
	for name, k := range map[string]struct {
		f    Fallback
		want [3]bool
	}{"open": {Open(), [3]bool{true, true, true}}, "closed": {Closed(), [3]bool{}}, "local": {Local(2, time.Hour), [3]bool{true, true, false}}} {
		n := &node{answer: func(context.Context, int32) (*pb.DecideResponse, error) {
			return &pb.DecideResponse{Allowed: true}, nil
		}}
		c, stop := n.client(t, k.f)
		r := Request{ID: "x", Descriptors: map[string]string{"user": "alice"}}
		if d, err := c.Decide(t.Context(), r); err != nil || !d.Allowed || d.Degraded {
			t.Errorf("%s: with a node: %+v %v", name, d, err)
		}
		stop()
		for i, want := range k.want {
			start := time.Now()
			d, err := c.Decide(t.Context(), r)
			if err != nil || d.Allowed != want || !d.Degraded || d.Reason != NoNode || !want && d.RetryAfter <= 0 {
				t.Errorf("%s: decision %d: %+v %v", name, i, d, err)
			}
			if took := time.Since(start); took > time.Second {
				t.Errorf("%s took %v", name, took)
			}
		}
		if all, err := c.DecideBatch(t.Context(), []Request{r}); err != nil || len(all) != 1 || !all[0].Decision.Degraded {
			t.Errorf("%s: a batch: %+v %v", name, all, err)
		}
	}
}

func TestRepetition(t *testing.T) {
	hang := func(ctx context.Context, n int32) (*pb.DecideResponse, error) {
		if n == 1 {
			<-ctx.Done()
		}
		return &pb.DecideResponse{Allowed: true}, ctx.Err()
	}
	busy := func(context.Context, int32) (*pb.DecideResponse, error) {
		return nil, status.Error(codes.ResourceExhausted, "busy")
	}
	for name, k := range map[string]struct {
		id       string
		answer   func(context.Context, int32) (*pb.DecideResponse, error)
		asked    int32
		degraded bool
	}{"with an ID": {"x", hang, 2, false}, "without an ID": {"", hang, 1, true}, "a busy node is left alone": {"x", busy, 1, true}} {
		n := &node{answer: k.answer}
		c, _ := n.client(t, Closed())
		d, err := c.Decide(t.Context(), Request{ID: k.id})
		if err != nil || d.Degraded != k.degraded || n.asked.Load() != k.asked {
			t.Errorf("%s: %+v %v after %d requests, want %d", name, d, err, n.asked.Load(), k.asked)
		}
	}
}

// Many calls to a node that hangs cost a few timeouts, not one each.
func TestPause(t *testing.T) {
	var well atomic.Bool
	n := &node{answer: func(ctx context.Context, _ int32) (*pb.DecideResponse, error) {
		if !well.Load() {
			<-ctx.Done()
		}
		return &pb.DecideResponse{Allowed: true}, ctx.Err()
	}}
	c, _ := n.client(t, Closed())
	for i := range 50 {
		if d, err := c.Decide(t.Context(), Request{}); err != nil || !d.Degraded {
			t.Fatalf("call %d: %+v %v", i, d, err)
		}
	}
	if asked := n.asked.Load(); asked != patience {
		t.Errorf("a node that hangs was asked %d times, want %d", asked, patience)
	}
	well.Store(true)
	time.Sleep(pause)
	for range 2 {
		if d, err := c.Decide(t.Context(), Request{}); err != nil || d.Degraded {
			t.Errorf("after the pause: %+v %v", d, err)
		}
	}
}

func TestCallerGivesUp(t *testing.T) {
	n := &node{answer: func(ctx context.Context, _ int32) (*pb.DecideResponse, error) { <-ctx.Done(); return nil, ctx.Err() }}
	c, _ := n.client(t, Open())
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	if d, err := c.Decide(ctx, Request{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %+v %v", d, err)
	}
}

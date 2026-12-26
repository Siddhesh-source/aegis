package main

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

type generous struct {
	pb.UnimplementedDecisionServiceServer
	asked atomic.Int64
}

func (g *generous) Decide(context.Context, *pb.DecideRequest) (*pb.DecideResponse, error) {
	g.asked.Add(1)
	return &pb.DecideResponse{Allowed: true}, nil
}

// Every node gets its share of a round, also one that starts later.
func TestAllNodes(t *testing.T) {
	var servers []*generous
	port := "0"
	start := func(ip string) {
		t.Helper()
		l, err := net.Listen("tcp", net.JoinHostPort(ip, port))
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ = net.SplitHostPort(l.Addr().String())
		g, s := &generous{}, grpc.NewServer()
		pb.RegisterDecisionServiceServer(s, g)
		go func() { _ = s.Serve(l) }() // ends with Stop
		t.Cleanup(s.Stop)
		servers = append(servers, g)
	}
	ips := []string{"127.0.0.1"}
	start(ips[0])
	n := nodes{name: "nodes", port: port, secure: insecure.NewCredentials(), lookup: func(context.Context, string) ([]string, error) { return ips, nil }}
	if r := n.check(t.Context(), 5); r.err != nil || r.excess != 5 || servers[0].asked.Load() != 10 {
		t.Fatalf("one node: %+v, asked %d", r, servers[0].asked.Load())
	}
	ips = append(ips, "127.0.0.2")
	start(ips[1])
	if r := n.check(t.Context(), 5); r.err != nil || servers[0].asked.Load() != 15 || servers[1].asked.Load() != 5 {
		t.Errorf("two nodes: %+v, asked %d and %d", r, servers[0].asked.Load(), servers[1].asked.Load())
	}
}

// The verdict on limits that hold, that do not, and that give no answer.
func TestVerdict(t *testing.T) {
	for name, c := range map[string]struct {
		allows          int64 // what the limit really lets through
		lost            bool  // one answer
		excess, missing int
	}{
		"holds":                  {allows: 20},
		"lets too many through":  {allows: 23, excess: 3},
		"refuses too early":      {allows: 18, missing: 2},
		"unsure if too few":      {allows: 18, lost: true},
		"sure if still too many": {allows: 30, lost: true, excess: 10},
	} {
		var n atomic.Int64
		r := check(t.Context(), 20, func(context.Context, string) (bool, error) {
			i := n.Add(1)
			if c.lost && i == 40 {
				return false, errors.New("no answer")
			}
			return i <= c.allows, nil
		})
		if r.excess != c.excess || r.missing != c.missing || (r.err != nil) != c.lost {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

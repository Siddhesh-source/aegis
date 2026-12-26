package limit

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	seki "github.com/Siddhesh-source/seki/sdk/go"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

type node struct {
	pb.UnimplementedDecisionServiceServer
	answer *pb.DecideResponse
	err    error
}

func (n node) Decide(context.Context, *pb.DecideRequest) (*pb.DecideResponse, error) {
	return n.answer, n.err
}

func (n node) client(t *testing.T) *seki.Client {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	pb.RegisterDecisionServiceServer(s, n)
	go func() { _ = s.Serve(l) }() // ends with Stop
	t.Cleanup(s.Stop)
	c, err := seki.New(seki.Options{Address: l.Addr().String(), Plaintext: true, Fallback: seki.Closed(), Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func misuse() error {
	s, _ := status.New(codes.PermissionDenied, "no").WithDetails(&errdetails.ErrorInfo{Reason: "FORBIDDEN", Domain: "seki"})
	return s.Err()
}

func TestAnswers(t *testing.T) {
	numbers := []*pb.LimitResult{{PolicyId: "login", Limit: 5, Remaining: 2, ResetAfterMs: 59_001}, {PolicyId: "day", Limit: 100, Remaining: 7, ResetAfterMs: 1000}}
	for name, k := range map[string]struct {
		node        node
		http        int
		retry, left string
		grpc        codes.Code
	}{
		"allowed":           {node{answer: &pb.DecideResponse{Allowed: true, Limits: numbers}}, 200, "", `"login";a=2;w=60, "day";a=7;w=1`, codes.OK},
		"used up":           {node{answer: &pb.DecideResponse{Reason: pb.Reason_REASON_QUOTA_EXCEEDED, RetryAfterMs: 1001}}, 429, "2", "", codes.ResourceExhausted},
		"backend away":      {node{answer: &pb.DecideResponse{Reason: pb.Reason_REASON_BACKEND_UNAVAILABLE, RetryAfterMs: 1000, Degraded: true}}, 503, "1", "", codes.Unavailable},
		"no node":           {node{err: status.Error(codes.Unavailable, "")}, 503, "1", "", codes.Unavailable},
		"no policy allows":  {node{answer: &pb.DecideResponse{Reason: pb.Reason_REASON_NO_POLICY}}, 403, "", "", codes.PermissionDenied},
		"a wrong namespace": {node{err: misuse()}, 500, "", "", codes.Internal},
	} {
		c := k.node.client(t)
		ran := false
		h := HTTP{Client: c, Draft12: true, Log: slog.New(slog.DiscardHandler), Request: func(r *http.Request) (seki.Request, bool) { return seki.Request{}, r.URL.Path != "/healthz" }}.
			Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran = true }))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != k.http || ran != (k.http == 200) || w.Header().Get("Retry-After") != k.retry || w.Header().Get("RateLimit") != k.left {
			t.Errorf("%s: got %d %v, handler ran: %v", name, w.Code, w.Header(), ran)
		}
		if k.http != 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: the refusal may be cached", name)
		}
		w = httptest.NewRecorder()
		if h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil)); w.Code != 200 {
			t.Errorf("%s: a health check got %d", name, w.Code)
		}

		g := GRPC{Client: c, Log: slog.New(slog.DiscardHandler), Request: func(context.Context, string, any) (seki.Request, bool) { return seki.Request{}, true }}
		_, err := g.Unary(t.Context(), nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { return "", nil })
		if status.Code(err) != k.grpc || (len(status.Convert(err).Details()) > 0) != (k.retry != "") {
			t.Errorf("%s: gRPC got %v", name, err)
		}
	}
}

func TestAddress(t *testing.T) {
	ours := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8::/32")}
	for name, k := range map[string]struct {
		peer      string
		forwarded []string
		want      string
	}{
		"direct":                      {"192.0.2.1:5", nil, "192.0.2.1"},
		"forged without a proxy":      {"192.0.2.1:5", []string{"1.1.1.1"}, "192.0.2.1"},
		"behind a proxy":              {"10.0.0.1:5", []string{"192.0.2.1"}, "192.0.2.1"},
		"forged behind a proxy":       {"10.0.0.1:5", []string{"1.1.1.1, 192.0.2.1"}, "192.0.2.1"},
		"forged in a line of its own": {"10.0.0.1:5", []string{"1.1.1.1", "192.0.2.1"}, "192.0.2.1"},
		"forged as one of ours":       {"10.0.0.1:5", []string{"10.9.9.9, 192.0.2.1, 10.0.0.2"}, "192.0.2.1"},
		"two proxies":                 {"[2001:db8::1]:5", []string{"192.0.2.1, 10.0.0.2"}, "192.0.2.1"},
		"not an address":              {"10.0.0.1:5", []string{"1.1.1.1, unknown"}, "10.0.0.1"},
		"an old address in a new one": {"[::ffff:10.0.0.1]:5", []string{"::ffff:192.0.2.1"}, "192.0.2.1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = k.peer
		for _, f := range k.forwarded {
			r.Header.Add("X-Forwarded-For", f)
		}
		if got := Address(r, ours...); got != netip.MustParseAddr(k.want) {
			t.Errorf("%s: got %s, want %s", name, got, k.want)
		}
	}
}

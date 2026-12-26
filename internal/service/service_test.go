package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Siddhesh-source/seki/internal/decision"
	"github.com/Siddhesh-source/seki/internal/policy"
	"github.com/Siddhesh-source/seki/internal/storage"
	"github.com/Siddhesh-source/seki/internal/testenv"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// dial serves s over gRPC, without a network.
func dial(t testing.TB, s *Service) *grpc.ClientConn {
	l := bufconn.Listen(1 << 20)
	g := grpc.NewServer(grpc.MaxRecvMsgSize(1<<20), grpc.InTapHandle(s.Tap))
	s.RegisterGRPC(g)
	go func() { _ = g.Serve(l) }() // ends with Stop
	t.Cleanup(g.Stop)
	c, err := grpc.NewClient("passthrough:///memory", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func with(t testing.TB, log *slog.Logger, releases map[string]*decision.Release) (*Service, string) {
	secret, hash := NewToken()
	clients, err := ParseClients([]byte(`{"clients":[{"name":"c","namespaces":["shop"],"tokens":[{"sha256":"`+hash+`"}]}]}`),
		func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	return New(releases, clients, NewTelemetry(log, TraceOptions{}), time.Second, 1000, 1), secret
}

// A bug answers INTERNAL, stops nothing else, and keeps what the caller sent
// out of the log.
func TestBug(t *testing.T) {
	var log bytes.Buffer
	s, token := with(t, slog.New(slog.NewJSONHandler(&log, nil)), map[string]*decision.Release{"shop": {}}) // no engine is a bug
	r := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(`{"descriptors":{"user":"alice"}}`))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.REST().ServeHTTP(w, r)
	var p restProblem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 500 || p.Code != Internal || p.Correlation == "" {
		t.Errorf("REST: got %d %+v %v", w.Code, p, err)
	}
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+token)
	_, err := pb.NewDecisionServiceClient(dial(t, s)).Decide(ctx, &pb.DecideRequest{Descriptors: map[string]string{"user": "alice"}})
	if status.Code(err) != codes.Internal {
		t.Errorf("gRPC: got %v", err)
	}
	if n := s.running.Load(); n != 0 {
		t.Errorf("%d places were not given back", n)
	}
	if strings.Count(log.String(), "INTERNAL") != 2 || strings.Contains(log.String(), "alice") || !strings.Contains(log.String(), p.Correlation) {
		t.Errorf("the log: %s", log.String())
	}
}

// A full node says so before it looks at the credential, and lets go of nothing
// that is under way.
func TestFullNodeRefusesAtTheDoor(t *testing.T) {
	s, _ := with(t, slog.New(slog.DiscardHandler), nil)
	conn := dial(t, s)
	ask := func() (int, restProblem, error) {
		w := httptest.NewRecorder()
		s.REST().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader("{")))
		var p restProblem
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		_, err := pb.NewDecisionServiceClient(conn).Decide(t.Context(), &pb.DecideRequest{})
		return w.Code, p, err
	}
	s.running.Store(s.most)
	code, p, err := ask()
	if code != 503 || p.Code != Overloaded {
		t.Errorf("REST: got %d %+v", code, p)
	}
	d := status.Convert(err).Details()
	if info, ok := append(d, nil)[0].(*errdetails.ErrorInfo); status.Code(err) != codes.ResourceExhausted || !ok || info.Reason != "OVERLOADED" {
		t.Errorf("gRPC: got %v with %v", err, d)
	}
	if n := s.running.Load(); n != s.most {
		t.Errorf("%d are under way, want %d", n, s.most)
	}
	s.running.Store(s.most - 1)
	if code, _, err := ask(); code != 401 || status.Code(err) != codes.Unauthenticated {
		t.Errorf("with room: got %d and %v", code, err)
	}
}

func TestLogStaysReadable(t *testing.T) {
	var l lines
	now := time.Unix(100, 0)
	written := 0
	for range 1000 {
		if _, ok := l.next(now); ok {
			written++
		}
	}
	left, ok := l.next(now.Add(time.Second))
	if written != 10 || !ok || left != 990 {
		t.Errorf("wrote %d lines, then %v with %d left out", written, ok, left)
	}
}

func TestDecidingLimit(t *testing.T) {
	limits := []decision.Limit{
		{Policy: "half", Allowed: true, Capacity: 10, Remaining: 5},
		{Policy: "tenth", Allowed: true, Capacity: 1000, Remaining: 100},
		{Policy: "short", Retry: time.Second}, {Policy: "long", Retry: time.Minute},
	}
	if l := deciding(decision.Decision{Allowed: true, Limits: limits[:2]}); l.Policy != "tenth" {
		t.Errorf("allowed: got %s", l.Policy)
	}
	if l := deciding(decision.Decision{Limits: limits}); l.Policy != "long" {
		t.Errorf("refused: got %s", l.Policy)
	}
	if ms := millis(time.Millisecond + 1); ms != 2 {
		t.Errorf("a wait is rounded to %d ms, which is too early", ms)
	}
}

// Without an order, the large item would sometimes win over those before it.
func TestBatchKeepsItsOrder(t *testing.T) {
	s, _ := real(t)
	c := &Client{Name: "c", Namespaces: []string{"shop"}}
	for i := range 50 {
		var qs []Question
		who := map[string]string{"t": fmt.Sprint("order", i)}
		for range 9 {
			qs = append(qs, Question{Descriptors: who, Cost: 10})
		}
		qs = append(qs, Question{Descriptors: who, Cost: 90})
		all, err := s.batch(t.Context(), arrive("test", trace.SpanContext{}), c, qs)
		if err != nil {
			t.Fatal(err)
		}
		for j, o := range all {
			if o.Err != nil || o.Decision.Allowed != (j < 9) {
				t.Fatalf("batch %d, item %d: %+v", i, j, o)
			}
			if j < 9 && o.Decision.Limits[0].Remaining/10 != int64(9-j) {
				t.Fatalf("batch %d, item %d was not number %d: %+v", i, j, j, o.Decision)
			}
		}
	}
}

// late is a context whose time is over, but whose timer has not fired yet.
type late struct{ context.Context }

func (late) Deadline() (time.Time, bool) { return time.Now().Add(-time.Millisecond), true }

// What was not tried has not counted, and says so.
func TestBatchOutOfTime(t *testing.T) {
	s, _ := real(t)
	c := &Client{Name: "c", Namespaces: []string{"shop"}}
	q := Question{Descriptors: map[string]string{"t": "late"}, Cost: 1}
	all, err := s.batch(late{t.Context()}, arrive("test", trace.SpanContext{}), c, []Question{q, q})
	if err != nil {
		t.Fatal(err)
	}
	for i, o := range all {
		if o.Err == nil || o.Err.Code != Deadline {
			t.Errorf("item %d: %+v", i, o)
		}
	}
}

// real is a service with a Redis.
func real(f testing.TB) (*Service, string) {
	b, err := storage.OpenRedis(f.Context(), storage.RedisOptions{Addrs: []string{testenv.Redis(f).Addr}, Pool: 8, Timeout: time.Second})
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { b.Close() })
	set, err := policy.Parse(strings.NewReader(`{"namespace":"shop","descriptors":{"a":{"type":"address"}},"policies":[
		{"id":"t","match":{"t":"*"},"algorithm":{"type":"gcra","limit":100,"window":"1m","burst":100},"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}},
		{"id":"a","match":{"a":"*"},"algorithm":{"type":"sliding_window_log","limit":100,"window":"1s"},"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}}]}`))
	if err != nil {
		f.Fatal(err)
	}
	c, problems := policy.Compile(set, decision.Offers(b), []byte("0123456789abcdef0123456789abcdef"))
	if len(problems) > 0 {
		f.Fatal(problems)
	}
	return with(f, slog.New(slog.DiscardHandler), map[string]*decision.Release{"shop": {Engine: decision.New(c, b)}})
}

func FuzzREST(f *testing.F) {
	s, token := real(f)
	h := s.REST()
	f.Add(false, `{"request_id":"x","namespace":"shop","descriptors":{"t":"1","a":"2001:db8::1"},"cost":3}`)
	f.Add(true, `{"items":[{"descriptors":{"t":"1"}},{"descriptors":{"t":"1"},"cost":-9223372036854775808}]}`)
	f.Add(false, `{"descriptors":{"a":"::ffff:1.2.3.4","t":"\ud800"},"cost":9223372036854775807}`)
	f.Fuzz(func(t *testing.T, batch bool, body string) {
		path := "/v1/decisions"
		if batch {
			path += ":batch"
		}
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK && w.Code != http.StatusBadRequest && w.Code != http.StatusForbidden && w.Code != http.StatusConflict {
			t.Errorf("%d %s", w.Code, w.Body)
		}
		if !json.Valid(w.Body.Bytes()) {
			t.Errorf("not JSON: %q", w.Body)
		}
	})
}

// raw sends bytes that need not be a message.
type raw struct{}

func (raw) Marshal(v any) ([]byte, error)      { return v.([]byte), nil }
func (raw) Unmarshal(b []byte, into any) error { *into.(*[]byte) = b; return nil }
func (raw) Name() string                       { return "proto" }

func FuzzGRPC(f *testing.F) {
	s, token := real(f)
	conn := dial(f, s)
	proto := encoding.GetCodecV2("proto")
	cost := int64(-1)
	for _, m := range []any{
		&pb.DecideRequest{RequestId: "x", Descriptors: map[string]string{"t": "1", "a": "192.0.2.1"}},
		&pb.DecideBatchRequest{Items: []*pb.DecideRequest{{Descriptors: map[string]string{"t": "1"}}, {Cost: &cost}, nil}},
	} {
		b, err := proto.Marshal(m)
		if err != nil {
			f.Fatal(err)
		}
		_, batch := m.(*pb.DecideBatchRequest)
		f.Add(batch, b.Materialize())
	}
	f.Fuzz(func(t *testing.T, batch bool, body []byte) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second) // a hang is a failure
		defer cancel()
		method := pb.DecisionService_Decide_FullMethodName
		if batch {
			method = pb.DecisionService_DecideBatch_FullMethodName
		}
		var out []byte
		err := conn.Invoke(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), method, body, &out, grpc.ForceCodec(raw{}))
		switch status.Code(err) {
		case codes.OK, codes.InvalidArgument, codes.PermissionDenied, codes.AlreadyExists:
		case codes.Internal: // bytes that are no message are refused by gRPC itself
			if !strings.Contains(err.Error(), "unmarshal") {
				t.Error(err)
			}
		default:
			t.Error(err)
		}
		if n := s.running.Load(); n != 0 {
			t.Errorf("%d places were not given back", n)
		}
	})
}

func TestExplain(t *testing.T) {
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if e := explain(over, errors.New("x")); e.Code != Deadline {
		t.Errorf("the caller is gone: %v", e)
	}
	if e := explain(t.Context(), context.DeadlineExceeded); e.Code != Unavailable {
		t.Errorf("our own limit passed, the caller waits: %v", e)
	}
}

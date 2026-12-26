package node_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/Siddhesh-source/seki/internal/testenv"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// A limit follows the signals of those who may send some, and of nobody else.
func TestAdaptivePolicy(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	s.write("shop.json", []byte(`{"namespace":"shop","policies":[{"id":"search","match":{"tenant":"*"},
		"algorithm":{"type":"token_bucket","limit":1000,"window":"1s","burst":1000},"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"},
		"adaptive":{"target":100,"floor":0.1,"default":0.5,"pause":"1s","stale":"3s"}}]}`))
	caller, token := client("caller", "shop")
	service, trusted := client("search", "shop")
	service["signals"] = true
	s.json("clients.json", object{"clients": []object{caller, service}})
	n := s.running()
	web := overREST(t, n, nil)
	web.check = follows(t, "openapi.yaml")
	conn, err := grpc.NewClient(n.GRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rpc := pb.NewSignalServiceClient(conn)

	limit := func() int64 {
		t.Helper()
		d, err := web.decide(t.Context(), token, question{Descriptors: map[string]string{"tenant": "a"}})
		if err != nil || !d.Allowed {
			t.Fatalf("got %+v %v", d, err)
		}
		return d.Limit
	}
	report := func(token string, value any) (share float64, code string) {
		t.Helper()
		var got struct{ Share float64 }
		bad, err := web.post(t.Context(), "/v1/signals", token, object{"policy_id": "search", "value": value}, &got)
		if err != nil {
			t.Fatal(err)
		}
		return got.Share, bad.Error
	}
	if got := limit(); got != 500 {
		t.Errorf("without signals the limit is %d", got)
	}
	if _, code := report(token, 1); code != "FORBIDDEN" {
		t.Errorf("a caller reports a signal: %q", code)
	}
	if _, code := report(trusted, -1); code != "INVALID_REQUEST" {
		t.Errorf("a negative signal: %q", code)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1)} {
		if _, err := rpc.ReportSignal(bearing(t.Context(), trusted), &pb.ReportSignalRequest{PolicyId: "search", Value: v}); err == nil {
			t.Errorf("a signal of %v was taken", v)
		}
	}
	var share float64
	for start := time.Now(); time.Since(start) < 2500*time.Millisecond; time.Sleep(50 * time.Millisecond) {
		var code string
		if share, code = report(trusted, 1000); code != "" {
			t.Fatal(code)
		}
	}
	r, err := rpc.ReportSignal(bearing(t.Context(), trusted), &pb.ReportSignalRequest{PolicyId: "search", Value: 1000})
	if err != nil || r.Share != share || math.Abs(share-.32) > .001 { // two steps down from a half
		t.Errorf("after 2.5s of bad signals: %v, then %v %v", share, r, err)
	}
	time.Sleep(700 * time.Millisecond)
	if got := limit(); got != 320 {
		t.Errorf("the limit is %d, want 320", got)
	}
	if !strings.Contains(metrics(t, n), `seki_adaptive_share{namespace="shop",policy="search"} 0.32`) {
		t.Error("the metrics do not show the share")
	}
	time.Sleep(3 * time.Second)
	if got := limit(); got != 500 {
		t.Errorf("after the last signal got old, the limit is %d", got)
	}
}

package node_test

import (
	"crypto/tls"
	"fmt"
	"testing"
	"time"

	limits "github.com/envoyproxy/go-control-plane/envoy/extensions/common/ratelimit/v3"
	envoy "github.com/envoyproxy/go-control-plane/envoy/service/ratelimit/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/Siddhesh-source/seki/internal/node"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// behindTLS starts a node that knows Envoy by its certificate.
func behindTLS(t *testing.T) (n *node.Node, ours *authority, cert, key []byte) {
	s := prepare(t, testenv.Redis(t).Addr)
	delete(s.config, "plaintext")
	s.config["tls"] = object{"certificate": "cert.pem", "key": "key.pem", "client_ca": "ca.pem"}
	ours = newAuthority(t)
	cert, key = ours.issue("", time.Now().Add(time.Hour))
	s.write("cert.pem", cert)
	s.write("key.pem", key)
	s.write("ca.pem", ours.pem())
	entry, _ := client("envoy", "shop")
	entry["certificates"] = []string{"spiffe://test/envoy"}
	s.json("clients.json", object{"clients": []object{entry}})
	cert, key = ours.issue("spiffe://test/envoy", time.Now().Add(time.Hour))
	return s.running(), ours, cert, key
}

func TestEnvoyFields(t *testing.T) {
	n, ours, cert, key := behindTLS(t)
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(n.GRPC, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: ours.pool(), Certificates: []tls.Certificate{pair}})))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	of := func(cost uint64, pairs ...string) *limits.RateLimitDescriptor {
		d := &limits.RateLimitDescriptor{}
		for i := 0; i < len(pairs); i += 2 {
			d.Entries = append(d.Entries, &limits.RateLimitDescriptor_Entry{Key: pairs[i], Value: pairs[i+1]})
		}
		if cost > 0 {
			d.HitsAddend = wrapperspb.UInt64(cost)
		}
		return d
	}
	own, back := of(0, "tenant", "x"), of(0, "tenant", "x")
	own.Limit, back.IsNegativeHits = &limits.RateLimitDescriptor_RateLimitOverride{RequestsPerUnit: 1000}, true
	const ok, over = envoy.RateLimitResponse_OK, envoy.RateLimitResponse_OVER_LIMIT
	for _, k := range []struct {
		name, domain string
		hits         uint32
		descriptors  []*limits.RateLimitDescriptor
		want         []envoy.RateLimitResponse_Code // of the whole, and of each
		failed       string
	}{
		{"the weight of the request", "shop", 9, []*limits.RateLimitDescriptor{of(0, "tenant", "x")}, []envoy.RateLimitResponse_Code{ok, ok}, ""},
		{"a weight of its own goes first", "shop", 9, []*limits.RateLimitDescriptor{of(1, "tenant", "x")}, []envoy.RateLimitResponse_Code{ok, ok}, ""},
		{"one over its limit refuses all", "shop", 0, []*limits.RateLimitDescriptor{of(0, "tenant", "y"), of(0, "tenant", "x")}, []envoy.RateLimitResponse_Code{over, ok, over}, ""},
		{"a refusal goes before an error", "shop", 0, []*limits.RateLimitDescriptor{of(1<<63, "tenant", "y"), of(0, "tenant", "x")}, []envoy.RateLimitResponse_Code{over, envoy.RateLimitResponse_UNKNOWN, over}, ""},
		{"a weight too large", "shop", 0, []*limits.RateLimitDescriptor{of(1<<63, "tenant", "y")}, nil, "INVALID_REQUEST"},
		{"a limit of its own", "shop", 0, []*limits.RateLimitDescriptor{own}, nil, "INVALID_REQUEST"},
		{"hits given back", "shop", 0, []*limits.RateLimitDescriptor{back}, nil, "INVALID_REQUEST"},
		{"the same key twice", "shop", 0, []*limits.RateLimitDescriptor{of(0, "tenant", "x", "tenant", "y")}, nil, "INVALID_REQUEST"},
		{"no descriptor", "shop", 0, nil, nil, "INVALID_REQUEST"},
		{"no domain", "", 0, []*limits.RateLimitDescriptor{of(0, "tenant", "x")}, nil, "INVALID_REQUEST"},
		{"the domain of somebody else", "vault", 0, []*limits.RateLimitDescriptor{of(0, "tenant", "x")}, nil, "FORBIDDEN"},
	} {
		got, err := envoy.NewRateLimitServiceClient(conn).ShouldRateLimit(t.Context(), &envoy.RateLimitRequest{Domain: k.domain, HitsAddend: k.hits, Descriptors: k.descriptors})
		if err != nil {
			if r, bad := failure(err); bad != nil || r.Error != k.failed {
				t.Errorf("%s: got %v, want %q", k.name, err, k.failed)
			}
			continue
		}
		codes := []envoy.RateLimitResponse_Code{got.OverallCode}
		for _, s := range got.Statuses {
			codes = append(codes, s.Code)
		}
		if fmt.Sprint(codes) != fmt.Sprint(k.want) {
			t.Errorf("%s: got %v, want %v", k.name, codes, k.want)
		}
	}
}

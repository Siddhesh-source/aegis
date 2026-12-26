package node_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// One listener, and two routes with the same nested descriptor. A request to
// /heavy has the weight 2, which
// Envoy only knows in the settings of its filter.
const envoyConfig = `
static_resources:
  listeners:
  - address: {socket_address: {address: 127.0.0.1, port_value: %s}}
    filter_chains:
    - filters:
      - name: http
        typed_config:
          "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
          stat_prefix: test
          route_config:
            virtual_hosts:
            - name: all
              domains: ["*"]
              routes:
              - match: {prefix: /heavy}
                route: {cluster: app}
                typed_per_filter_config:
                  limit:
                    "@type": type.googleapis.com/envoy.extensions.filters.http.ratelimit.v3.RateLimitPerRoute
                    rate_limits: [{actions: &nested [{request_headers: {header_name: x-tenant, descriptor_key: tenant}}, {request_headers: {header_name: x-user, descriptor_key: user}}, {generic_key: {descriptor_key: endpoint, descriptor_value: login}}], hits_addend: {number: 2}}]
              - match: {prefix: /}
                route: {cluster: app, rate_limits: [{actions: *nested}]}
          http_filters:
          - name: limit
            typed_config:
              "@type": type.googleapis.com/envoy.extensions.filters.http.ratelimit.v3.RateLimit
              domain: shop
              failure_mode_deny: true
              timeout: 2s
              rate_limit_service: {transport_api_version: V3, grpc_service: {envoy_grpc: {cluster_name: seki}}}
          - name: router
            typed_config: {"@type": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router}
  clusters:
  - name: app
    load_assignment: {cluster_name: app, endpoints: [{lb_endpoints: [{endpoint: {address: {socket_address: {address: 127.0.0.1, port_value: %s}}}}]}]}
  - name: seki
    typed_extension_protocol_options:
      envoy.extensions.upstreams.http.v3.HttpProtocolOptions: {"@type": type.googleapis.com/envoy.extensions.upstreams.http.v3.HttpProtocolOptions, explicit_http_config: {http2_protocol_options: {}}}
    load_assignment: {cluster_name: seki, endpoints: [{lb_endpoints: [{endpoint: {address: {socket_address: {address: 127.0.0.1, port_value: %s}}}}]}]}
    transport_socket:
      name: tls
      typed_config:
        "@type": type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext
        common_tls_context:
          tls_certificates: [{certificate_chain: {inline_string: %s}, private_key: {inline_string: %s}}]
          validation_context: {trusted_ca: {inline_string: %s}}
`

func portOf(addr string) string { return addr[strings.LastIndexByte(addr, ':')+1:] }

// A real Envoy enforces a limit through Seki.
func TestRealEnvoy(t *testing.T) {
	n, ours, cert, key := behindTLS(t)
	var served atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) }))
	defer app.Close()
	quote := func(b []byte) string { text, _ := json.Marshal(string(b)); return string(text) }
	addr := testenv.Envoy(t, func(port string) string {
		return fmt.Sprintf(envoyConfig, port, portOf(app.Listener.Addr().String()), portOf(n.GRPC), quote(cert), quote(key), quote(ours.pem()))
	})
	for i, k := range []struct {
		path, user string
		want       int
	}{{"/heavy", "a", 200}, {"/login", "a", 200}, {"/login", "a", 429}, {"/heavy", "b", 200}, {"/heavy", "b", 429}, {"/login", "b", 200}} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+k.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Tenant", "envoy")
		req.Header.Set("X-User", k.user)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		if resp.StatusCode != k.want || (wait > 0) != (k.want == 429) || (resp.Header.Get("Cache-Control") == "no-store") != (k.want == 429) {
			t.Errorf("request %d got %d %v, want %d", i, resp.StatusCode, resp.Header, k.want)
		}
	}
	if served.Load() != 4 {
		t.Errorf("%d requests came through, want 4", served.Load())
	}
}

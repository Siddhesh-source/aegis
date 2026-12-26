package node_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Siddhesh-source/seki/internal/node"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Scenario A02: one limit for all nodes, also while one more joins.
func TestNodesShareOneLimit(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	token := s.one()
	var nodes []asker
	for i := range 3 {
		n := s.running()
		if i%2 == 0 {
			nodes = append(nodes, overREST(t, n, nil))
		} else {
			nodes = append(nodes, overGRPC(t, n, nil))
		}
	}
	const limit, asked, workers = 1000, 3000, 30
	var admitted, next atomic.Int64
	var joined atomic.Pointer[asker]
	half := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				i := next.Add(1)
				if i > asked {
					return
				}
				if i == limit/2 {
					close(half)
				}
				to := nodes[i%3]
				if extra := joined.Load(); extra != nil && i%4 == 3 {
					to = *extra
				}
				d, err := to.decide(t.Context(), token, question{Descriptors: map[string]string{"tenant": "large"}})
				if err != nil || d.Error != "" {
					t.Errorf("got %+v %v", d, err)
					return
				}
				if d.Allowed {
					admitted.Add(1)
				}
			}
		})
	}
	<-half // of the limit is used
	var fourth asker = overGRPC(t, s.running(), nil)
	joined.Store(&fourth)
	wg.Wait()
	if n := admitted.Load(); n != limit {
		t.Errorf("four nodes admitted %d, want exactly %d", n, limit)
	}
	if d, err := fourth.decide(t.Context(), token, question{Descriptors: map[string]string{"tenant": "large"}}); err != nil || d.Allowed || d.Reason != "QUOTA_EXCEEDED" {
		t.Errorf("the new node does not know the limit: %+v %v", d, err)
	}
}

// Threat M1: a credential for one namespace reaches nothing of another, by any
// operation.
func TestNamespacesAreSeparate(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	mine, shop := client("checkout", "shop")
	theirs, vault := client("bank", "vault")
	s.json("clients.json", object{"clients": []object{mine, theirs}})
	n := s.running()
	for name, over := range map[string]asker{"REST": overREST(t, n, nil), "gRPC": overGRPC(t, n, nil)} {
		t.Run(name, func(t *testing.T) {
			single := func(token string, q question) reply {
				t.Helper()
				d, err := over.decide(t.Context(), token, q)
				if err != nil {
					t.Fatal(err)
				}
				return d
			}
			batched := func(token string, q question) reply {
				t.Helper()
				all, failed, err := over.batch(t.Context(), token, []question{q})
				if err != nil || failed.Error != "" {
					t.Fatal(failed, err)
				}
				return all[0]
			}
			for operation, ask := range map[string]func(string, question) reply{"decide": single, "batch": batched} {
				tenant := map[string]string{"tenant": name + operation}
				q := question{ID: "same-" + name + operation, Descriptors: tenant}
				if d := ask(vault, q); !d.Allowed || d.Remaining != 1 {
					t.Fatalf("%s: got %+v", operation, d)
				}
				// The same names and the same request ID, in another namespace.
				if d := ask(shop, q); !d.Allowed || d.Remaining != 9 {
					t.Errorf("%s: shop sees what vault has counted: %+v", operation, d)
				}
				existing := ask(shop, question{Namespace: "vault", Descriptors: tenant})
				missing := ask(shop, question{Namespace: "nowhere", Descriptors: tenant})
				if existing.Error != "FORBIDDEN" || existing.Text != missing.Text || missing.Error != "FORBIDDEN" {
					t.Errorf("%s: %+v and %+v tell which namespaces exist", operation, existing, missing)
				}
				if d := ask(vault, question{Descriptors: tenant}); !d.Allowed || d.Remaining != 0 {
					t.Errorf("%s: vault has lost quota to others: %+v", operation, d)
				}
			}
		})
	}
}

// constantly asks until stopped, and reports every request that failed.
func constantly(t *testing.T, workers int, ask func(i int64) error) (stop func() int64) {
	var next atomic.Int64
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				if err := ask(next.Add(1)); err != nil {
					t.Errorf("a request failed: %v", err)
					return
				}
			}
		})
	}
	return func() int64 { close(done); wg.Wait(); return next.Load() }
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited too long until %s", what)
		}
	}
}

// Tokens, the certificate of the server and the CA of the clients are all
// replaced while requests are running.
func TestRotationUnderLoad(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	delete(s.config, "plaintext")
	s.config["tls"] = object{"certificate": "cert.pem", "key": "key.pem", "client_ca": "ca.pem"}
	servers, before, after := newAuthority(t), newAuthority(t), newAuthority(t)
	end := time.Now().Add(time.Hour)
	serve := func() {
		cert, key := servers.issue("", end)
		s.write("key.pem", key) // the pair does not match for a moment, and the node keeps the old one
		s.write("cert.pem", cert)
	}
	serve()
	s.write("ca.pem", before.pem())
	const name = "spiffe://test/checkout"
	entry, old := client("checkout", "shop")
	entry["certificates"] = []string{name}
	s.json("clients.json", object{"clients": []object{entry}})
	n := s.running()

	with := func(a *authority) *tls.Config {
		c := &tls.Config{RootCAs: servers.pool()}
		if a != nil {
			cert, key := a.issue(name, end)
			pair, err := tls.X509KeyPair(cert, key)
			if err != nil {
				t.Fatal(err)
			}
			c.Certificates = []tls.Certificate{pair}
		}
		return c
	}
	q := question{Descriptors: map[string]string{"tenant": "large"}}
	works := func(over asker, token string) error {
		d, err := over.decide(t.Context(), token, q)
		if err == nil && d.Error != "" {
			err = errors.New(d.Error + ": " + d.Text)
		}
		return err
	}
	var token atomic.Pointer[string]
	token.Store(&old)
	var identity atomic.Pointer[[2]asker]
	identity.Store(&[2]asker{overREST(t, n, with(before)), overGRPC(t, n, with(before))})
	byToken := [2]asker{overREST(t, n, with(nil)), overGRPC(t, n, with(nil))}
	stop := constantly(t, 8, func(i int64) error {
		if i%4 < 2 {
			return works(byToken[i%2], *token.Load())
		}
		return works(identity.Load()[i%2], "")
	})

	// 1. The client has two tokens, moves over, and loses the old one.
	both, fresh := client("checkout", "shop")
	both["certificates"] = []string{name}
	hashes := both["tokens"].([]object)
	both["tokens"] = append(hashes, entry["tokens"].([]object)...)
	s.json("clients.json", object{"clients": []object{both}})
	until(t, "the new token works", func() bool { return works(byToken[0], fresh) == nil })
	token.Store(&fresh)
	// Requests with the old token may still be under way. They end within the
	// timeout of a decision, long before the node looks at its files again.
	time.Sleep(200 * time.Millisecond)
	both["tokens"] = hashes
	s.json("clients.json", object{"clients": []object{both}})
	until(t, "the old token is refused", func() bool { return works(byToken[1], old) != nil })

	// 2. The server shows a new certificate.
	shown := func() string {
		c, err := tls.Dial("tcp", n.REST, with(nil))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.ConnectionState().PeerCertificates[0].SerialNumber.String()
	}
	first := shown()
	serve()
	until(t, "the new certificate is shown", func() bool { return shown() != first })

	// 3. Both CAs count, the client moves over, and the old CA goes.
	s.write("ca.pem", append(before.pem(), after.pem()...))
	until(t, "the new CA counts", func() bool { return works(overREST(t, n, with(after)), "") == nil })
	identity.Store(&[2]asker{overREST(t, n, with(after)), overGRPC(t, n, with(after))})
	s.write("ca.pem", after.pem())
	until(t, "the old CA is refused", func() bool { return works(overREST(t, n, with(before)), "") != nil })

	if n := stop(); n < 100 {
		t.Errorf("only %d requests, so this shows little", n)
	}
	if err := works(byToken[0], old); err == nil || !strings.HasPrefix(err.Error(), "UNAUTHENTICATED") {
		t.Errorf("the old token: %v", err)
	}
}

func TestWhoGetsIn(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	delete(s.config, "plaintext")
	s.config["tls"] = object{"certificate": "cert.pem", "key": "key.pem", "client_ca": "ca.pem"}
	ours, strangers := newAuthority(t), newAuthority(t)
	hour := time.Now().Add(time.Hour)
	cert, key := ours.issue("", hour)
	s.write("cert.pem", cert)
	s.write("key.pem", key)
	s.write("ca.pem", ours.pem())
	entry, good := client("checkout", "shop")
	entry["certificates"] = []string{"spiffe://test/checkout"}
	old, expired := client("old", "shop")
	old["tokens"].([]object)[0]["expires"] = time.Now().Add(-time.Second)
	s.json("clients.json", object{"clients": []object{entry, old}})
	n := s.running()
	const in, out, closed = "", "UNAUTHENTICATED", "no connection"
	for _, k := range []struct {
		name, token, uri string
		by               *authority
		end              time.Time
		want             string
	}{
		{"a token", good, "", nil, hour, in},
		{"a certificate", "", "spiffe://test/checkout", ours, hour, in},
		{"nothing", "", "", nil, hour, out},
		{"a token that has ended", expired, "", nil, hour, out},
		{"a wrong token is not saved by a certificate", good + "x", "spiffe://test/checkout", ours, hour, out},
		{"a certificate of somebody else", "", "spiffe://test/other", ours, hour, out},
		{"a certificate of a strange CA", "", "spiffe://test/checkout", strangers, hour, closed},
		{"a certificate that has ended", "", "spiffe://test/checkout", ours, time.Now().Add(-time.Minute), closed},
	} {
		c := &tls.Config{RootCAs: ours.pool()}
		if k.by != nil {
			cert, key := k.by.issue(k.uri, k.end)
			pair, err := tls.X509KeyPair(cert, key)
			if err != nil {
				t.Fatal(err)
			}
			c.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &pair, nil }
		}
		for name, over := range map[string]asker{"REST": overREST(t, n, c), "gRPC": overGRPC(t, n, c), "Go": overSDK{t, n.GRPC, c}} {
			d, err := over.decide(t.Context(), k.token, question{})
			got := d.Error
			if err != nil {
				got = closed
			}
			if got != k.want {
				t.Errorf("%s over %s: got %q %v, want %q", k.name, name, got, err, k.want)
			}
		}
	}
}

// A connection can outlive the certificate that opened it.
func TestCertificateEndsDuringAConnection(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	delete(s.config, "plaintext")
	s.config["tls"] = object{"certificate": "cert.pem", "key": "key.pem", "client_ca": "ca.pem", "require_client_cert": true}
	a := newAuthority(t)
	cert, key := a.issue("", time.Now().Add(time.Hour))
	s.write("cert.pem", cert)
	s.write("key.pem", key)
	s.write("ca.pem", a.pem())
	s.json("clients.json", object{"clients": []object{{"name": "c", "namespaces": []string{"shop"}, "certificates": []string{"spiffe://test/c"}}}})
	n := s.running()
	cert, key = a.issue("spiffe://test/c", time.Now().Add(3*time.Second))
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	over := overGRPC(t, n, &tls.Config{RootCAs: a.pool(), Certificates: []tls.Certificate{pair}})
	if d, err := over.decide(t.Context(), "", question{}); err != nil || d.Error != "" {
		t.Fatalf("got %+v %v", d, err)
	}
	until(t, "the certificate no longer counts", func() bool {
		d, err := over.decide(t.Context(), "", question{})
		if err != nil {
			t.Fatal(err) // the connection has to stay
		}
		return d.Error == "UNAUTHENTICATED"
	})
	if d, err := overREST(t, n, &tls.Config{RootCAs: a.pool()}).decide(t.Context(), "", question{}); err == nil {
		t.Errorf("a certificate is required, but got %+v", d)
	}
}

// One of two nodes is replaced again and again. Whoever gets no answer asks
// the other node, with the same request ID. In the end, everything has counted
// exactly once, so nothing that was accepted was lost.
func TestRestartUnderLoad(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	s.config["drain"] = "300ms"
	token := s.one()
	steady := s.running()
	type pair struct {
		node *node.Node
		over [2]asker
	}
	open := func() *pair {
		n := s.start()
		return &pair{n, [2]asker{overREST(t, n, nil), overGRPC(t, n, nil)}}
	}
	other := [2]asker{overREST(t, steady, nil), overGRPC(t, steady, nil)}
	var current atomic.Pointer[pair]
	current.Store(open())
	var admitted, unanswered, asked atomic.Int64
	stop := constantly(t, 16, func(i int64) error {
		asked.Add(1)
		q := question{ID: fmt.Sprint("r", i), Descriptors: map[string]string{"tenant": fmt.Sprint("t", i%500)}}
		d, err := current.Load().over[i%2].decide(t.Context(), token, q)
		if err != nil { // the connection was closed before the node took the request
			unanswered.Add(1)
			d, err = other[i%2].decide(t.Context(), token, q)
		}
		if err == nil && d.Error != "" {
			err = errors.New(d.Error)
		}
		if err == nil && d.Allowed {
			admitted.Add(1)
		}
		return err
	})
	for i := range int64(5) {
		// Each node has work to do before it goes, however slow the machine is.
		until(t, "the node is busy", func() bool { return asked.Load() >= 300*(i+1) || t.Failed() })
		before, after := current.Load().node, open()
		current.Store(after)
		if err := before.Stop(); err != nil {
			t.Errorf("stop: %v", err)
		}
	}
	stop()
	if err := current.Load().node.Stop(); err != nil {
		t.Error(err)
	}
	t.Logf("%d requests, %d of them asked a second node", asked.Load(), unanswered.Load())
	if asked.Load() < 1000 {
		t.Errorf("only %d requests, so this shows little", asked.Load())
	}
	// What is left of each limit shows how much has counted.
	var counted int64
	for i := range 500 {
		d, err := other[0].decide(t.Context(), token, question{Descriptors: map[string]string{"tenant": fmt.Sprint("t", i)}})
		if err != nil {
			t.Fatal(err)
		}
		if counted += 10 - d.Remaining; d.Allowed {
			counted--
		}
	}
	if counted != admitted.Load() {
		t.Errorf("callers were let in %d times, but %d were counted", admitted.Load(), counted)
	}
}

// A request that was accepted is answered, even if it takes long.
func TestStopWaitsForRequests(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	token := s.one()
	for i, name := range []string{"REST", "gRPC"} {
		n := s.start()
		over := []asker{overREST(t, n, nil), overGRPC(t, n, nil)}[i]
		// Connects, and Redis learns the script: both would take a second later.
		if _, err := over.decide(t.Context(), token, question{Descriptors: map[string]string{"tenant": "large"}}); err != nil {
			t.Fatal(err)
		}
		b.Slow(t, 700*time.Millisecond)
		answered := make(chan error, 1)
		go func() {
			d, err := over.decide(context.WithoutCancel(t.Context()), token, question{Descriptors: map[string]string{"tenant": "large"}})
			if err == nil && !d.Allowed {
				err = fmt.Errorf("got %+v", d)
			}
			answered <- err
		}()
		until(t, "the request is at Redis", func() bool { return strings.Contains(metrics(t, n), "seki_running_decisions 1") })
		if err := n.Stop(); err != nil {
			t.Error(err)
		}
		if err := <-answered; err != nil {
			t.Errorf("%s: %v", name, err)
		}
		b.Slow(t, 0)
	}
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func metrics(t *testing.T, n *node.Node) string {
	t.Helper()
	_, text := get(t, "http://"+n.Admin+"/metrics")
	return text
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *buffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

// kept still has its spans after the node has stopped.
type kept struct{ *tracetest.InMemoryExporter }

func (kept) Shutdown(context.Context) error { return nil }

// Threat M10: operators see what happens, but not who does it.
func TestNothingLeaks(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	log, spans := &buffer{}, kept{tracetest.NewInMemoryExporter()}
	s.log, s.traces = log, spans
	s.config["traces"] = object{"endpoint": "unused:1", "share": 1, "slow": "1s"}
	token := s.one()
	n := s.start()
	const person, id, address, madeUp = "alice@example.com", "order-4711", "198.51.100.7", "made-up-name"
	questions := []question{
		{ID: id, Descriptors: map[string]string{"tenant": person, "user": person, "endpoint": "login"}},
		{ID: id, Descriptors: map[string]string{"tenant": person, "user": person}}, // conflict
		{Descriptors: map[string]string{"address": address}},
		{Descriptors: map[string]string{"address": person}}, // not an address
		{Descriptors: map[string]string{madeUp: strings.Repeat(person, 50)}},
		{Namespace: madeUp, Descriptors: map[string]string{"tenant": person}},
	}
	var refused []string
	ask := func() {
		for _, over := range []asker{overREST(t, n, nil), overGRPC(t, n, nil)} {
			for _, q := range questions {
				d, err := over.decide(t.Context(), token, q)
				if err != nil {
					t.Fatal(err)
				}
				refused = append(refused, d.Text)
			}
			if _, _, err := over.batch(t.Context(), token, questions); err != nil {
				t.Fatal(err)
			}
			if d, err := over.decide(t.Context(), token+"0", questions[0]); err != nil || d.Error != "UNAUTHENTICATED" {
				t.Fatal(d, err)
			}
		}
	}
	ask()
	b.Cut(t)
	ask()
	b.Join(t)
	seen := metrics(t, n)
	if err := n.Stop(); err != nil {
		t.Fatal(err)
	}
	traces, err := json.Marshal(spans.GetSpans())
	if err != nil {
		t.Fatal(err)
	}
	for place, text := range map[string]string{"log": log.String(), "metrics": seen, "traces": string(traces)} {
		if len(text) < 500 || !strings.Contains(text, "UNAVAILABLE") {
			t.Errorf("the %s hold too little for this test to mean anything:\n%s", place, text)
		}
		for what, secret := range map[string]string{"a person": person, "a request ID": id, "an address": address, "a made-up name": madeUp,
			"a token": token[8:], "a key": "seki:{", "the secret of the keys": "0123456789abcdef"} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s hold %s", place, what)
			}
		}
	}
	for _, text := range refused {
		if strings.Contains(text, person) || strings.Contains(text, address) {
			t.Errorf("an error repeats what it was sent: %s", text)
		}
	}
}

func TestHealth(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	s.config["drain"] = "1s"
	s.one()
	n := s.start()
	for _, path := range []string{"/healthz", "/readyz"} {
		if code, _ := get(t, "http://"+n.Admin+path); code != http.StatusNoContent {
			t.Errorf("%s: %d", path, code)
		}
	}
	stopped := make(chan error, 1)
	go func() { stopped <- n.Stop() }()
	until(t, "the node says that it is leaving", func() bool {
		code, _ := get(t, "http://"+n.Admin+"/readyz")
		return code == http.StatusServiceUnavailable
	})
	if code, _ := get(t, "http://"+n.Admin+"/healthz"); code != http.StatusNoContent {
		t.Errorf("a node that is leaving is not broken: %d", code)
	}
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}

// A node with a mistake in its files does not start.
func TestBadConfiguration(t *testing.T) {
	redis := testenv.Redis(t).Addr
	for name, change := range map[string]func(*setup){
		"no TLS and nothing said": func(s *setup) { delete(s.config, "plaintext") },
		"a misspelt field":        func(s *setup) { s.config["time_out"] = "1s" },
		"no backend":              func(s *setup) { delete(s.config, "redis") },
		"a weak secret":           func(s *setup) { s.write("key", []byte("short")) },
		"an unknown namespace": func(s *setup) {
			c, _ := client("x", "nowhere")
			s.json("clients.json", object{"clients": []object{c}})
		},
		"a token that is not a hash": func(s *setup) {
			s.json("clients.json", object{"clients": []object{{"name": "x", "namespaces": []string{"shop"}, "tokens": []object{{"sha256": "secret"}}}}})
		},
		"one token for two clients": func(s *setup) {
			a, _ := client("a", "shop")
			b, _ := client("b", "shop")
			b["tokens"] = a["tokens"]
			s.json("clients.json", object{"clients": []object{a, b}})
		},
		"one namespace twice": func(s *setup) { s.config["policies"] = []string{"shop.json", "shop.json"} },
		"a policy that no backend can keep": func(s *setup) {
			s.write("shop.json", []byte(`{"namespace":"shop","policies":[{"id":"p","match":{"a":"*"},"algorithm":{"type":"fixed_window","limit":1,"window":"1s"},
				"profile":"strict","accounting":"atomic","on_failure":{"mode":"closed"}}]}`))
		},
	} {
		s := prepare(t, redis)
		s.one()
		change(s)
		if n, err := s.try(); err == nil {
			t.Errorf("%s: the node has started, and stopped with %v", name, n.Stop())
		}
	}
}

// A bad file never replaces a good one.
func TestBadClientsAreNotLoaded(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	log := &buffer{}
	s.log = log
	token := s.one()
	n := s.running()
	s.write("clients.json", []byte(`{"clients": [`))
	until(t, "the node has seen the file", func() bool { return strings.Contains(log.String(), "kept the old files") })
	if d, err := overREST(t, n, nil).decide(t.Context(), token, question{}); err != nil || !d.Allowed {
		t.Errorf("got %+v %v", d, err)
	}
}

// The example of the README, with its credential and its limits.
func TestExample(t *testing.T) {
	c, err := node.ReadConfig("../../examples/dev/seki.json")
	if err != nil {
		t.Fatal(err)
	}
	c.Redis.Addresses = []string{testenv.Redis(t).Addr}
	c.Listen.REST, c.Listen.GRPC, c.Listen.Admin = "127.0.0.1:0", "127.0.0.1:0", "127.0.0.1:0"
	n, err := node.Start(t.Context(), c, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	q := question{Descriptors: map[string]string{"tenant": "t-7", "user": "u-42", "endpoint": "login"}}
	for i := range 4 {
		d, err := overREST(t, n, nil).decide(t.Context(), "seki_example", q)
		if err != nil || d.Error != "" || d.Allowed != (i < 3) {
			t.Errorf("answer %d: %+v %v", i+1, d, err)
		}
	}
	if err := n.Stop(); err != nil {
		t.Error(err)
	}
}

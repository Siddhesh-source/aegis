package node_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	sdk "go.opentelemetry.io/otel/sdk/trace"

	"github.com/Siddhesh-source/seki/internal/node"
	"github.com/Siddhesh-source/seki/internal/service"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

type object = map[string]any

// setup is a folder with the files of a node.
type setup struct {
	t      *testing.T
	folder string
	config object
	log    io.Writer
	traces sdk.SpanExporter
}

// prepare writes files for a node with the two namespaces of api/contract.
func prepare(t *testing.T, redis string) *setup {
	t.Helper()
	s := &setup{t: t, folder: t.TempDir(), log: io.Discard}
	for _, name := range []string{"shop.json", "vault.json"} {
		text, err := os.ReadFile("../../api/contract/" + name)
		if err != nil {
			t.Fatal(err)
		}
		s.write(name, text)
	}
	s.write("key", []byte("0123456789abcdef0123456789abcdef\n"))
	s.config = object{
		"listen":    object{"rest": "127.0.0.1:0", "grpc": "127.0.0.1:0", "admin": "127.0.0.1:0"},
		"plaintext": true, "redis": object{"addresses": []string{redis}, "pool": 64, "timeout": "1s"},
		"key_secret_file": "key", "clients": "clients.json", "policies": []string{"shop.json", "vault.json"},
		"timeout": "2s", "drain": "0s",
	}
	return s
}

// write replaces a file at once, as a rotation should.
func (s *setup) write(name string, text []byte) {
	s.t.Helper()
	path := filepath.Join(s.folder, name)
	if err := errors.Join(os.WriteFile(path+".new", text, 0o600), os.Rename(path+".new", path)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *setup) json(name string, v any) {
	s.t.Helper()
	text, err := json.Marshal(v)
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(name, text)
}

// client is an entry of the file of clients, and its token.
func client(name string, namespaces ...string) (object, string) {
	secret, hash := service.NewToken()
	return object{"name": name, "namespaces": namespaces, "tokens": []object{{"sha256": hash}}}, secret
}

// one gives the node a single client, for shop, and returns its token.
func (s *setup) one() string {
	entry, token := client("checkout", "shop")
	s.json("clients.json", object{"clients": []object{entry}})
	return token
}

func (s *setup) start() *node.Node {
	s.t.Helper()
	n, err := s.try()
	if err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *setup) try() (*node.Node, error) {
	s.t.Helper()
	s.json("config.json", s.config)
	c, err := node.ReadConfig(filepath.Join(s.folder, "config.json"))
	if err != nil {
		return nil, err
	}
	return node.Start(s.t.Context(), c, slog.New(slog.NewJSONHandler(s.log, nil)), s.traces)
}

// running starts a node that stops with the test.
func (s *setup) running() *node.Node {
	n := s.start()
	s.t.Cleanup(func() {
		if err := n.Stop(); err != nil {
			s.t.Error(err)
		}
	})
	return n
}

// question is one item in JSON, as REST has it.
type question struct {
	ID          string            `json:"request_id,omitempty"`
	Namespace   string            `json:"namespace,omitempty"`
	Descriptors map[string]string `json:"descriptors,omitempty"`
	Cost        *int64            `json:"cost,omitempty"`
}

// reply is what both interfaces say, in one form.
type reply struct {
	Allowed   bool    `json:"allowed"`
	Reason    string  `json:"reason"`
	Policy    string  `json:"policy_id"`
	Version   int64   `json:"policy_version"`
	Limit     int64   `json:"limit"`
	Remaining int64   `json:"remaining"`
	Retry     int64   `json:"retry_after_ms"`
	Limits    []limit `json:"limits"`
	Degraded  bool    `json:"degraded"`
	Error     string  `json:"-"`
	Text      string  `json:"-"`
}

type limit struct {
	Policy    string `json:"policy_id"`
	Rule      string `json:"rule"`
	Allowed   bool   `json:"allowed"`
	Limit     int64  `json:"limit"`
	Remaining int64  `json:"remaining"`
	Retry     int64  `json:"retry_after_ms"`
	Reset     int64  `json:"reset_after_ms"`
	Degraded  bool   `json:"degraded"`
}

// asker is one interface of a node. An error means that there was no answer.
type asker interface {
	decide(ctx context.Context, token string, q question) (reply, error)
	batch(ctx context.Context, token string, qs []question) ([]reply, reply, error)
}

type rest struct {
	base   string
	client *http.Client
	check  func(r *http.Request, sent []byte, status int, header http.Header, body []byte)
}

func overREST(t *testing.T, n *node.Node, c *tls.Config) *rest {
	tr := &http.Transport{MaxIdleConnsPerHost: 64, TLSClientConfig: c, ForceAttemptHTTP2: true}
	t.Cleanup(tr.CloseIdleConnections)
	scheme := "http://"
	if c != nil {
		scheme = "https://"
	}
	return &rest{base: scheme + n.REST, client: &http.Client{Transport: tr}}
}

func (r *rest) post(ctx context.Context, path, token string, body, into any) (reply, error) {
	text, err := json.Marshal(body)
	if err != nil {
		return reply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.base+path, bytes.NewReader(text))
	if err != nil {
		return reply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		return reply{}, err
	}
	if r.check != nil {
		r.check(req, text, resp.StatusCode, resp.Header, got)
	}
	if resp.StatusCode == http.StatusOK {
		return reply{}, json.Unmarshal(got, into)
	}
	var p struct{ Code, Detail string }
	if err := json.Unmarshal(got, &p); err != nil {
		return reply{}, fmt.Errorf("status %d: %w", resp.StatusCode, err)
	}
	return reply{Error: p.Code, Text: p.Detail}, nil
}

func (r *rest) decide(ctx context.Context, token string, q question) (reply, error) {
	var d reply
	failed, err := r.post(ctx, "/v1/decisions", token, q, &d)
	if err != nil || failed.Error != "" {
		return failed, err
	}
	return d, nil
}

func (r *rest) batch(ctx context.Context, token string, qs []question) ([]reply, reply, error) {
	var out struct {
		Results []struct {
			Decision *reply
			Error    *struct{ Code, Message string }
		}
	}
	failed, err := r.post(ctx, "/v1/decisions:batch", token, object{"items": qs}, &out)
	if err != nil || failed.Error != "" {
		return nil, failed, err
	}
	all := make([]reply, len(out.Results))
	for i, o := range out.Results {
		if o.Error != nil {
			all[i] = reply{Error: o.Error.Code, Text: o.Error.Message}
		} else {
			all[i] = *o.Decision
		}
	}
	return all, reply{}, nil
}

type rpc struct{ client pb.DecisionServiceClient }

func overGRPC(t *testing.T, n *node.Node, c *tls.Config) *rpc {
	t.Helper()
	creds := insecure.NewCredentials()
	if c != nil {
		creds = credentials.NewTLS(c)
	}
	conn, err := grpc.NewClient(n.GRPC, grpc.WithTransportCredentials(creds), grpc.WithDisableRetry())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &rpc{pb.NewDecisionServiceClient(conn)}
}

func bearing(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

// failure tells an answer of ours from an error of the connection: only ours
// carries a code.
func failure(err error) (reply, error) {
	s := status.Convert(err)
	for _, d := range s.Details() {
		if i, ok := d.(*errdetails.ErrorInfo); ok && i.Domain == "seki" {
			return reply{Error: i.Reason, Text: s.Message()}, nil
		}
	}
	return reply{}, err
}

func (q question) proto() *pb.DecideRequest {
	return &pb.DecideRequest{RequestId: q.ID, Namespace: q.Namespace, Descriptors: q.Descriptors, Cost: q.Cost}
}

func fromProto(d *pb.DecideResponse) reply {
	r := reply{Allowed: d.Allowed, Reason: d.Reason.String()[len("REASON_"):], Policy: d.PolicyId, Version: d.PolicyVersion, Limit: d.Limit, Remaining: d.Remaining, Retry: d.RetryAfterMs, Degraded: d.Degraded}
	for _, l := range d.Limits {
		r.Limits = append(r.Limits, limit{l.PolicyId, l.Rule, l.Allowed, l.Limit, l.Remaining, l.RetryAfterMs, l.ResetAfterMs, l.Degraded})
	}
	return r
}

func (r *rpc) decide(ctx context.Context, token string, q question) (reply, error) {
	d, err := r.client.Decide(bearing(ctx, token), q.proto())
	if err != nil {
		return failure(err)
	}
	return fromProto(d), nil
}

func (r *rpc) batch(ctx context.Context, token string, qs []question) ([]reply, reply, error) {
	in := &pb.DecideBatchRequest{}
	for _, q := range qs {
		in.Items = append(in.Items, q.proto())
	}
	out, err := r.client.DecideBatch(bearing(ctx, token), in)
	if err != nil {
		failed, err := failure(err)
		return nil, failed, err
	}
	all := make([]reply, len(out.Results))
	for i, o := range out.Results {
		if e := o.GetError(); e != nil {
			all[i] = reply{Error: e.Code, Text: e.Message}
		} else {
			all[i] = fromProto(o.GetDecision())
		}
	}
	return all, reply{}, nil
}

// authority signs certificates.
type authority struct {
	t    *testing.T
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) *authority {
	t.Helper()
	a := &authority{t: t}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	var err error
	if a.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &a.key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	if a.cert, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *authority) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw})
}

func (a *authority) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(a.cert)
	return p
}

// issue returns a certificate for this machine, or for a URI, and its key.
func (a *authority) issue(uri string, end time.Time) (cert, key []byte) {
	a.t.Helper()
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		a.t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: serial, NotBefore: time.Now().Add(-time.Hour), NotAfter: end,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	if uri == "" {
		template.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)}
	} else {
		u, err := url.Parse(uri)
		if err != nil {
			a.t.Fatal(err)
		}
		template.URIs = []*url.URL{u}
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		a.t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &k.PublicKey, a.key)
	if err != nil {
		a.t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		a.t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})
}

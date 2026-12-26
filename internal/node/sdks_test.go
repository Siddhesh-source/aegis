package node_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/node"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// driver is an SDK in another language: a program that reads a question from
// each line and writes the answer.
type driver struct {
	t        *testing.T
	in       *json.Encoder
	out      *json.Decoder
	url      string
	fallback string
	own      string // the fallback of the request
	folder   string
	timeout  int    // ms
	ca       string // PEM
}

// installed builds the package of an SDK and installs it in an empty project.
func installed(t *testing.T, language string) driver {
	t.Helper()
	folder := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "../../sdk/"+language+"/install.sh", folder).CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	c := exec.CommandContext(t.Context(), filepath.Join(folder, "run"))
	c.Dir, c.Stderr = folder, t.Output()
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		if err := c.Wait(); err != nil && t.Context().Err() == nil {
			t.Error(err)
		}
	})
	return driver{t: t, folder: folder, in: json.NewEncoder(in), out: json.NewDecoder(out), fallback: "closed", timeout: 5000}
}

type answered struct {
	Decision *reply
	Error    *struct{ Code, Message string }
	Results  []answered
}

func (a answered) reply() reply {
	if a.Error != nil {
		return reply{Error: a.Error.Code, Text: a.Error.Message}
	}
	return *a.Decision
}

func (d driver) ask(token, name string, q any) (a answered, err error) {
	if err := d.in.Encode(object{"url": d.url, "token": token, "fallback": d.fallback, "timeout_ms": d.timeout, "ca": d.ca, "own": d.own, name: q}); err != nil {
		return a, err
	}
	return a, d.out.Decode(&a)
}

func (d driver) decide(_ context.Context, token string, q question) (reply, error) {
	a, err := d.ask(token, "request", q)
	if err != nil {
		return reply{}, err
	}
	return a.reply(), nil
}

func (d driver) batch(_ context.Context, token string, qs []question) ([]reply, reply, error) {
	a, err := d.ask(token, "items", qs)
	if err != nil {
		return nil, reply{}, err
	}
	if a.Error != nil {
		return nil, a.reply(), nil
	}
	all := make([]reply, len(a.Results))
	for i, r := range a.Results {
		all[i] = r.reply()
	}
	return all, reply{}, nil
}

// Every SDK is installed from its package, gives the answers of the contract,
// and goes on deciding when the only node goes away.
func TestSDKs(t *testing.T) {
	c := readContract(t)
	s := prepare(t, testenv.Redis(t).Addr)
	tokens := c.clients(s)
	for _, language := range []string{"go", "python", "typescript", "java"} {
		n := s.start()
		stop := sync.OnceValue(n.Stop)
		t.Cleanup(func() { _ = stop() }) // a failure is found below
		t.Run(language, func(t *testing.T) {
			t.Parallel()
			d := installed(t, language)
			d.url = "http://" + n.REST
			if language == "go" {
				d.url = n.GRPC
			}
			c.run(t, language, d, tokens)
			if language != "go" { // sdk/go has such tests of its own, over gRPC
				d.repeats(t)
				d.pauses(t)
				d.encrypts(t)
			}
			d.example(t, n, tokens["checkout"], language)
			d.timeout = 1000
			q := question{ID: "loss-" + language, Descriptors: map[string]string{"tenant": "large"}}
			want := map[string][3]bool{"open": {true, true, true}, "closed": {}, "local": {true, true, false}}
			for d.fallback = range want {
				if r, err := d.decide(t.Context(), tokens["checkout"], q); err != nil || !r.Allowed || r.Degraded {
					t.Errorf("%s, with a node: %+v %v", d.fallback, r, err)
				}
			}
			if err := stop(); err != nil {
				t.Error(err)
			}
			d.fallback, d.own = "closed", "open"
			if r, err := d.decide(t.Context(), tokens["checkout"], q); err != nil || !r.Allowed || !r.Degraded {
				t.Errorf("a request with a fallback of its own: %+v %v", r, err)
			}
			if all, _, err := d.batch(t.Context(), tokens["checkout"], []question{q}); err != nil || len(all) != 1 || !all[0].Allowed {
				t.Errorf("a batch with a fallback of its own: %+v %v", all, err)
			}
			d.own = ""
			for d.fallback = range want {
				for i, allowed := range want[d.fallback] {
					start := time.Now()
					r, err := d.decide(t.Context(), tokens["checkout"], q)
					if err != nil || r.Allowed != allowed || !r.Degraded || r.Reason != "NO_NODE" || !allowed && r.Retry <= 0 {
						t.Errorf("%s, decision %d without a node: %+v %v", d.fallback, i, r, err)
					}
					if took := time.Since(start); took > 2*time.Second {
						t.Errorf("%s took %v", d.fallback, took)
					}
				}
				if all, _, err := d.batch(t.Context(), tokens["checkout"], []question{q}); err != nil || len(all) != 1 || !all[0].Degraded {
					t.Errorf("%s, a batch without a node: %+v %v", d.fallback, all, err)
				}
			}
		})
	}
}

// example runs the application of the guide. Its fourth login is refused.
func (d driver) example(t *testing.T, n *node.Node, token, user string) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	c := exec.CommandContext(t.Context(), filepath.Join(d.folder, "app"))
	c.Stderr = t.Output()
	c.Env = append(os.Environ(), "PORT="+portOf(addr), "SEKI_URL=http://"+n.REST, "SEKI_GRPC="+n.GRPC, "SEKI_TOKEN="+token)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	if r, err := http.Get("http://" + addr + "/login"); err != nil {
		t.Fatal(err)
	} else if r.Body.Close(); r.StatusCode != 200 && r.StatusCode != 429 { // the languages share this guest
		t.Errorf("without a user, the example got %d", r.StatusCode)
	}
	for i := range 4 {
		r, err := http.Get("http://" + addr + "/login?user=" + user)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if refused := i == 3; (r.StatusCode == 429) != refused || (r.StatusCode == 200) == refused || (r.Header.Get("Retry-After") != "") != refused || (r.Header.Get("Cache-Control") == "no-store") != refused {
			t.Errorf("login %d of the example got %d %v", i, r.StatusCode, r.Header)
		}
	}
}

// pauses asks a node that hangs many times, and again when it is well.
func (d driver) pauses(t *testing.T) {
	var asked atomic.Int32
	var well atomic.Bool
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		_, _ = io.Copy(io.Discard, r.Body) // else the end of the connection is not noticed
		if !well.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"allowed":true,"reason":"WITHIN_QUOTA"}`))
	}))
	defer node.Close()
	d.url, d.timeout = node.URL, 200
	ask := func(degraded bool) {
		if r, err := d.decide(t.Context(), "", question{}); err != nil || r.Degraded != degraded {
			t.Errorf("after %d requests: %+v %v", asked.Load(), r, err)
		}
	}
	for range 50 {
		ask(true)
	}
	if n := asked.Load(); n != 5 {
		t.Errorf("a node that hangs was asked %d times, want 5", n)
	}
	well.Store(true)
	time.Sleep(time.Second)
	ask(false)
	ask(false)
}

// encrypts sends a token only to a node whose certificate it can check.
func (d driver) encrypts(t *testing.T) {
	var tokens atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer secret" {
			tokens.Add(1)
		}
		_, _ = w.Write([]byte(`{"allowed":true,"reason":"WITHIN_QUOTA"}`))
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0) // of the client that hangs up
	server.StartTLS()
	defer server.Close()
	d.url = server.URL
	for i, ca := range []string{"", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))} {
		d.ca = ca
		if r, err := d.decide(t.Context(), "secret", question{}); err != nil || r.Degraded != (ca == "") || tokens.Load() != int32(i) {
			t.Errorf("with the CA %q: %+v %v, and %d tokens arrived", ca, r, err, tokens.Load())
		}
	}
}

// repeats asks a node that hangs at the first question of each name, and one
// that says it is busy.
func (d driver) repeats(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, _ := io.ReadAll(r.Body)
		var q question
		_ = json.Unmarshal(text, &q)
		name := q.Descriptors["case"]
		mu.Lock()
		asked[name]++
		first := asked[name] == 1
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case name == "busy":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"OVERLOADED","detail":"busy"}`))
		case first:
			<-r.Context().Done()
		default:
			_, _ = w.Write([]byte(`{"allowed":true,"reason":"WITHIN_QUOTA","new_field":1}`))
		}
	}))
	defer server.Close()
	d.url, d.timeout = server.URL, 400
	for _, k := range []struct {
		name, id string
		asked    int
		degraded bool
	}{{"with an ID", "x", 2, false}, {"without an ID", "", 1, true}, {"busy", "x", 1, true}} {
		start := time.Now()
		r, err := d.decide(t.Context(), "", question{ID: k.id, Descriptors: map[string]string{"case": k.name}})
		mu.Lock()
		if err != nil || r.Degraded != k.degraded || asked[k.name] != k.asked || time.Since(start) > 2*time.Second {
			t.Errorf("%s: %+v %v after %d requests, want %d", k.name, r, err, asked[k.name], k.asked)
		}
		mu.Unlock()
	}
}

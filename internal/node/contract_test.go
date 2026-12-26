package node_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

type expected struct {
	Want  map[string]any `json:"want"`
	Error string         `json:"error"`
}

type contract struct {
	Clients []struct {
		Name       string   `json:"name"`
		Namespaces []string `json:"namespaces"`
	} `json:"clients"`
	Cases []struct {
		Name    string     `json:"name"`
		Client  string     `json:"client"`
		Bearer  *string    `json:"bearer"`
		Request *question  `json:"request"`
		Batch   []question `json:"batch"`
		Results []expected `json:"results"`
		expected
	} `json:"cases"`
}

func (e expected) compare(t *testing.T, got reply) {
	t.Helper()
	if got.Error != e.Error {
		t.Fatalf("got the error %q (%s), want %q", got.Error, got.Text, e.Error)
	}
	if e.Error != "" && got.Text == "" {
		t.Error("the error has no text")
	}
	text, _ := json.Marshal(got)
	var fields map[string]any
	if err := json.Unmarshal(text, &fields); err != nil {
		t.Fatal(err)
	}
	fields["limits"] = float64(len(got.Limits))
	for name, want := range e.Want {
		if fields[name] != want {
			t.Errorf("%s is %v, want %v", name, fields[name], want)
		}
	}
	if got.Error == "" && got.Reason == "QUOTA_EXCEEDED" && got.Retry <= 0 {
		t.Error("a used-up quota does not say when to come back")
	}
}

func readContract(t *testing.T) contractText {
	t.Helper()
	text, err := os.ReadFile("../../api/contract/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// contractText is the file, where RUN is not replaced yet.
type contractText []byte

func (c contractText) read(t *testing.T, run string) (out contract) {
	t.Helper()
	if err := json.Unmarshal(bytes.ReplaceAll(c, []byte("RUN"), []byte(run)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// clients gives a node the clients of the contract, and returns their tokens.
func (c contractText) clients(s *setup) map[string]string {
	tokens := map[string]string{}
	var entries []object
	for _, k := range c.read(s.t, "").Clients {
		entry, token := client(k.Name, k.Namespaces...)
		entries, tokens[k.Name] = append(entries, entry), token
	}
	s.json("clients.json", object{"clients": entries})
	return tokens
}

// The same cases, with the same answers, over both interfaces and the Go SDK.
func TestContract(t *testing.T) {
	c := readContract(t)
	s := prepare(t, testenv.Redis(t).Addr)
	tokens := c.clients(s)
	n := s.running()
	web := overREST(t, n, nil)
	web.check = follows(t, "openapi.yaml")
	for name, over := range map[string]asker{"REST": web, "gRPC": overGRPC(t, n, nil), "Go": overSDK{t, n.GRPC, nil}} {
		t.Run(name, func(t *testing.T) { c.run(t, name, over, tokens) })
	}
}

// run takes the cases in order. name keeps its limits apart from other runs.
func (c contractText) run(t *testing.T, name string, over asker, tokens map[string]string) {
	for _, k := range c.read(t, name).Cases {
		t.Run(k.Name, func(t *testing.T) {
			token := tokens[k.Client]
			if k.Bearer != nil {
				token = *k.Bearer
			}
			if k.Request != nil {
				got, err := over.decide(t.Context(), token, *k.Request)
				if err != nil {
					t.Fatal(err)
				}
				k.compare(t, got)
				return
			}
			all, failed, err := over.batch(t.Context(), token, k.Batch)
			if err != nil {
				t.Fatal(err)
			}
			k.compare(t, failed)
			if len(all) != len(k.Results) {
				t.Fatalf("%d results, want %d", len(all), len(k.Results))
			}
			for i, want := range k.Results {
				want.compare(t, all[i])
			}
		})
	}
}

// follows checks every exchange against api/openapi.yaml, or another contract.
func follows(t *testing.T, contract string) func(*http.Request, []byte, int, http.Header, []byte) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/" + contract)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	doc.Servers = nil // any address
	routes, err := gorillamux.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	return func(r *http.Request, sent []byte, status int, header http.Header, body []byte) {
		route, params, err := routes.FindRoute(r)
		if err != nil {
			t.Errorf("%s: %v", r.URL.Path, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(sent))
		in := &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route,
			Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}}
		// In a batch, a bad item gets an error of its own.
		single := r.URL.Path != "/v1/decisions:batch"
		if err := openapi3filter.ValidateRequest(t.Context(), in); err != nil && status == http.StatusOK && single {
			t.Errorf("answered a request that the contract forbids: %v", err)
		}
		out := &openapi3filter.ResponseValidationInput{RequestValidationInput: in, Status: status, Header: header}
		out.SetBodyBytes(body)
		if err := openapi3filter.ValidateResponse(t.Context(), out); err != nil {
			t.Errorf("the answer breaks the contract: %v\n%s", err, body)
		}
		if header.Get("X-Correlation-Id") == "" {
			t.Error("no correlation ID")
		}
	}
}

// What JSON can get wrong and protobuf cannot.
func TestBadJSON(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	token := s.one()
	n := s.running()
	large := `{"descriptors":{"tenant":"` + strings.Repeat("x", 70<<10) + `"}}`
	for name, body := range map[string]string{
		"empty": "", "not JSON": "{", "a misspelt field": `{"costs":5}`, "text as cost": `{"cost":"5"}`, "a fraction": `{"cost":1.5}`,
		"two at once": `{} {}`, "too large": large, "a cost beyond 64 bits": `{"cost":99999999999999999999}`,
	} {
		t.Run(name, func(t *testing.T) {
			r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+n.REST+"/v1/decisions", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Authorization", "Bearer "+token)
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var p struct{ Code, Detail string }
			if err := json.NewDecoder(resp.Body).Decode(&p); err != nil || resp.StatusCode != http.StatusBadRequest || p.Code != "INVALID_REQUEST" {
				t.Errorf("got %d %q %v", resp.StatusCode, p.Code, err)
			}
			// The value alone would be refused too, but only after reading all of it.
			if name == "too large" && !strings.Contains(p.Detail, "larger than") {
				t.Errorf("refused for another reason: %s", p.Detail)
			}
		})
	}
}

// A node that cannot decide says so. A decision without the backend is marked.
func TestNoDecision(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	s.config["max_in_flight"], s.config["namespace_share"] = 5, 1
	s.config["timeout"] = "500ms"
	s.config["redis"].(object)["timeout"] = "250ms"
	token := s.one()
	n := s.running()
	for name, over := range map[string]asker{"REST": overREST(t, n, nil), "gRPC": overGRPC(t, n, nil)} {
		t.Run(name, func(t *testing.T) {
			ask := func(user string) question {
				return question{Descriptors: map[string]string{"tenant": "large", "user": name + user}}
			}
			if _, got, err := over.batch(t.Context(), token, make([]question, 6)); err != nil || got.Error != "OVERLOADED" {
				t.Errorf("more than there is room for: got %+v %v", got, err)
			}
			if _, err := over.decide(t.Context(), token, ask("a")); err != nil { // connects
				t.Fatal(err)
			}
			b.Slow(t, 150*time.Millisecond)
			all, _, err := over.batch(t.Context(), token, []question{ask("a"), ask("a"), ask("a"), ask("a"), ask("a")})
			if err != nil {
				t.Fatal(err)
			}
			if all[0].Error != "" || !all[0].Allowed || all[4].Error != "DEADLINE_EXCEEDED" {
				t.Errorf("a batch that runs out of time: got %+v", all)
			}
			b.Slow(t, 0)
			b.Cut(t)
			if got, err := over.decide(t.Context(), token, ask("b")); err != nil || got.Reason != "BACKEND_UNAVAILABLE" || !got.Degraded || got.Allowed {
				t.Errorf("without Redis: got %+v %v", got, err)
			}
			b.Join(t)
			if got, err := over.decide(t.Context(), token, ask("c")); err != nil || !got.Allowed || got.Degraded {
				t.Errorf("Redis is back: got %+v %v", got, err)
			}
		})
	}
}

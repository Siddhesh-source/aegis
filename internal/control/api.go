package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/seki/internal/decision"
	"github.com/Siddhesh-source/seki/internal/policy"
)

// API serves api/control.yaml.
type API struct {
	Store *Store
	Log   *slog.Logger

	// Compile checks policies as the nodes will.
	Compile func(*policy.Set) (*policy.Compiled, []policy.Problem)

	operators atomic.Pointer[Operators]
}

// SetOperators replaces the credentials.
func (a *API) SetOperators(o *Operators) { a.operators.Store(o) }

type failure struct {
	status int
	code   string
	text   string
}

func (f *failure) Error() string { return f.text }

var forbidden = &failure{http.StatusForbidden, "FORBIDDEN", "your roles do not allow this in that namespace"}

// Asked is the body of a change.
type Asked struct {
	Namespace string          `json:"namespace"`
	Replaces  int64           `json:"replaces"` // the revision that you have seen
	Action    string          `json:"action"`
	Reason    string          `json:"reason"`
	Version   int64           `json:"version,omitempty"`
	By        string          `json:"by,omitempty"`
	Share     int             `json:"share,omitempty"`
	Policies  json.RawMessage `json:"policies,omitempty"` // to save
}

// Handler answers operators.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/policies:validate", a.answer(a.validate))
	mux.HandleFunc("POST /v1/policies:simulate", a.answer(a.simulate))
	mux.HandleFunc("POST /v1/changes", a.answer(a.change))
	mux.HandleFunc("GET /v1/changes", a.answer(a.history))
	mux.HandleFunc("GET /v1/status", a.answer(a.status))
	mux.HandleFunc("GET /v1/versions/{version}", a.answer(a.version))
	return mux
}

func (a *API) answer(next func(*http.Request, *Operator) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set("X-Correlation-Id", id)
		w.Header().Set("Cache-Control", "no-store")
		who := "nobody"
		var result any
		var err error = &failure{http.StatusUnauthorized, "UNAUTHENTICATED", "no valid credential"}
		if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			if o := a.operators.Load().find(token, time.Now()); o != nil {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				r.Body = http.MaxBytesReader(w, r.Body, policy.MaxDocument+64<<10)
				who = o.Name
				result, err = next(r.WithContext(ctx), o)
			}
		}
		status := http.StatusOK
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			f := explain(err)
			a.Log.Warn("operator", "who", who, "did", r.Method+" "+r.URL.Path, "code", f.code, "correlation_id", id, "error", err)
			status = f.status
			w.Header().Set("Content-Type", "application/problem+json")
			result = map[string]any{"type": "about:blank", "title": http.StatusText(status), "status": status, "code": f.code, "detail": f.text, "correlation_id": id}
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(result) // the caller may be gone
	}
}

// explain says what went wrong, and nothing about the inside.
func explain(err error) *failure {
	var f *failure
	switch {
	case errors.As(err, &f):
		return f
	case errors.Is(err, ErrConflict):
		return &failure{http.StatusConflict, "CONFLICT", err.Error()}
	case errors.Is(err, ErrNotFound):
		return &failure{http.StatusNotFound, "NOT_FOUND", err.Error()}
	case errors.Is(err, ErrInvalid):
		return &failure{http.StatusBadRequest, "INVALID_REQUEST", err.Error()}
	}
	return &failure{http.StatusServiceUnavailable, "UNAVAILABLE", "the store of policies does not answer; quote the correlation ID"}
}

func read(r *http.Request, into any) error {
	text, err := io.ReadAll(r.Body)
	if err == nil {
		err = strict(bytes.NewReader(text), into)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// check compiles policies for the operator that sent them.
func (a *API) check(o *Operator, document []byte) (*policy.Set, []policy.Problem, error) {
	set, err := policy.Parse(bytes.NewReader(document))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: policies: %w", ErrInvalid, err)
	}
	if !o.may(set.Namespace, Editor) {
		return nil, nil, forbidden
	}
	_, problems := a.Compile(set)
	return set, problems, nil
}

func (a *API) validate(r *http.Request, o *Operator) (any, error) {
	var document json.RawMessage
	if err := read(r, &document); err != nil {
		return nil, err
	}
	_, problems, err := a.check(o, document)
	if err != nil {
		return nil, err
	}
	return map[string]any{"valid": len(problems) == 0, "problems": append([]policy.Problem{}, problems...)}, nil
}

func (a *API) simulate(r *http.Request, o *Operator) (any, error) {
	var q struct {
		Policies json.RawMessage `json:"policies"`
		Start    time.Time       `json:"start"`
		Requests []decision.Step `json:"requests"`
	}
	if err := read(r, &q); err != nil {
		return nil, err
	}
	set, problems, err := a.check(o, q.Policies)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%w: the policies have the problems %v", ErrInvalid, problems)
	}
	if q.Start.IsZero() {
		q.Start = time.Now()
	}
	compiled, _ := a.Compile(set)
	results, err := decision.Simulate(compiled, q.Start, q.Requests)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return map[string]any{"results": results}, nil
}

func (a *API) change(r *http.Request, o *Operator) (any, error) {
	var q Asked
	if err := read(r, &q); err != nil {
		return nil, err
	}
	needs := Publisher
	if q.Action == Save {
		needs = Editor
	}
	if !o.may(q.Namespace, needs) {
		return nil, forbidden
	}
	if q.Action == Save {
		set, problems, err := a.check(o, q.Policies)
		if err != nil {
			return nil, err
		}
		if set.Namespace != q.Namespace || len(problems) > 0 {
			return nil, fmt.Errorf("%w: the policies are for %q and have the problems %v", ErrInvalid, set.Namespace, problems)
		}
	}
	return a.Store.Apply(r.Context(), q.Replaces, Change{Action: q.Action, Version: q.Version, Actor: o.Name, Reason: q.Reason,
		Document: string(q.Policies), State: State{Namespace: q.Namespace, By: q.By, Share: q.Share}})
}

func number(text string) (int64, error) {
	if text == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %q is no number", ErrInvalid, text)
	}
	return n, nil
}

func (a *API) history(r *http.Request, o *Operator) (any, error) {
	namespace := r.URL.Query().Get("namespace")
	if !o.may(namespace, Auditor) {
		return nil, forbidden
	}
	before, err := number(r.URL.Query().Get("before"))
	if err != nil {
		return nil, err
	}
	all, err := a.Store.History(r.Context(), namespace, before)
	return map[string]any{"changes": append([]Change{}, all...)}, err
}

// Status says what a namespace should run, and what the nodes do run.
type Status struct {
	State
	Nodes []NodeStatus `json:"nodes"`
}

// NodeStatus is one node, as it was at most a minute ago.
type NodeStatus struct {
	Name     string    `json:"name"`
	Revision int64     `json:"revision"`
	Problem  string    `json:"problem,omitempty"`
	At       time.Time `json:"at"`
}

func (a *API) status(r *http.Request, o *Operator) (any, error) {
	s := Status{State: State{Namespace: r.URL.Query().Get("namespace")}, Nodes: []NodeStatus{}}
	if !o.may(s.Namespace) {
		return nil, forbidden
	}
	var err error
	if s.State, err = a.Store.State(r.Context(), s.Namespace); err != nil {
		return nil, err
	}
	nodes, err := a.Store.Nodes(r.Context())
	for _, n := range nodes {
		problem := "" // of this namespace: others are none of the operator's business
		for line := range strings.Lines(n.Problem) {
			if strings.HasPrefix(line, s.Namespace+": ") {
				problem = strings.TrimSpace(line)
			}
		}
		s.Nodes = append(s.Nodes, NodeStatus{n.Name, n.Runs[s.Namespace], problem, n.At})
	}
	return s, err
}

func (a *API) version(r *http.Request, o *Operator) (any, error) {
	namespace := r.URL.Query().Get("namespace")
	if !o.may(namespace) {
		return nil, forbidden
	}
	n, err := number(r.PathValue("version"))
	if err != nil {
		return nil, err
	}
	document, err := a.Store.Document(r.Context(), namespace, n)
	return json.RawMessage(document), err
}

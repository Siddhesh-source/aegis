package control

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/seki/internal/policy"
)

// API serves api/control.yaml.
type API struct {
	Store *Store
	Log   *slog.Logger

	// Compile checks policies as the nodes will.
	Compile func(*policy.Set) []policy.Problem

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

// Handler answers operators.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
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

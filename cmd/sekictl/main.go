// Command sekictl manages the policies of a namespace.
//
//	sekictl [flags] validate FILE    say what is wrong with policies
//	sekictl [flags] plan FILE        show what they would change
//	sekictl [flags] simulate FILE REQUESTS   try them on requests, see docs/API.md
//	sekictl [flags] apply FILE       save them as a version and activate it, or try it with -shadow or -by
//	sekictl [flags] canary           move the trial to another -share
//	sekictl [flags] activate         make the trial the active version
//	sekictl [flags] withdraw         end the trial
//	sekictl [flags] rollback         bring back an old -version, as a new one
//	sekictl [flags] status           show what should run, and what the nodes run
//	sekictl [flags] audit            show who did what
//
// The credential is in the environment, as SEKI_TOKEN.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"github.com/Siddhesh-source/seki/internal/control"
	"github.com/Siddhesh-source/seki/internal/decision"
	"github.com/Siddhesh-source/seki/internal/policy"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv("SEKI_TOKEN"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sekictl:", err)
		os.Exit(1)
	}
}

type tool struct {
	server, token string
	http          *http.Client
	out           io.Writer

	namespace, reason, by string
	version               int64
	percent               float64
	shadow                bool
}

func run(ctx context.Context, args []string, token string, out io.Writer) error {
	t := &tool{token: token, http: &http.Client{Timeout: 10 * time.Second}, out: out}
	f := flag.NewFlagSet("sekictl", flag.ContinueOnError)
	f.StringVar(&t.server, "server", "https://localhost:8443", "address of the control API")
	ca := f.String("ca", "", "file with the certificate authority of the server")
	f.StringVar(&t.namespace, "namespace", "", "namespace, if no file names it")
	f.StringVar(&t.reason, "reason", "", "why; it stays in the audit log")
	f.Int64Var(&t.version, "version", 0, "version, if not the trial")
	f.BoolVar(&t.shadow, "shadow", false, "try the version without refusing anybody")
	f.StringVar(&t.by, "by", "", "try the version on a share of the values of this descriptor")
	f.Float64Var(&t.percent, "share", 1, "percent of a canary")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *ca != "" {
		text, err := os.ReadFile(*ca)
		if err != nil {
			return err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(text) {
			return fmt.Errorf("%s holds no certificate", *ca)
		}
		t.http.Transport = &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}
	}
	command, rest := f.Arg(0), f.Args()
	switch command {
	case "validate", "plan", "apply":
		if len(rest) != 2 {
			return fmt.Errorf("%s needs one file, after all flags", command)
		}
		document, err := os.ReadFile(rest[1])
		if err != nil {
			return err
		}
		return t.file(ctx, command, document)
	case "simulate":
		if len(rest) != 3 {
			return errors.New("simulate needs a file of policies and one of requests, after all flags")
		}
		document, err := os.ReadFile(rest[1])
		if err != nil {
			return err
		}
		requests, err := os.ReadFile(rest[2])
		if err != nil {
			return err
		}
		return t.simulate(ctx, document, requests)
	case control.Canary, control.Activate, control.Withdraw, control.Rollback, "status", "audit":
		if len(rest) != 1 || t.namespace == "" {
			return fmt.Errorf("%s needs -namespace, and nothing after it", command)
		}
		return t.manage(ctx, command)
	}
	return errors.New("needs a command: validate, simulate, plan, apply, canary, activate, withdraw, rollback, status or audit")
}

// call sends a request and reads the answer into a value.
func (t *tool) call(ctx context.Context, method, path string, body, into any) error {
	text, err := json.Marshal(body)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, method, t.server+path, bytes.NewReader(text))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+t.token)
	r.Header.Set("Content-Type", "application/json")
	w, err := t.http.Do(r)
	if err != nil {
		return err
	}
	defer w.Body.Close()
	if w.StatusCode != http.StatusOK {
		var p struct{ Code, Detail string }
		if err := json.NewDecoder(w.Body).Decode(&p); err != nil {
			return fmt.Errorf("the server answered %s", w.Status)
		}
		return fmt.Errorf("%s: %s", p.Code, p.Detail)
	}
	return json.NewDecoder(w.Body).Decode(into)
}

func (t *tool) status(ctx context.Context) (s control.Status, err error) {
	return s, t.call(ctx, http.MethodGet, "/v1/status?namespace="+url.QueryEscape(t.namespace), nil, &s)
}

func (t *tool) change(ctx context.Context, q control.Asked) (s control.State, err error) {
	q.Namespace, q.Reason = t.namespace, t.reason
	if err := t.call(ctx, http.MethodPost, "/v1/changes", q, &s); err != nil {
		return s, err
	}
	fmt.Fprintf(t.out, "%s: revision %d, active version %d", s.Namespace, s.Revision, s.Active)
	switch {
	case s.Trial != 0 && s.Shadow:
		fmt.Fprintf(t.out, ", version %d as a shadow", s.Trial)
	case s.Trial != 0:
		fmt.Fprintf(t.out, ", version %d for %g%% by %s", s.Trial, float64(s.Share)/100, s.By)
	}
	fmt.Fprintln(t.out)
	return s, nil
}

// trial is the change that flags describe, or an activation.
func (t *tool) trial(version, replaces int64) control.Asked {
	q := control.Asked{Action: control.Activate, Version: version, Replaces: replaces}
	switch {
	case t.shadow:
		q.Action = control.Shadow
	case t.by != "":
		q.Action, q.By, q.Share = control.Canary, t.by, int(t.percent*100+.5)
	}
	return q
}

func (t *tool) manage(ctx context.Context, command string) error {
	if command == "audit" {
		var log struct{ Changes []control.Change }
		if err := t.call(ctx, http.MethodGet, "/v1/changes?namespace="+url.QueryEscape(t.namespace), nil, &log); err != nil {
			return err
		}
		w := tabwriter.NewWriter(t.out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "REVISION\tAT\tWHO\tDID\tVERSION\tWHY")
		for _, c := range log.Changes {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%q\n", c.Revision, c.At.UTC().Format(time.RFC3339), c.Actor, c.Action, c.Version, c.Reason)
		}
		return w.Flush()
	}
	s, err := t.status(ctx)
	if err != nil {
		return err
	}
	if command == "status" {
		return t.show(s)
	}
	q := control.Asked{Action: command, Version: cmp.Or(t.version, s.Trial), Replaces: s.Revision}
	if command == control.Canary {
		t.by, t.shadow = cmp.Or(t.by, s.By), false
		q = t.trial(q.Version, s.Revision)
		q.Action = control.Canary // without a descriptor the server refuses
	}
	_, err = t.change(ctx, q)
	return err
}

func (t *tool) show(s control.Status) error {
	w := tabwriter.NewWriter(t.out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "%s\trevision %d\tactive %d\ttrial %d\tnewest %d\n", s.Namespace, s.Revision, s.Active, s.Trial, s.Latest)
	for _, n := range s.Nodes {
		word := "current"
		if n.Revision != s.Revision {
			word = "behind"
		}
		fmt.Fprintf(w, "%s\trevision %d\t%s\t%s\t\n", n.Name, n.Revision, word, n.Problem)
	}
	return w.Flush()
}

func (t *tool) simulate(ctx context.Context, document, requests json.RawMessage) error {
	var answer struct{ Results []decision.Simulated }
	if err := t.call(ctx, http.MethodPost, "/v1/policies:simulate", map[string]any{"policies": document, "requests": requests}, &answer); err != nil {
		return err
	}
	w := tabwriter.NewWriter(t.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "STEP\tALLOWED\tREFUSED\tBY")
	for i, r := range answer.Results {
		fmt.Fprintf(w, "%d\t%d\t%d\t%s\n", i+1, r.Allowed, r.Refused, r.Policy)
	}
	return w.Flush()
}

// file does what needs a document. The namespace is the one in it.
func (t *tool) file(ctx context.Context, command string, document []byte) error {
	set, err := policy.Parse(bytes.NewReader(document))
	if err != nil {
		return err
	}
	t.namespace = set.Namespace
	var checked struct {
		Valid    bool
		Problems []policy.Problem
	}
	if err := t.call(ctx, http.MethodPost, "/v1/policies:validate", json.RawMessage(document), &checked); err != nil {
		return err
	}
	for _, p := range checked.Problems {
		fmt.Fprintf(t.out, "%s: %s: %s\n", cmp.Or(p.Policy, set.Namespace), p.Code, p.Text)
	}
	if !checked.Valid {
		return errors.New("the policies are not valid")
	}
	if command == "validate" {
		fmt.Fprintf(t.out, "%s: %d policies are valid\n", set.Namespace, len(set.Policies))
		return nil
	}
	s, err := t.status(ctx)
	if err != nil {
		return err
	}
	if command == "plan" {
		return t.plan(ctx, s.State, set)
	}
	saved, err := t.change(ctx, control.Asked{Action: control.Save, Replaces: s.Revision, Policies: document})
	if err != nil {
		return err
	}
	_, err = t.change(ctx, t.trial(saved.Latest, saved.Revision))
	return err
}

// plan compares policies with the active ones, by their ID.
func (t *tool) plan(ctx context.Context, s control.State, next *policy.Set) error {
	now := &policy.Set{}
	if s.Active != 0 {
		if err := t.call(ctx, http.MethodGet, fmt.Sprintf("/v1/versions/%d?namespace=%s", s.Active, url.QueryEscape(t.namespace)), nil, now); err != nil {
			return err
		}
	}
	lines := differences(now, next)
	word := "no difference"
	if len(lines) > 0 {
		word = "different"
	}
	for _, l := range lines {
		fmt.Fprintln(t.out, l)
	}
	fmt.Fprintf(t.out, "%s: %s from version %d\n", t.namespace, word, s.Active)
	return nil
}

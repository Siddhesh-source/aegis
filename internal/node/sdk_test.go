package node_test

import (
	"context"
	"crypto/tls"
	"errors"
	"testing"
	"time"

	seki "github.com/Siddhesh-source/seki/sdk/go"
)

// overSDK asks through sdk/go, with a new client for each question.
type overSDK struct {
	t    *testing.T
	addr string
	tls  *tls.Config
}

func (o overSDK) client(token string) *seki.Client {
	c, err := seki.New(seki.Options{Address: o.addr, Token: token, TLS: o.tls, Plaintext: o.tls == nil, Fallback: seki.Closed(), Timeout: 5 * time.Second})
	if err != nil {
		o.t.Fatal(err)
	}
	o.t.Cleanup(func() { c.Close() })
	return c
}

func fromSDK(d seki.Decision, err error) (reply, error) {
	if e := (*seki.Error)(nil); errors.As(err, &e) {
		return reply{Error: e.Code, Text: e.Message}, nil
	}
	r := reply{Allowed: d.Allowed, Reason: d.Reason, Policy: d.PolicyID, Version: d.PolicyVersion, Limit: d.Limit, Remaining: d.Remaining,
		Retry: d.RetryAfter.Milliseconds(), Degraded: d.Degraded}
	for _, l := range d.Limits {
		r.Limits = append(r.Limits, limit{l.PolicyID, l.Rule, l.Allowed, l.Limit, l.Remaining, l.RetryAfter.Milliseconds(), l.ResetAfter.Milliseconds(), l.Degraded})
	}
	return r, err
}

func (q question) sdk() seki.Request {
	r := seki.Request{ID: q.ID, Namespace: q.Namespace, Descriptors: q.Descriptors}
	if q.Cost != nil {
		if r.Cost = *q.Cost; r.Cost == 0 {
			r.Cost = -1 // as wrong, and 0 stands for none in Go
		}
	}
	return r
}

func (o overSDK) decide(ctx context.Context, token string, q question) (reply, error) {
	d, err := o.client(token).Decide(ctx, q.sdk())
	if d.Reason == seki.NoNode {
		return reply{}, errors.New("no node")
	}
	return fromSDK(d, err)
}

func (o overSDK) batch(ctx context.Context, token string, qs []question) ([]reply, reply, error) {
	in := make([]seki.Request, len(qs))
	for i, q := range qs {
		in[i] = q.sdk()
	}
	out, err := o.client(token).DecideBatch(ctx, in)
	if err != nil {
		failed, err := fromSDK(seki.Decision{}, err)
		return nil, failed, err
	}
	all := make([]reply, len(out))
	for i, r := range out {
		if all[i], err = fromSDK(r.Decision, r.Err); err != nil {
			return nil, reply{}, err
		}
	}
	return all, reply{}, nil
}

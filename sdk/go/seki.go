// Package seki asks a Seki service whether a caller may do something now.
//
//	c, err := seki.New(seki.Options{Address: "seki:8081", Token: token, Fallback: seki.Open()})
//	d, err := c.Decide(ctx, seki.Request{Descriptors: map[string]string{"user": id}})
//	if err == nil && !d.Allowed { /* come back after d.RetryAfter */ }
//
// Decide always decides. If no node answers, the Fallback does, and the
// decision says that it is Degraded. An error means that the request or the
// credential is wrong, or that the caller gave up.
package seki

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// Options of a client.
type Options struct {
	Address   string      // host:port of the gRPC interface; all addresses of a DNS name take turns
	Token     string      // may be empty if TLS has a client certificate
	TLS       *tls.Config // nil trusts the authorities of the system
	Plaintext bool        // no TLS: the token can be read on the way

	Timeout  time.Duration // for one decision, with its repetition; 250 ms if not set
	Fallback Fallback      // has to be chosen
}

// Error is a misuse: asking again changes nothing.
type Error struct {
	Code    string // INVALID_REQUEST, UNAUTHENTICATED, FORBIDDEN or REQUEST_ID_CONFLICT
	Message string
}

func (e *Error) Error() string { return "seki: " + e.Code + ": " + e.Message }

// Client asks a service. It is safe for many goroutines and keeps its
// connections, so a program needs only one.
type Client struct {
	conn     *grpc.ClientConn
	api      pb.DecisionServiceClient
	timeout  time.Duration
	fallback Fallback
	silence  silence
}

// bearer is the credential of every call.
type bearer struct {
	token string
	plain bool
}

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	if b.token == "" {
		return nil, nil
	}
	return map[string]string{"authorization": "Bearer " + b.token}, nil
}

func (b bearer) RequireTransportSecurity() bool { return !b.plain }

// New returns a client. It connects when it is used first.
func New(o Options) (*Client, error) {
	if err := o.Fallback.check(); err != nil {
		return nil, err
	}
	switch {
	case o.Address == "":
		return nil, errors.New("seki: needs an address")
	case o.Plaintext && o.TLS != nil:
		return nil, errors.New("seki: has TLS and Plaintext; choose one")
	case o.Timeout < 0:
		return nil, errors.New("seki: the timeout is negative")
	case o.Timeout == 0:
		o.Timeout = 250 * time.Millisecond
	}
	security := insecure.NewCredentials()
	if !o.Plaintext {
		security = credentials.NewTLS(o.TLS)
	}
	conn, err := grpc.NewClient(o.Address, grpc.WithTransportCredentials(security), grpc.WithPerRPCCredentials(bearer{o.Token, o.Plaintext}),
		grpc.WithDisableRetry(), // the client itself knows when it is safe
		grpc.WithDefaultServiceConfig(`{"loadBalancingConfig":[{"round_robin":{}}]}`))
	if err != nil {
		return nil, fmt.Errorf("seki: %w", err)
	}
	return &Client{conn: conn, api: pb.NewDecisionServiceClient(conn), timeout: o.Timeout, fallback: o.Fallback, silence: silence{start: time.Now()}}, nil
}

// Close ends the connections.
func (c *Client) Close() error { return c.conn.Close() }

// Decide asks whether a request may go on, and counts it.
func (c *Client) Decide(ctx context.Context, r Request) (Decision, error) {
	if err := r.check(); err != nil {
		return Decision{}, err
	}
	var d *pb.DecideResponse
	err := c.call(ctx, r.ID != "", func(ctx context.Context) (err error) {
		d, err = c.api.Decide(ctx, r.proto())
		return err
	})
	if err == nil {
		return decision(d), nil
	}
	if misuse := final(ctx, err); misuse != nil {
		return Decision{}, misuse
	}
	return c.without(r), nil
}

// without decides if no node did.
func (c *Client) without(r Request) Decision {
	if r.Fallback.mode != "" {
		return r.Fallback.decide(r)
	}
	return c.fallback.decide(r)
}

// call asks once, and once more if that is safe and the first try failed. Both
// together take at most the timeout. If nobody has answered for a while, it
// does not ask at all.
func (c *Client) call(ctx context.Context, safe bool, ask func(context.Context) error) error {
	if ctx.Err() == nil && !c.silence.ask() {
		return errSilence
	}
	err := c.try(ctx, safe, ask)
	switch code := status.Code(err); {
	case ctx.Err() != nil: // the caller had no time, which says nothing about the nodes
	case code == codes.Unavailable || code == codes.DeadlineExceeded:
		c.silence.missed()
	default:
		c.silence.heard()
	}
	return err
}

var errSilence = status.Error(codes.Unavailable, "no node has answered for a while")

func (c *Client) try(ctx context.Context, safe bool, ask func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if !safe {
		return ask(ctx)
	}
	first, stop := context.WithTimeout(ctx, c.timeout/2)
	err := ask(first)
	stop()
	if code := status.Code(err); ctx.Err() == nil && (code == codes.Unavailable || code == codes.DeadlineExceeded) {
		return ask(ctx)
	}
	return err
}

func isMisuse(code string) bool {
	return code == "INVALID_REQUEST" || code == "UNAUTHENTICATED" || code == "FORBIDDEN" || code == "REQUEST_ID_CONFLICT"
}

// final returns the error that no fallback may hide, or nil.
func final(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	s := status.Convert(err)
	for _, d := range s.Details() {
		if i, ok := d.(*errdetails.ErrorInfo); ok && i.Domain == "seki" && isMisuse(i.Reason) {
			return &Error{i.Reason, s.Message()}
		}
	}
	return nil
}

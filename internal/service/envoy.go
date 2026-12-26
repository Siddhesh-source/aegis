package service

import (
	"context"
	"math"
	"strconv"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	limits "github.com/envoyproxy/go-control-plane/envoy/extensions/common/ratelimit/v3"
	envoy "github.com/envoyproxy/go-control-plane/envoy/service/ratelimit/v3"
	"google.golang.org/protobuf/types/known/durationpb"
)

// envoyServer speaks the rate limit protocol of Envoy. docs/API.md §7 says
// which fields it knows.
type envoyServer struct {
	envoy.UnimplementedRateLimitServiceServer
	g grpcServer
}

// ShouldRateLimit answers for all descriptors together. Each is a request of
// its own, and counts even if another one is over its limit.
func (e envoyServer) ShouldRateLimit(ctx context.Context, r *envoy.RateLimitRequest) (out *envoy.RateLimitResponse, err error) {
	in, c, failed := e.g.enter(ctx)
	defer e.g.leave(ctx, in, &err)
	if failed != nil {
		return nil, failed
	}
	qs, failed := fromEnvoy(r)
	if failed != nil {
		e.g.s.tel.record(in, "", nil, Outcome{Err: failed})
		return nil, failed
	}
	all, failed := e.g.s.batch(ctx, in, c, qs)
	if failed != nil {
		return nil, failed
	}
	return toEnvoy(all)
}

// fromEnvoy refuses what Seki cannot do before anything counts.
func fromEnvoy(r *envoy.RateLimitRequest) ([]Question, *Error) {
	bad := func(text string) ([]Question, *Error) { return nil, &Error{Code: Invalid, Text: text} }
	if r.GetDomain() == "" {
		return bad("the domain is missing; it names the namespace")
	}
	qs := make([]Question, len(r.GetDescriptors()))
	for i, d := range r.GetDescriptors() {
		switch {
		case d.GetLimit() != nil:
			return bad("a descriptor brings a limit of its own; limits belong into a policy")
		case d.GetIsNegativeHits():
			return bad("hits cannot be given back")
		}
		q := Question{Namespace: r.GetDomain(), Descriptors: make(map[string]string, len(d.GetEntries())), Cost: hits(r, d)}
		for _, e := range d.GetEntries() {
			if _, twice := q.Descriptors[e.GetKey()]; twice {
				return bad("a descriptor has the same key twice")
			}
			q.Descriptors[e.GetKey()] = e.GetValue()
		}
		qs[i] = q
	}
	return qs, nil
}

// hits is the cost of a descriptor. Its own number goes before that of the
// request, where 0 stands for none.
func hits(r *envoy.RateLimitRequest, d *limits.RateLimitDescriptor) int64 {
	if own := d.GetHitsAddend(); own != nil {
		return int64(min(own.GetValue(), math.MaxInt64))
	}
	return max(1, int64(r.GetHitsAddend()))
}

// toEnvoy refuses if one descriptor does. Only then can an error of another
// one be left out: Envoy lets a request pass after an error, unless it is told
// not to.
func toEnvoy(all []Outcome) (*envoy.RateLimitResponse, error) {
	out := &envoy.RateLimitResponse{OverallCode: envoy.RateLimitResponse_OK, Statuses: make([]*envoy.RateLimitResponse_DescriptorStatus, len(all))}
	var failed *Error
	var retry time.Duration
	for i, o := range all {
		s := &envoy.RateLimitResponse_DescriptorStatus{Code: envoy.RateLimitResponse_OK}
		out.Statuses[i] = s
		if o.Err != nil {
			s.Code, failed = envoy.RateLimitResponse_UNKNOWN, o.Err
			continue
		}
		l := deciding(o.Decision)
		if l != nil {
			s.LimitRemaining = uint32(min(max(l.Remaining, 0), math.MaxUint32))
			s.DurationUntilReset = durationpb.New(l.Reset)
		}
		if !o.Decision.Allowed {
			s.Code, out.OverallCode = envoy.RateLimitResponse_OVER_LIMIT, envoy.RateLimitResponse_OVER_LIMIT
			if l != nil {
				retry = max(retry, l.Retry)
			}
		}
	}
	if out.OverallCode == envoy.RateLimitResponse_OK {
		if failed != nil {
			return nil, failed
		}
		return out, nil
	}
	out.ResponseHeadersToAdd = []*core.HeaderValue{{Key: "cache-control", Value: "no-store"}}
	if retry > 0 {
		out.ResponseHeadersToAdd = append(out.ResponseHeadersToAdd, &core.HeaderValue{Key: "retry-after", Value: strconv.FormatInt(int64((retry+time.Second-1)/time.Second), 10)})
	}
	return out, nil
}

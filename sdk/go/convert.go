package seki

import (
	"strings"
	"time"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

func (r Request) proto() *pb.DecideRequest {
	q := &pb.DecideRequest{RequestId: r.ID, Namespace: r.Namespace, Descriptors: r.Descriptors}
	if r.Cost != 0 {
		q.Cost = &r.Cost
	}
	return q
}

func decision(d *pb.DecideResponse) Decision {
	out := Decision{Allowed: d.GetAllowed(), Reason: strings.TrimPrefix(d.GetReason().String(), "REASON_"), Limit: d.GetLimit(), Remaining: d.GetRemaining(),
		RetryAfter: millis(d.GetRetryAfterMs()), PolicyID: d.GetPolicyId(), PolicyVersion: d.GetPolicyVersion(), Degraded: d.GetDegraded()}
	for _, l := range d.GetLimits() {
		out.Limits = append(out.Limits, Limit{l.PolicyId, l.Rule, l.Allowed, l.Limit, l.Remaining, millis(l.RetryAfterMs), millis(l.ResetAfterMs), l.Degraded})
	}
	return out
}

func millis(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

package rig

import (
	"context"
	"fmt"

	"github.com/Siddhesh-source/seki/internal/load"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// Policy limits each user of a namespace to so many requests a day, and
// refuses them without the backend.
func Policy(namespace string, limit int) string {
	return fmt.Sprintf(`{"namespace":%q,"policies":[{"id":"user","match":{"user":"*"},"partition":"user",
		"algorithm":{"type":"gcra","limit":%d,"window":"24h","burst":%d},"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}}]}`,
		namespace, limit, limit)
}

// Ask sends decisions for so many users of one namespace, in turn.
func (n *Nodes) Ask(namespace string, users int) func(context.Context, int) (load.Answer, error) {
	return func(ctx context.Context, i int) (load.Answer, error) {
		d, err := n.Client(i).Decide(n.Sign(ctx), &pb.DecideRequest{Namespace: namespace,
			Descriptors: map[string]string{"user": fmt.Sprint(i % users)}})
		if err != nil {
			return load.Answer{}, err
		}
		return load.Answer{Admitted: d.Allowed, Degraded: d.Degraded}, nil
	}
}

package seki

import (
	"context"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// Result is what became of one item of a batch.
type Result struct {
	Decision Decision
	Err      error // a misuse, only of this item
}

// DecideBatch makes up to 100 decisions in one call. Each stands for itself.
func (c *Client) DecideBatch(ctx context.Context, rs []Request) ([]Result, error) {
	in, safe := &pb.DecideBatchRequest{Items: make([]*pb.DecideRequest, len(rs))}, true
	for i, r := range rs {
		if err := r.check(); err != nil {
			return nil, err
		}
		in.Items[i], safe = r.proto(), safe && r.ID != ""
	}
	var out *pb.DecideBatchResponse
	err := c.call(ctx, safe, func(ctx context.Context) (err error) {
		out, err = c.api.DecideBatch(ctx, in)
		return err
	})
	if err != nil {
		if misuse := final(ctx, err); misuse != nil {
			return nil, misuse
		}
	}
	all := make([]Result, len(rs))
	for i, r := range rs {
		switch {
		case err != nil || i >= len(out.GetResults()):
			all[i].Decision = c.without(r)
		case out.Results[i].GetError() == nil:
			all[i].Decision = decision(out.Results[i].GetDecision())
		case isMisuse(out.Results[i].GetError().Code):
			all[i].Err = &Error{out.Results[i].GetError().Code, out.Results[i].GetError().Message}
		default:
			all[i].Decision = c.without(r)
		}
	}
	return all, nil
}

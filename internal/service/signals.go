package service

import (
	"context"
	"errors"
	"math"
	"net/http"

	"github.com/Siddhesh-source/seki/internal/resilience"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// report takes a signal from a service that may send some.
func (s *Service) report(ctx context.Context, c *Client, r *pb.ReportSignalRequest) (share float64, _ *Error) {
	return share, s.visit(ctx, c, r.GetNamespace(), func(ctx context.Context, t *tenant) *Error {
		if !c.Signals {
			return &Error{Code: Forbidden, Text: "this credential may not report signals"}
		}
		if v := r.GetValue(); !(v >= 0 && v <= math.MaxFloat32) { // not a number is neither
			return &Error{Code: Invalid, Text: "a signal is a number from 0 on"}
		}
		var err error
		share, err = t.release.Load().Engine.Report(ctx, r.GetPolicyId(), r.GetValue())
		if err != nil && ctx.Err() == nil && errors.Is(err, resilience.ErrAway) {
			return &Error{Unavailable, "Redis did not answer; the signal is lost", err}
		}
		return explain(ctx, err)
	})
}

func (s *Service) signals(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/signals", s.rest(func(w http.ResponseWriter, r *http.Request, _ call, c *Client) *Error {
		var q struct {
			Namespace string   `json:"namespace"`
			Policy    string   `json:"policy_id"`
			Value     *float64 `json:"value"`
		}
		if err := read(w, r, maxBody, &q); err != nil {
			return err
		}
		if q.Value == nil {
			return &Error{Code: Invalid, Text: "a signal needs a value"}
		}
		share, err := s.report(r.Context(), c, &pb.ReportSignalRequest{Namespace: q.Namespace, PolicyId: q.Policy, Value: *q.Value})
		if err == nil {
			answer(w, http.StatusOK, "application/json", map[string]any{"share": share})
		}
		return err
	}))
}

type signalServer struct {
	pb.UnimplementedSignalServiceServer
	g grpcServer
}

func (l signalServer) ReportSignal(ctx context.Context, r *pb.ReportSignalRequest) (_ *pb.ReportSignalResponse, err error) {
	in, c, failed := l.g.enter(ctx)
	defer l.g.leave(ctx, in, &err)
	var share float64
	if failed == nil {
		share, failed = l.g.s.report(ctx, c, r)
	}
	if failed != nil {
		return nil, failed
	}
	return &pb.ReportSignalResponse{Share: share}, nil
}

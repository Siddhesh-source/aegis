package service

import (
	"context"
	"net/http"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"
)

// During a flood, the work of saying no decides how much is left for those who
// are let in. So a node that is full refuses before it reads the request or
// looks at its credential. Such an answer has no correlation ID.

var tooBusy = &Error{Code: Overloaded, Text: "too many decisions under way"}

var busyStatus = func() error {
	s, err := status.New(codeOf[Overloaded], tooBusy.Text).WithDetails(&errdetails.ErrorInfo{Reason: string(Overloaded), Domain: "seki"})
	if err != nil {
		panic(err) // a fixed text
	}
	return s.Err()
}()

const (
	ourMethods   = "/seki.v1.DecisionService/"
	envoyMethods = "/envoy.service.ratelimit.v3.RateLimitService/"
)

func (s *Service) full() bool {
	if s.running.Load() < s.most {
		return false
	}
	s.tel.shed.Inc()
	return true
}

// Tap refuses calls before gRPC starts to work on them. Health checks pass.
func (s *Service) Tap(ctx context.Context, call *tap.Info) (context.Context, error) {
	if (strings.HasPrefix(call.FullMethodName, ourMethods) || strings.HasPrefix(call.FullMethodName, envoyMethods)) && s.full() {
		return ctx, busyStatus
	}
	return ctx, nil
}

// shed does the same for REST.
func (s *Service) shed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.full() {
			w.Header().Set("Cache-Control", "no-store")
			problem(w, call{}, tooBusy)
			return
		}
		next.ServeHTTP(w, r)
	})
}

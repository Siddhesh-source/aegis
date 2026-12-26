package limit

import (
	"context"
	"log/slog"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	seki "github.com/Siddhesh-source/seki/sdk/go"
)

// GRPC has interceptors for a server.
type GRPC struct {
	Client *seki.Client

	// Request says what a call counts as. With false it is not limited. The
	// message is nil for a stream, which counts once, when it starts.
	Request func(ctx context.Context, method string, message any) (_ seki.Request, limited bool)

	Log *slog.Logger // slog.Default() if not set
}

// Unary is for grpc.UnaryInterceptor.
func (g GRPC) Unary(ctx context.Context, message any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	if err := g.ask(ctx, info.FullMethod, message); err != nil {
		return nil, err
	}
	return next(ctx, message)
}

// Stream is for grpc.StreamInterceptor.
func (g GRPC) Stream(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	if err := g.ask(stream.Context(), info.FullMethod, nil); err != nil {
		return err
	}
	return next(srv, stream)
}

func (g GRPC) ask(ctx context.Context, method string, message any) error {
	q, limited := g.Request(ctx, method, message)
	if !limited {
		return nil
	}
	d, err := g.Client.Decide(ctx, q)
	switch {
	case err != nil && ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	case err != nil:
		report(g.Log, err)
		return status.Error(codes.Internal, "the rate limit is set up wrongly")
	case d.Allowed:
		return nil
	}
	s := status.New(codes.Unavailable, "the rate limit cannot be checked")
	switch d.Reason {
	case "QUOTA_EXCEEDED":
		s = status.New(codes.ResourceExhausted, "too many requests")
	case "NO_POLICY":
		s = status.New(codes.PermissionDenied, "no policy allows this")
	}
	if d.RetryAfter > 0 {
		if with, err := s.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(d.RetryAfter)}); err == nil {
			s = with
		}
	}
	return s.Err()
}

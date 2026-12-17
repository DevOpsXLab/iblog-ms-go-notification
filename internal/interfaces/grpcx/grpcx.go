// Package grpcx builds gRPC servers and clients with the shared interceptors:
// panic recovery, JWT auth, and errs.Kind → status code mapping.
package grpcx

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/iBlog/iblog-ms-go-notification/internal/domain/shared/errs"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/jwtx"
)

type claimsKey struct{}

// Claims returns the verified caller, or nil for anonymous calls.
func Claims(ctx context.Context) *jwtx.Claims {
	c, _ := ctx.Value(claimsKey{}).(*jwtx.Claims)
	return c
}

// WithClaims is for tests and in-process callers.
func WithClaims(ctx context.Context, c *jwtx.Claims) context.Context {
	return context.WithValue(ctx, claimsKey{}, c)
}

// RequireUser returns the caller or an Unauthenticated error.
func RequireUser(ctx context.Context) (*jwtx.Claims, error) {
	if c := Claims(ctx); c != nil {
		return c, nil
	}
	return nil, errs.Unauthenticated("auth.required", "sign in required")
}

// ServerOptions configures NewServer.
type ServerOptions struct {
	Verifier *jwtx.Verifier
	Log      *slog.Logger
}

// NewServer returns a server whose handlers see verified claims (when a
// bearer token is sent) and whose errors are mapped to gRPC codes. A bad
// token is rejected; a missing one is anonymous and handlers decide.
func NewServer(o ServerOptions, extra ...grpc.ServerOption) *grpc.Server {
	opts := append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(recoverer(o.Log), auth(o.Verifier), mapErrors(o.Log)),
	}, extra...)
	return grpc.NewServer(opts...)
}

func recoverer(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.ErrorContext(ctx, "panic", "method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return h(ctx, req)
	}
}

func auth(v *jwtx.Verifier) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if v == nil {
			return h(ctx, req)
		}
		md, _ := metadata.FromIncomingContext(ctx)
		raw := md.Get("authorization")
		if len(raw) == 0 {
			return h(ctx, req)
		}
		tok, ok := strings.CutPrefix(raw[0], "Bearer ")
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "authorization must be a Bearer token")
		}
		c, err := v.Verify(ctx, tok)
		if errors.Is(err, jwtx.ErrUnavailable) {
			return nil, status.Error(codes.Unavailable, "cannot check the token now, try again")
		}
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "invalid token")
		}
		return h(WithClaims(ctx, c), req)
	}
}

func mapErrors(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		resp, err := h(ctx, req)
		if err == nil {
			return resp, nil
		}
		var e *errs.Error
		if errors.As(err, &e) && e.Kind != errs.KindInternal {
			return nil, status.Error(Code(e.Kind), e.Code+": "+e.Message)
		}
		if s, ok := status.FromError(err); ok && s.Code() != codes.Unknown {
			return nil, err // handler already chose a status
		}
		log.ErrorContext(ctx, "rpc failed", "method", info.FullMethod, "err", err)
		return nil, status.Error(codes.Internal, "internal error")
	}
}

// Code maps a domain error kind to a gRPC code.
func Code(k errs.Kind) codes.Code {
	switch k {
	case errs.KindInvalid:
		return codes.InvalidArgument
	case errs.KindNotFound:
		return codes.NotFound
	case errs.KindConflict:
		return codes.AlreadyExists
	case errs.KindUnauthenticated:
		return codes.Unauthenticated
	case errs.KindForbidden:
		return codes.PermissionDenied
	case errs.KindUnavailable:
		return codes.Unavailable
	default:
		return codes.Internal
	}
}

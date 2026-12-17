// Command api serves NotificationService over gRPC plus health over HTTP.
package main

import (
	notificationv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/notification/v1"
	"github.com/iBlog/iblog-ms-go-notification/internal/app"
	"github.com/iBlog/iblog-ms-go-notification/internal/app/runx"
	"github.com/iBlog/iblog-ms-go-notification/internal/interfaces/grpcapi"
	"github.com/iBlog/iblog-ms-go-notification/internal/interfaces/grpcx"
)

func main() {
	ctx, stop := runx.SignalContext()
	defer stop()
	a, err := app.New(ctx)
	if err != nil {
		runx.Fatal("notification api", err)
	}
	defer a.Close()
	if err := a.Infra.RequireVerifier(); err != nil {
		runx.Fatal("notification api", err)
	}
	gs := grpcx.NewServer(grpcx.ServerOptions{Verifier: a.Infra.Verifier, Log: a.Infra.Log})
	notificationv1.RegisterNotificationServiceServer(gs, &grpcapi.Server{App: a.Svc, Cache: a.Infra.Cache})
	if err := runx.Serve(ctx, a.Infra.Log, a.Cfg.GRPCAddr, gs, a.Cfg.HTTPAddr, runx.Health(a.Infra.Pool, nil)); err != nil {
		runx.Fatal("notification api", err)
	}
}

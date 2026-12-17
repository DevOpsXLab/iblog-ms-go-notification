// Package app wires the notification service.
package app

import (
	"context"
	"time"

	"github.com/iBlog/iblog-ms-go-notification/internal/app/boot"
	"github.com/iBlog/iblog-ms-go-notification/internal/app/config"
	"github.com/iBlog/iblog-ms-go-notification/internal/application"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/links"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/mail"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/postgres"
	"github.com/iBlog/iblog-ms-go-notification/internal/interfaces/grpcapi"
)

type Config struct {
	config.Base
	// SMTP_ADDR empty: emails are written to the log instead of sent.
	SMTPAddr     string        `env:"SMTP_ADDR"`
	SMTPFrom     string        `env:"SMTP_FROM" envDefault:"iBlog <no-reply@iblog.local>"`
	SMTPUser     string        `env:"SMTP_USER"`
	SMTPPassword string        `env:"SMTP_PASSWORD"`
	SMTPTimeout  time.Duration `env:"SMTP_TIMEOUT" envDefault:"15s"`
	PublicURL    string        `env:"PUBLIC_URL" envDefault:"http://localhost:3000"`
	// UNSUBSCRIBE_KEY signs one-click unsubscribe links; empty disables them.
	UnsubscribeKey string `env:"UNSUBSCRIBE_KEY"`
}

type App struct {
	Cfg    Config
	Infra  *boot.Infra
	Svc    *application.Service
	Mailer *application.Mailer
}

func New(ctx context.Context) (*App, error) {
	cfg, err := config.Load[Config]()
	if err != nil {
		return nil, err
	}
	in, err := boot.Open(ctx, cfg.Base)
	if err != nil {
		return nil, err
	}
	var sender application.Sender = mail.Log{L: in.Log}
	if cfg.SMTPAddr != "" {
		sender = mail.SMTP{Addr: cfg.SMTPAddr, From: cfg.SMTPFrom, User: cfg.SMTPUser, Password: cfg.SMTPPassword, Timeout: cfg.SMTPTimeout}
	}
	svc := &application.Service{Repo: &postgres.Store{Pool: in.Pool}, Cache: grpcapi.Cache{C: in.Cache, Log: in.Log}}
	if cfg.UnsubscribeKey != "" {
		svc.Links = links.HMAC{Key: []byte(cfg.UnsubscribeKey)}
	}
	return &App{
		Cfg:   cfg,
		Infra: in,
		Svc:   svc,
		Mailer: &application.Mailer{
			Render: mail.Renderer{BaseURL: cfg.PublicURL},
			Send:   sender,
			Sent:   postgres.SentLog{Pool: in.Pool},
		},
	}, nil
}

func (a *App) Close() { a.Infra.Close() }

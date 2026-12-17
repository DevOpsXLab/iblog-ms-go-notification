// Command worker runs the notification outbox relay, the inbox consumers and
// the mailer (separate consumer groups, so slow SMTP never delays inboxes).
package main

import (
	"context"
	"errors"

	"golang.org/x/sync/errgroup"

	"github.com/iBlog/iblog-ms-go-notification/internal/app"
	"github.com/iBlog/iblog-ms-go-notification/internal/app/runx"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/kafkax"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/outbox"
	"github.com/iBlog/iblog-ms-go-notification/internal/interfaces/consumers"
)

func main() {
	ctx, stop := runx.SignalContext()
	defer stop()
	a, err := app.New(ctx)
	if err != nil {
		runx.Fatal("notification worker", err)
	}
	defer a.Close()
	producer, err := kafkax.NewProducer(a.Cfg.KafkaBrokers, "notification-relay")
	if err != nil {
		runx.Fatal("notification worker", err)
	}
	defer producer.Close()

	log := a.Infra.Log
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return (&outbox.Relay{Pool: a.Infra.Pool, Producer: producer, Log: log}).Run(ctx) })
	g.Go(func() error {
		return (&kafkax.Consumer{Brokers: a.Cfg.KafkaBrokers, Group: "notification", Topics: consumers.Topics,
			Handler: consumers.Handlers{App: a.Svc}.Handle, Log: log}).Run(ctx)
	})
	g.Go(func() error {
		return (&kafkax.Consumer{Brokers: a.Cfg.KafkaBrokers, Group: "notification-mailer", Topics: consumers.MailTopics,
			Handler: consumers.Mail{Mailer: a.Mailer}.Handle, Log: log}).Run(ctx)
	})
	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		runx.Fatal("notification worker", err)
	}
}

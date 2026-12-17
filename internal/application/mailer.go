package application

import (
	"context"
	"errors"
)

// ErrUnknownTemplate is permanent: retrying will not make the template exist.
var ErrUnknownTemplate = errors.New("unknown email template")

// Message is a rendered email.
type Message struct {
	To, Subject, Text string
}

// Renderer turns a template name and vars into a message.
type Renderer interface {
	Render(template, to string, vars map[string]string) (Message, error)
}

// Sender hands a message to a mail transport.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// SentLog remembers dedupe ids. Claim returns false if the id was taken;
// Release frees it again after a failed send so a retry can resend.
type SentLog interface {
	Claim(ctx context.Context, dedupeID string) (bool, error)
	Release(ctx context.Context, dedupeID string) error
}

// Mailer sends notification.email.cmd.v1 commands at most once per dedupe id.
type Mailer struct {
	Render Renderer
	Send   Sender
	Sent   SentLog
}

func (m *Mailer) Deliver(ctx context.Context, dedupeID, to, template string, vars map[string]string) error {
	if to == "" {
		return nil
	}
	msg, err := m.Render.Render(template, to, vars)
	if err != nil {
		return err
	}
	ok, err := m.Sent.Claim(ctx, dedupeID)
	if err != nil || !ok {
		return err
	}
	if err := m.Send.Send(ctx, msg); err != nil {
		if rerr := m.Sent.Release(ctx, dedupeID); rerr != nil {
			return errors.Join(err, rerr)
		}
		return err
	}
	return nil
}

package application_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/iBlog/iblog-ms-go-notification/internal/application"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/mail"
)

type memLog map[string]bool

func (m memLog) Claim(_ context.Context, id string) (bool, error) {
	if m[id] {
		return false, nil
	}
	m[id] = true
	return true, nil
}

func (m memLog) Release(_ context.Context, id string) error { delete(m, id); return nil }

type sender struct {
	sent []application.Message
	fail bool
}

func (s *sender) Send(_ context.Context, m application.Message) error {
	if s.fail {
		return errors.New("smtp down")
	}
	s.sent = append(s.sent, m)
	return nil
}

func TestMailer(t *testing.T) {
	ctx := context.Background()
	s := &sender{fail: true}
	m := &application.Mailer{Render: mail.Renderer{BaseURL: "https://x.dev/"}, Send: s, Sent: memLog{}}
	vars := map[string]string{"username": "ann", "post_id": "9", "excerpt": "Go\r\nBcc: evil@x"}

	if err := m.Deliver(ctx, "d", "a@x.dev", "new_post", vars); err == nil {
		t.Fatal("failure swallowed")
	}
	s.fail = false
	_ = m.Deliver(ctx, "d", "a@x.dev", "new_post", vars) // retry after release
	_ = m.Deliver(ctx, "d", "a@x.dev", "new_post", vars) // duplicate
	if len(s.sent) != 1 {
		t.Fatalf("sent %d", len(s.sent))
	}
	got := s.sent[0]
	if strings.ContainsAny(got.Subject, "\r\n") || !strings.Contains(got.Text, "https://x.dev/p/9") {
		t.Fatalf("message = %+v", got)
	}
	if err := m.Deliver(ctx, "e", "a@x.dev", "nope", nil); !errors.Is(err, application.ErrUnknownTemplate) {
		t.Fatalf("unknown template err = %v", err)
	}
}

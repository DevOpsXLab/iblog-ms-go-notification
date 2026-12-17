// Package mail renders notification emails and sends them over SMTP (or to
// the log when no SMTP server is configured).
package mail

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strings"
	"text/template"
	"time"

	"github.com/iBlog/iblog-ms-go-notification/internal/application"
)

type tpl struct{ subject, body *template.Template }

func must(subject, body string) tpl {
	return tpl{template.Must(template.New("s").Parse(subject)), template.Must(template.New("b").Parse(body))}
}

var footerTpl = template.Must(template.New("f").Parse(footer))

// Templates is keyed by SendEmail.template. Vars: username, actor_id,
// post_id, comment_id, excerpt, plus base_url added by the renderer.
var templates = map[string]tpl{
	"new_post": must(`New story: {{.excerpt}}`,
		"Hi {{.username}},\n\nA writer you subscribe to just published \"{{.excerpt}}\".\n\n{{.base_url}}/p/{{.post_id}}\n"),
	"comment": must(`New response to your story`,
		"Hi {{.username}},\n\nSomeone responded to your story:\n\n  {{.excerpt}}\n\n{{.base_url}}/p/{{.post_id}}#c{{.comment_id}}\n"),
	"follow": must(`You have a new follower`,
		"Hi {{.username}},\n\nYou have a new follower.\n\n{{.base_url}}/notifications\n"),
	"like": must(`Your story got a like`,
		"Hi {{.username}},\n\nSomeone liked your story.\n\n{{.base_url}}/p/{{.post_id}}\n"),
	"clap": must(`Your story got claps`,
		"Hi {{.username}},\n\nSomeone clapped for your story.\n\n{{.base_url}}/p/{{.post_id}}\n"),
	"comment_like": must(`Your response got a like`,
		"Hi {{.username}},\n\nSomeone liked your response.\n\n{{.base_url}}/p/{{.post_id}}#c{{.comment_id}}\n"),
	"reset_password": must(`Reset your password`,
		"Hi {{.username}},\n\nSomeone asked to reset your password. The link works for one hour:\n\n{{.base_url}}/reset-password?token={{.token}}\n\nIf it was not you, ignore this email.\n"),
	"password_changed": must(`Your password was changed`,
		"Hi {{.username}},\n\nYour password was just changed and every session was signed out.\nIf it was not you, reset your password now: {{.base_url}}/reset-password\n"),
	"mention": must(`You were mentioned`,
		"Hi {{.username}},\n\nSomeone mentioned you:\n\n  {{.excerpt}}\n\n{{.base_url}}/p/{{.post_id}}\n"),
	"verify_email": must(`Confirm your email`,
		"Hi {{.username}},\n\nConfirm your address:\n\n{{.base_url}}/verify-email?token={{.token}}\n"),
}

const footer = "{{if .unsubscribe}}\n--\nStop these emails: {{.base_url}}/unsubscribe?{{.unsubscribe}}\n{{end}}"

// Renderer fills templates; BaseURL is the public site root.
type Renderer struct{ BaseURL string }

func (r Renderer) Render(name, to string, vars map[string]string) (application.Message, error) {
	t, ok := templates[name]
	if !ok {
		return application.Message{}, fmt.Errorf("%w: %q", application.ErrUnknownTemplate, name)
	}
	data := map[string]string{"base_url": strings.TrimRight(r.BaseURL, "/")}
	for k, v := range vars {
		data[k] = v
	}
	var subj, body strings.Builder
	if err := t.subject.Execute(&subj, data); err != nil {
		return application.Message{}, err
	}
	if err := t.body.Execute(&body, data); err != nil {
		return application.Message{}, err
	}
	if err := footerTpl.Execute(&body, data); err != nil {
		return application.Message{}, err
	}
	// Header injection guard: a subject is one line.
	s := strings.NewReplacer("\r", " ", "\n", " ").Replace(subj.String())
	return application.Message{To: to, Subject: s, Text: body.String()}, nil
}

// SMTP sends through Addr ("host:port") with optional PLAIN auth.
type SMTP struct {
	Addr, From, User, Password string
	Timeout                    time.Duration
}

func (s SMTP) Send(ctx context.Context, m application.Message) error {
	if strings.ContainsAny(m.To, "\r\n") {
		return fmt.Errorf("mail: bad recipient")
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return err
	}
	var auth smtp.Auth
	if s.User != "" {
		auth = smtp.PlainAuth("", s.User, s.Password, host)
	}
	raw := "From: " + s.From + "\r\nTo: " + m.To + "\r\nSubject: " + m.Subject +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" +
		strings.ReplaceAll(m.Text, "\n", "\r\n")
	done := make(chan error, 1)
	go func() { done <- smtp.SendMail(s.Addr, auth, s.From, []string{m.To}, []byte(raw)) }()
	t := s.Timeout
	if t == 0 {
		t = 15 * time.Second
	}
	select {
	case err := <-done:
		return err
	case <-time.After(t):
		return fmt.Errorf("mail: smtp timeout")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Log "sends" to the log; used when SMTP_ADDR is empty (local, CI).
type Log struct{ L *slog.Logger }

func (l Log) Send(ctx context.Context, m application.Message) error {
	l.L.InfoContext(ctx, "email", "to", m.To, "subject", m.Subject)
	return nil
}

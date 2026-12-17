// Package postgres stores inboxes, preferences and the projections the
// notification context needs.
package postgres

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	notificationv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/notification/v1"
	"github.com/iBlog/iblog-ms-go-notification/internal/domain/notification"
	"github.com/iBlog/iblog-ms-go-notification/internal/domain/shared/errs"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/inbox"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/msg"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/outbox"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/pgxx"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/purgeack"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/topics"
)

const service = "notification"

type Store struct{ Pool *pgxpool.Pool }

var _ notification.Repository = (*Store)(nil)

func emailCmd(ctx context.Context, e notification.Email) outbox.Message {
	key := strconv.FormatInt(e.To.UserID, 10)
	return outbox.Message{
		Topic: topics.NotificationEmailCmd, Key: key, Type: "notification.email.send", TraceParent: msg.TraceParent(ctx),
		Payload: &notificationv1.EmailCommand{
			Meta: msg.CommandMeta(ctx, service, "notification.email.send", key),
			Command: &notificationv1.EmailCommand_Send{Send: &notificationv1.SendEmail{
				DedupeId: e.DedupeID, ToUserId: e.To.UserID, ToEmail: e.To.Email, Template: e.Template, Vars: e.Vars,
			}},
		},
	}
}

func (s *Store) Deliver(ctx context.Context, eventID string, acts []notification.Activity, emails []notification.Email) ([]int64, error) {
	var changed []int64
	err := pgxx.WithTx(ctx, s.Pool, func(tx pgx.Tx) error {
		changed = nil
		ok, err := inbox.Claim(ctx, tx, service, eventID)
		if err != nil || !ok {
			return err
		}
		for _, a := range acts {
			at := a.At
			if at.IsZero() {
				at = time.Now()
			}
			// Fold into the unread row of the same group, or open a new one.
			var id int64
			err := tx.QueryRow(ctx, `INSERT INTO notifications (user_id, kind, group_key, actor_id, post_id, comment_id, excerpt, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (user_id, group_key) WHERE read_at IS NULL
				DO UPDATE SET actor_id=EXCLUDED.actor_id, excerpt=EXCLUDED.excerpt, updated_at=EXCLUDED.updated_at
				RETURNING id`,
				a.Recipient, string(a.Kind), a.GroupKey(), a.Actor, a.PostID, a.CommentID, a.Trimmed(), at).Scan(&id)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `WITH ins AS (
					INSERT INTO notification_actors (notification_id, actor_id) VALUES ($1,$2) ON CONFLICT DO NOTHING RETURNING 1)
				UPDATE notifications SET actors = (SELECT count(*) FROM notification_actors WHERE notification_id=$1) + (SELECT count(*) FROM ins)
				WHERE id=$1`, id, a.Actor); err != nil {
				return err
			}
			changed = append(changed, a.Recipient)
		}
		if len(emails) == 0 {
			return nil
		}
		out := make([]outbox.Message, len(emails))
		for i, e := range emails {
			out[i] = emailCmd(ctx, e)
		}
		return outbox.Add(ctx, tx, out...)
	})
	return changed, err
}

func (s *Store) Preferences(ctx context.Context, userIDs []int64) (map[int64]notification.Preferences, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id, kind, in_app, email FROM preferences WHERE user_id = ANY($1)`, userIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]notification.Preferences{}
	for rows.Next() {
		var uid int64
		var p notification.Preference
		var k string
		if err := rows.Scan(&uid, &k, &p.InApp, &p.Email); err != nil {
			return nil, err
		}
		p.Kind = notification.Kind(k)
		if out[uid] == nil {
			out[uid] = notification.Preferences{}
		}
		out[uid][p.Kind] = p
	}
	return out, rows.Err()
}

func (s *Store) SavePreferences(ctx context.Context, userID int64, ps []notification.Preference) error {
	return pgxx.WithTx(ctx, s.Pool, func(tx pgx.Tx) error {
		for _, p := range ps {
			if _, err := tx.Exec(ctx, `INSERT INTO preferences (user_id, kind, in_app, email) VALUES ($1,$2,$3,$4)
				ON CONFLICT (user_id, kind) DO UPDATE SET in_app=EXCLUDED.in_app, email=EXCLUDED.email`,
				userID, string(p.Kind), p.InApp, p.Email); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Recipients(ctx context.Context, userIDs []int64) (map[int64]notification.Recipient, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id, username, email, verified FROM recipients WHERE user_id = ANY($1)`, userIDs)
	if err != nil {
		return nil, err
	}
	rs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (notification.Recipient, error) {
		var r notification.Recipient
		return r, row.Scan(&r.UserID, &r.Username, &r.Email, &r.Verified)
	})
	out := make(map[int64]notification.Recipient, len(rs))
	for _, r := range rs {
		out[r.UserID] = r
	}
	return out, err
}

func (s *Store) UpsertRecipient(ctx context.Context, r notification.Recipient) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO recipients (user_id, username, email) VALUES ($1,$2,$3)
		ON CONFLICT (user_id) DO UPDATE SET
			username = COALESCE(NULLIF(EXCLUDED.username,''), recipients.username),
			email    = COALESCE(NULLIF(EXCLUDED.email,''), recipients.email),
			verified = recipients.verified AND (EXCLUDED.email = '' OR EXCLUDED.email = recipients.email)`,
		r.UserID, r.Username, r.Email)
	return err
}

func (s *Store) VerifyEmail(ctx context.Context, userID int64) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO recipients (user_id, verified) VALUES ($1, true)
		ON CONFLICT (user_id) DO UPDATE SET verified = true`, userID)
	return err
}

// List pages newest first; the cursor is "<unix-nanos>.<id>".
func (s *Store) List(ctx context.Context, userID int64, unreadOnly bool, limit int, cursor string) ([]notification.Notification, string, error) {
	at, after := time.Now().Add(24*time.Hour), int64(1<<62)
	if cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		ns, id, ok := strings.Cut(string(b), ".")
		n, err1 := strconv.ParseInt(ns, 10, 64)
		i, err2 := strconv.ParseInt(id, 10, 64)
		if err != nil || !ok || err1 != nil || err2 != nil {
			return nil, "", errs.Invalid("notification.cursor_invalid", "cursor is not valid")
		}
		at, after = time.Unix(0, n), i
	}
	rows, err := s.Pool.Query(ctx, `SELECT id, kind, actor_id, actors, post_id, comment_id, excerpt, read_at IS NOT NULL, updated_at
		FROM notifications WHERE user_id=$1 AND (updated_at, id) < ($2, $3) AND (NOT $4 OR read_at IS NULL)
		ORDER BY updated_at DESC, id DESC LIMIT $5`, userID, at, after, unreadOnly, limit+1)
	if err != nil {
		return nil, "", err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (notification.Notification, error) {
		var n notification.Notification
		var k string
		err := row.Scan(&n.ID, &k, &n.ActorID, &n.Count, &n.PostID, &n.CommentID, &n.Excerpt, &n.Read, &n.UpdatedAt)
		n.Kind = notification.Kind(k)
		return n, err
	})
	if err != nil || len(items) <= limit {
		return items, "", err
	}
	items = items[:limit]
	last := items[limit-1]
	next := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(last.UpdatedAt.UnixNano(), 10) + "." + strconv.FormatInt(last.ID, 10)))
	return items, next, nil
}

func (s *Store) Unread(ctx context.Context, userID int64) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND read_at IS NULL`, userID).Scan(&n)
	return n, err
}

func (s *Store) MarkRead(ctx context.Context, userID int64, ids []int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE notifications SET read_at=now()
		WHERE user_id=$1 AND read_at IS NULL AND (coalesce(cardinality($2::bigint[]), 0) = 0 OR id = ANY($2))`, userID, ids)
	return err
}

func (s *Store) Subscribe(ctx context.Context, subscriberID, authorID int64, on bool) error {
	q := `DELETE FROM subscriptions WHERE author_id=$1 AND subscriber_id=$2`
	if on {
		q = `INSERT INTO subscriptions (author_id, subscriber_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`
	}
	_, err := s.Pool.Exec(ctx, q, authorID, subscriberID)
	return err
}

func (s *Store) Subscribers(ctx context.Context, authorID, after int64, limit int) ([]int64, error) {
	rows, err := s.Pool.Query(ctx, `SELECT subscriber_id FROM subscriptions
		WHERE author_id=$1 AND subscriber_id > $2 ORDER BY subscriber_id LIMIT $3`, authorID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) PurgeUser(ctx context.Context, userID int64) error {
	return pgxx.WithTx(ctx, s.Pool, func(tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM notifications WHERE user_id=$1`,
			`DELETE FROM notification_actors WHERE actor_id=$1`,
			// Rows where they were the only actor go; others keep a remaining actor.
			`DELETE FROM notifications n WHERE n.actor_id=$1
				AND NOT EXISTS (SELECT 1 FROM notification_actors a WHERE a.notification_id=n.id)`,
			`UPDATE notifications n SET
				actor_id = (SELECT max(a.actor_id) FROM notification_actors a WHERE a.notification_id=n.id),
				actors   = (SELECT count(*) FROM notification_actors a WHERE a.notification_id=n.id)
				WHERE n.actor_id=$1`,
			`DELETE FROM preferences WHERE user_id=$1`,
			`DELETE FROM recipients WHERE user_id=$1`,
			`DELETE FROM subscriptions WHERE author_id=$1 OR subscriber_id=$1`,
			`DELETE FROM silences WHERE user_id=$1 OR target_id=$1`,
		} {
			if _, err := tx.Exec(ctx, q, userID); err != nil {
				return err
			}
		}
		return outbox.Add(ctx, tx, purgeack.Ack(ctx, service, userID))
	})
}

// SentLog is the mailer's dedupe table.
type SentLog struct{ Pool *pgxpool.Pool }

func (s SentLog) Claim(ctx context.Context, id string) (bool, error) {
	t, err := s.Pool.Exec(ctx, `INSERT INTO sent_emails (dedupe_id) VALUES ($1) ON CONFLICT DO NOTHING`, id)
	return err == nil && t.RowsAffected() == 1, err
}

func (s SentLog) Release(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM sent_emails WHERE dedupe_id=$1`, id)
	return err
}

func (s *Store) UserIDs(ctx context.Context, usernames []string) ([]int64, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM recipients WHERE lower(username) = ANY($1) ORDER BY user_id`, usernames)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) Silence(ctx context.Context, userID, targetID int64, kind string, on bool) error {
	q := `DELETE FROM silences WHERE user_id=$1 AND target_id=$2 AND kind=$3`
	if on {
		q = `INSERT INTO silences (user_id, target_id, kind) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`
	}
	_, err := s.Pool.Exec(ctx, q, userID, targetID, kind)
	return err
}

func (s *Store) Silenced(ctx context.Context, actorID int64, recipients []int64) (map[int64]bool, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT user_id FROM silences WHERE target_id=$1 AND user_id = ANY($2)`, actorID, recipients)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

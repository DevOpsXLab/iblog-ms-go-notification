package postgres

import (
	"bytes"
	"context"
	"testing"

	"github.com/iBlog/iblog-ms-go-notification/internal/application"
	"github.com/iBlog/iblog-ms-go-notification/internal/domain/notification"
	"github.com/iBlog/iblog-ms-go-notification/internal/domain/shared/errs"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/links"
	"github.com/iBlog/iblog-ms-go-notification/internal/testkit"
	"github.com/iBlog/iblog-ms-go-notification/migrations"
)

type nopCache struct{ hits int }

func (c *nopCache) InvalidateUnread(context.Context, ...int64) { c.hits++ }

func TestNotificationFlow(t *testing.T) {
	pool := testkit.Postgres(t, migrations.FS)
	ctx := context.Background()
	store := &Store{Pool: pool}
	svc := &application.Service{Repo: store, Cache: &nopCache{}}

	like := func(id string, actor int64) error {
		return svc.Notify(ctx, id, notification.Activity{Recipient: 1, Kind: notification.Like, Actor: actor, PostID: 9})
	}
	_ = like("e1", 2)
	_ = like("e1", 2) // redelivery
	_ = like("e2", 3)
	_ = like("e3", 3) // same actor again
	_ = like("e4", 1) // own like
	items, _, err := svc.List(ctx, 1, false, 10, "")
	if err != nil || len(items) != 1 || items[0].Count != 2 || items[0].ActorID != 3 {
		t.Fatalf("folded likes = %+v %v", items, err)
	}

	// Reading closes the group; new activity opens a fresh row.
	if n, _ := svc.MarkRead(ctx, 1, nil); n != 0 {
		t.Fatalf("unread after mark = %d", n)
	}
	_ = like("e5", 4)
	if all, _, _ := svc.List(ctx, 1, false, 0, ""); len(all) != 2 { // limit 0 = default page, not 1
		t.Fatalf("default page = %d items", len(all))
	}
	if n, _ := svc.Unread(ctx, 1); n != 1 {
		t.Fatalf("unread = %d", n)
	}

	// Preferences: likes off in-app means nothing new is stored.
	if _, err := svc.UpdatePreferences(ctx, 1, []notification.Preference{{Kind: notification.Like}}); err != nil {
		t.Fatal(err)
	}
	_ = svc.Notify(ctx, "e6", notification.Activity{Recipient: 1, Kind: notification.Like, Actor: 5, PostID: 10})
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE post_id=10`); c != 0 {
		t.Fatalf("muted kind stored %d", c)
	}

	// New post: subscribers get in-app rows; only verified addresses get mail; once per post.
	for _, uid := range []int64{20, 21} {
		_ = store.UpsertRecipient(ctx, notification.Recipient{UserID: uid, Username: "u", Email: "u@example.com"})
		_ = svc.Subscribe(ctx, uid, 7, true)
	}
	_ = svc.EmailVerified(ctx, 20)
	_ = svc.PostPublished(ctx, 100, 7, "Hello")
	_ = svc.PostPublished(ctx, 100, 7, "Hello") // re-publish
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE kind='new_post'`); c != 2 {
		t.Fatalf("new_post rows = %d", c)
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM outbox WHERE topic='notification.email.cmd.v1'`); c != 1 {
		t.Fatalf("emails = %d", c)
	}
	// Email change drops verification.
	_ = store.UpsertRecipient(ctx, notification.Recipient{UserID: 20, Email: "new@example.com"})
	if r, _ := store.Recipients(ctx, []int64{20}); r[20].Verified {
		t.Fatal("new email still verified")
	}

	// Purge actor 3: removed from user 1's folded row; then purge user 1 entirely.
	if err := svc.PurgeUser(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE actor_id=3`); c != 0 {
		t.Fatalf("actor 3 rows = %d", c)
	}
	_ = svc.PurgeUser(ctx, 1)
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE user_id=1`); c != 0 {
		t.Fatalf("user 1 rows = %d", c)
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM outbox WHERE topic='account.purge.v1'`); c != 2 {
		t.Fatalf("acks = %d", c)
	}

	// Mailer dedupe claims once and releases on failure.
	sl := SentLog{Pool: pool}
	if ok, _ := sl.Claim(ctx, "d1"); !ok {
		t.Fatal("first claim")
	}
	if ok, _ := sl.Claim(ctx, "d1"); ok {
		t.Fatal("second claim")
	}
	_ = sl.Release(ctx, "d1")
	if ok, _ := sl.Claim(ctx, "d1"); !ok {
		t.Fatal("claim after release")
	}
}

func TestPasswordChangedNotice(t *testing.T) {
	pool := testkit.Postgres(t, migrations.FS)
	ctx := context.Background()
	store := &Store{Pool: pool}
	svc := &application.Service{Repo: store, Cache: &nopCache{}}
	_ = store.UpsertRecipient(ctx, notification.Recipient{UserID: 5, Username: "ali", Email: "ali@example.com"})
	for range 2 { // redelivery sends once
		if err := svc.PasswordChanged(ctx, "ev-1", 5); err != nil {
			t.Fatal(err)
		}
	}
	_ = svc.PasswordChanged(ctx, "ev-2", 99) // unknown user: nothing
	if c := testkit.Count(t, pool, `SELECT count(*) FROM outbox WHERE topic='notification.email.cmd.v1'`); c != 1 {
		t.Fatalf("notices = %d", c)
	}
}

func TestMentionsAndSilences(t *testing.T) {
	pool := testkit.Postgres(t, migrations.FS)
	ctx := context.Background()
	store := &Store{Pool: pool}
	svc := &application.Service{Repo: store, Cache: &nopCache{}}
	for id, name := range map[int64]string{1: "Ann", 2: "bob", 3: "cat", 9: "author"} {
		_ = store.UpsertRecipient(ctx, notification.Recipient{UserID: id, Username: name})
	}
	// cat mutes the commenter (2).
	_ = svc.Silence(ctx, 3, 2, "RELATION_KIND_MUTE", true)

	// bob comments on author 9's post mentioning ann, cat, the author and a stranger.
	if err := svc.Mentioned(ctx, "ev1", 2, 10, 50, "hi", []string{"ann", "cat", "author", "nobody"}, 9); err != nil {
		t.Fatal(err)
	}
	_ = svc.Mentioned(ctx, "ev1", 2, 10, 50, "hi", []string{"ann"}, 9) // redelivery
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE kind='mention'`); c != 1 {
		t.Fatalf("mentions = %d (want only ann)", c)
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE kind='mention' AND user_id=1`); c != 1 {
		t.Fatal("ann not told")
	}
	// Silences cover every kind, and clear again.
	_ = svc.Notify(ctx, "ev2", notification.Activity{Recipient: 3, Kind: notification.Follow, Actor: 2})
	_ = svc.Silence(ctx, 3, 2, "RELATION_KIND_MUTE", false)
	_ = svc.Notify(ctx, "ev3", notification.Activity{Recipient: 3, Kind: notification.Like, Actor: 2, PostID: 7})
	if c := testkit.Count(t, pool, `SELECT count(*) FROM notifications WHERE user_id=3`); c != 1 {
		t.Fatalf("cat rows = %d", c)
	}
}

func TestUnsubscribeLink(t *testing.T) {
	pool := testkit.Postgres(t, migrations.FS)
	ctx := context.Background()
	store := &Store{Pool: pool}
	signer := links.HMAC{Key: []byte("k")}
	svc := &application.Service{Repo: store, Cache: &nopCache{}, Links: signer}
	_ = store.UpsertRecipient(ctx, notification.Recipient{UserID: 1, Username: "ann", Email: "a@x.dev"})
	_ = store.VerifyEmail(ctx, 1)

	_ = svc.Notify(ctx, "e1", notification.Activity{Recipient: 1, Kind: notification.Comment, Actor: 2, PostID: 5, CommentID: 6})
	var payload []byte
	_ = pool.QueryRow(ctx, `SELECT payload FROM outbox WHERE topic='notification.email.cmd.v1'`).Scan(&payload)
	if !bytes.Contains(payload, []byte("a=comment")) {
		t.Fatal("email has no unsubscribe link")
	}

	if err := svc.UnsubscribeByLink(ctx, 1, notification.Comment, "forged"); !errs.Is(err, "notification.link_invalid") {
		t.Fatalf("forged: %v", err)
	}
	if err := svc.UnsubscribeByLink(ctx, 1, notification.Comment, signer.Sign(1, notification.Comment)); err != nil {
		t.Fatal(err)
	}
	ps, _ := svc.Preferences(ctx, 1)
	for _, p := range ps {
		if p.Kind == notification.Comment && (p.Email || !p.InApp) {
			t.Fatalf("pref = %+v", p)
		}
	}
}

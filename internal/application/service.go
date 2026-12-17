// Package application holds the notification context's use cases.
package application

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"

	"github.com/iBlog/iblog-ms-go-notification/internal/domain/notification"
	"github.com/iBlog/iblog-ms-go-notification/internal/domain/shared/errs"
)

// Cache drops cached unread counts after inboxes change.
type Cache interface {
	InvalidateUnread(ctx context.Context, userIDs ...int64)
}

// LinkSigner signs one-click unsubscribe links (HMAC in infrastructure).
type LinkSigner interface {
	Sign(userID int64, kind notification.Kind) string
	Valid(userID int64, kind notification.Kind, sig string) bool
}

type Service struct {
	Repo  notification.Repository
	Cache Cache
	Links LinkSigner
}

// SubscriberBatch is how many subscribers one new-post delivery covers.
const SubscriberBatch = 500

// Notify delivers activity caused by one event, honouring each recipient's
// preferences. Redelivery of eventID is a no-op.
func (s *Service) Notify(ctx context.Context, eventID string, acts ...notification.Activity) error {
	acts = slices.DeleteFunc(acts, func(a notification.Activity) bool { return !a.Worth() })
	if len(acts) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(acts))
	for _, a := range acts {
		ids = append(ids, a.Recipient)
	}
	// Nobody hears from someone they block or mute.
	silenced, err := s.Repo.Silenced(ctx, acts[0].Actor, ids)
	if err != nil {
		return err
	}
	acts = slices.DeleteFunc(acts, func(a notification.Activity) bool { return silenced[a.Recipient] })
	if len(acts) == 0 {
		return nil
	}
	prefs, err := s.Repo.Preferences(ctx, ids)
	if err != nil {
		return err
	}
	var mailTo []int64
	for _, a := range acts {
		if prefs[a.Recipient].For(a.Kind).Email {
			mailTo = append(mailTo, a.Recipient)
		}
	}
	rcpts := map[int64]notification.Recipient{}
	if len(mailTo) > 0 {
		if rcpts, err = s.Repo.Recipients(ctx, mailTo); err != nil {
			return err
		}
	}
	inApp := make([]notification.Activity, 0, len(acts))
	var emails []notification.Email
	for _, a := range acts {
		p := prefs[a.Recipient].For(a.Kind)
		if p.InApp {
			inApp = append(inApp, a)
		}
		if r, ok := rcpts[a.Recipient]; p.Email && ok && r.CanEmail() {
			emails = append(emails, s.email(eventID, r, a))
		}
	}
	changed, err := s.Repo.Deliver(ctx, eventID, inApp, emails)
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		s.Cache.InvalidateUnread(ctx, changed...)
	}
	return nil
}

func (s *Service) email(eventID string, r notification.Recipient, a notification.Activity) notification.Email {
	id := func(v int64) string { return strconv.FormatInt(v, 10) }
	unsub := ""
	if s.Links != nil {
		// Parameter names match the web client's /unsubscribe page (s, a, sig).
		unsub = url.Values{"s": {id(r.UserID)}, "a": {string(a.Kind)}, "sig": {s.Links.Sign(r.UserID, a.Kind)}}.Encode()
	}
	return notification.Email{
		DedupeID: eventID + ":" + id(r.UserID),
		To:       r,
		Template: string(a.Kind),
		Vars: map[string]string{
			"username": r.Username, "actor_id": id(a.Actor), "post_id": id(a.PostID),
			"comment_id": id(a.CommentID), "excerpt": a.Trimmed(), "unsubscribe": unsub,
		},
	}
}

// PostPublished tells the author's email subscribers, one batch per inbox
// key. Keys depend only on the post, so a re-publish never notifies twice.
func (s *Service) PostPublished(ctx context.Context, postID, authorID int64, title string) error {
	var after int64
	for {
		ids, err := s.Repo.Subscribers(ctx, authorID, after, SubscriberBatch)
		if err != nil || len(ids) == 0 {
			return err
		}
		acts := make([]notification.Activity, len(ids))
		for i, uid := range ids {
			acts[i] = notification.Activity{Recipient: uid, Kind: notification.NewPost, Actor: authorID, PostID: postID, Excerpt: title}
		}
		key := "new_post:" + strconv.FormatInt(postID, 10) + ":" + strconv.FormatInt(after, 10)
		if err := s.Notify(ctx, key, acts...); err != nil {
			return err
		}
		if len(ids) < SubscriberBatch {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// PasswordChanged sends a security notice to the account's address (verified
// or not: the owner must hear about it either way).
func (s *Service) PasswordChanged(ctx context.Context, eventID string, userID int64) error {
	rs, err := s.Repo.Recipients(ctx, []int64{userID})
	if err != nil {
		return err
	}
	r, ok := rs[userID]
	if !ok || r.Email == "" {
		return nil
	}
	_, err = s.Repo.Deliver(ctx, eventID, nil, []notification.Email{{
		DedupeID: eventID, To: r, Template: "password_changed", Vars: map[string]string{"username": r.Username},
	}})
	return err
}

// Mentioned tells users @mentioned by actor in a post or comment. skip
// lists recipients who already hear about it another way (post author on a
// comment).
func (s *Service) Mentioned(ctx context.Context, eventID string, actor, postID, commentID int64, excerpt string, names []string, skip ...int64) error {
	if len(names) == 0 {
		return nil
	}
	ids, err := s.Repo.UserIDs(ctx, names)
	if err != nil {
		return err
	}
	acts := make([]notification.Activity, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(skip, id) {
			acts = append(acts, notification.Activity{Recipient: id, Kind: notification.Mention, Actor: actor,
				PostID: postID, CommentID: commentID, Excerpt: excerpt})
		}
	}
	return s.Notify(ctx, eventID+":mention", acts...)
}

// Silence follows social.v1 block/mute changes.
func (s *Service) Silence(ctx context.Context, userID, targetID int64, kind string, on bool) error {
	return s.Repo.Silence(ctx, userID, targetID, kind, on)
}

// UnsubscribeByLink turns off email for one kind from a signed footer link,
// without signing in. In-app delivery is left as it was.
func (s *Service) UnsubscribeByLink(ctx context.Context, userID int64, kind notification.Kind, sig string) error {
	if s.Links == nil || !kind.Valid() || !s.Links.Valid(userID, kind, sig) {
		return errs.Invalid("notification.link_invalid", "this unsubscribe link is not valid")
	}
	m, err := s.Repo.Preferences(ctx, []int64{userID})
	if err != nil {
		return err
	}
	p := m[userID].For(kind)
	p.Email = false
	return s.Repo.SavePreferences(ctx, userID, []notification.Preference{p})
}

func (s *Service) Subscribe(ctx context.Context, subscriberID, authorID int64, on bool) error {
	return s.Repo.Subscribe(ctx, subscriberID, authorID, on)
}

// UpsertRecipient keeps identity's username and email; an empty email keeps
// the stored one.
func (s *Service) UpsertRecipient(ctx context.Context, r notification.Recipient) error {
	return s.Repo.UpsertRecipient(ctx, r)
}

func (s *Service) EmailVerified(ctx context.Context, userID int64) error {
	return s.Repo.VerifyEmail(ctx, userID)
}

func (s *Service) List(ctx context.Context, userID int64, unreadOnly bool, limit int, cursor string) ([]notification.Notification, string, error) {
	return s.Repo.List(ctx, userID, unreadOnly, min(max(cmp.Or(limit, 20), 1), 50), cursor)
}

func (s *Service) Unread(ctx context.Context, userID int64) (int64, error) {
	return s.Repo.Unread(ctx, userID)
}

// MarkRead marks ids (all when empty) read and returns the new unread count.
func (s *Service) MarkRead(ctx context.Context, userID int64, ids []int64) (int64, error) {
	if len(ids) > 200 {
		ids = ids[:200]
	}
	if err := s.Repo.MarkRead(ctx, userID, ids); err != nil {
		return 0, err
	}
	s.Cache.InvalidateUnread(ctx, userID)
	return s.Repo.Unread(ctx, userID)
}

func (s *Service) Preferences(ctx context.Context, userID int64) ([]notification.Preference, error) {
	m, err := s.Repo.Preferences(ctx, []int64{userID})
	if err != nil {
		return nil, err
	}
	return m[userID].List(), nil
}

func (s *Service) UpdatePreferences(ctx context.Context, userID int64, ps []notification.Preference) ([]notification.Preference, error) {
	if err := notification.Validate(ps); err != nil {
		return nil, err
	}
	if err := s.Repo.SavePreferences(ctx, userID, ps); err != nil {
		return nil, err
	}
	return s.Preferences(ctx, userID)
}

// PurgeUser removes the user's inbox, settings and address, drops them as an
// actor from others' inboxes, and acks the purge saga.
func (s *Service) PurgeUser(ctx context.Context, userID int64) error {
	if err := s.Repo.PurgeUser(ctx, userID); err != nil {
		return err
	}
	s.Cache.InvalidateUnread(ctx, userID)
	return nil
}

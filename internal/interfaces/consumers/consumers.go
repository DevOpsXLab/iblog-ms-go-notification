// Package consumers feeds Kafka messages to the notification context.
package consumers

import (
	"context"
	"errors"
	"fmt"

	"github.com/twmb/franz-go/pkg/kgo"

	contentv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/engagement/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/identity/v1"
	notificationv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/notification/v1"
	socialv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/social/v1"
	"github.com/iBlog/iblog-ms-go-notification/internal/application"
	n "github.com/iBlog/iblog-ms-go-notification/internal/domain/notification"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/kafkax"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/purgeack"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/topics"
)

// Topics feed inboxes and projections (group "notification").
var Topics = []string{topics.Engagement, topics.Social, topics.ContentPost, topics.IdentityUser, topics.AccountPurge}

// MailTopics are read by the mailer (group "notification-mailer"), so slow
// SMTP never holds up inbox delivery.
var MailTopics = []string{topics.NotificationEmailCmd}

type Handlers struct{ App *application.Service }

// Handle is idempotent: deliveries are claimed per event id, projections are
// upserts, and the purge deletes nothing the second time.
func (h Handlers) Handle(ctx context.Context, rec *kgo.Record) error {
	switch kafkax.BaseTopic(rec.Topic) {
	case topics.Engagement:
		var m engagementv1.EngagementEvent
		if err := kafkax.Decode(rec, &m); err != nil {
			return err
		}
		id, at := m.GetMeta().GetEventId(), m.GetMeta().GetOccurredAt().AsTime()
		switch {
		case m.GetLiked() != nil:
			e := m.GetLiked()
			return h.App.Notify(ctx, id, n.Activity{Recipient: e.GetAuthorId(), Kind: n.Like, Actor: e.GetUserId(), PostID: e.GetPostId(), At: at})
		case m.GetClapped() != nil:
			e := m.GetClapped()
			return h.App.Notify(ctx, id, n.Activity{Recipient: e.GetAuthorId(), Kind: n.Clap, Actor: e.GetUserId(), PostID: e.GetPostId(), At: at})
		case m.GetCommentAdded() != nil:
			e := m.GetCommentAdded()
			if err := h.App.Notify(ctx, id, n.Activity{Recipient: e.GetPostAuthorId(), Kind: n.Comment, Actor: e.GetAuthorId(),
				PostID: e.GetPostId(), CommentID: e.GetCommentId(), Excerpt: e.GetExcerpt(), At: at}); err != nil {
				return err
			}
			// The post author already hears about the comment itself.
			return h.App.Mentioned(ctx, id, e.GetAuthorId(), e.GetPostId(), e.GetCommentId(), e.GetExcerpt(), e.GetMentions(), e.GetPostAuthorId())
		case m.GetCommentEdited() != nil:
			e := m.GetCommentEdited()
			return h.App.Mentioned(ctx, id, e.GetAuthorId(), e.GetPostId(), e.GetCommentId(), "", e.GetMentions())
		case m.GetCommentLiked() != nil:
			e := m.GetCommentLiked()
			return h.App.Notify(ctx, id, n.Activity{Recipient: e.GetCommentAuthorId(), Kind: n.CommentLike, Actor: e.GetUserId(),
				PostID: e.GetPostId(), CommentID: e.GetCommentId(), At: at})
		}
	case topics.Social:
		var m socialv1.SocialEvent
		if err := kafkax.Decode(rec, &m); err != nil {
			return err
		}
		switch {
		case m.GetFollowed() != nil:
			e := m.GetFollowed()
			return h.App.Notify(ctx, m.GetMeta().GetEventId(), n.Activity{Recipient: e.GetFolloweeId(), Kind: n.Follow,
				Actor: e.GetFollowerId(), At: m.GetMeta().GetOccurredAt().AsTime()})
		case m.GetSubscribed() != nil:
			return h.App.Subscribe(ctx, m.GetSubscribed().GetSubscriberId(), m.GetSubscribed().GetAuthorId(), true)
		case m.GetUnsubscribed() != nil:
			return h.App.Subscribe(ctx, m.GetUnsubscribed().GetSubscriberId(), m.GetUnsubscribed().GetAuthorId(), false)
		case m.GetRelationSet() != nil:
			e := m.GetRelationSet()
			return h.App.Silence(ctx, e.GetUserId(), e.GetTargetId(), e.GetKind().String(), true)
		case m.GetRelationCleared() != nil:
			e := m.GetRelationCleared()
			return h.App.Silence(ctx, e.GetUserId(), e.GetTargetId(), e.GetKind().String(), false)
		}
	case topics.ContentPost:
		var m contentv1.PostEvent
		if err := kafkax.Decode(rec, &m); err != nil {
			return err
		}
		id := m.GetMeta().GetEventId()
		if e := m.GetPublished(); e != nil {
			if err := h.App.Mentioned(ctx, id, e.GetAuthorId(), e.GetPostId(), 0, e.GetTitle(), e.GetMentions()); err != nil {
				return err
			}
			return h.App.PostPublished(ctx, e.GetPostId(), e.GetAuthorId(), e.GetTitle())
		}
		if e := m.GetUpdated(); e != nil {
			return h.App.Mentioned(ctx, id, e.GetAuthorId(), e.GetPostId(), 0, e.GetTitle(), e.GetMentions())
		}
	case topics.IdentityUser:
		var m identityv1.UserEvent
		if err := kafkax.Decode(rec, &m); err != nil {
			return err
		}
		switch {
		case m.GetRegistered() != nil:
			e := m.GetRegistered()
			return h.App.UpsertRecipient(ctx, n.Recipient{UserID: e.GetUserId(), Username: e.GetUsername(), Email: e.GetEmail()})
		case m.GetProfileUpdated() != nil:
			e := m.GetProfileUpdated()
			return h.App.UpsertRecipient(ctx, n.Recipient{UserID: e.GetUserId(), Username: e.GetUsername()})
		case m.GetPasswordChanged() != nil:
			return h.App.PasswordChanged(ctx, m.GetMeta().GetEventId(), m.GetPasswordChanged().GetUserId())
		case m.GetEmailVerified() != nil:
			return h.App.EmailVerified(ctx, m.GetEmailVerified().GetUserId())
		}
	case topics.AccountPurge:
		userID, ok, err := purgeack.Requested(rec, "notification")
		if err != nil || !ok {
			return err
		}
		return h.App.PurgeUser(ctx, userID)
	default:
		return kafkax.Permanent(fmt.Errorf("notification: unexpected topic %s", rec.Topic))
	}
	return nil
}

// Mail handles notification.email.cmd.v1.
type Mail struct{ Mailer *application.Mailer }

func (h Mail) Handle(ctx context.Context, rec *kgo.Record) error {
	var m notificationv1.EmailCommand
	if err := kafkax.Decode(rec, &m); err != nil {
		return err
	}
	c := m.GetSend()
	if c == nil {
		return nil
	}
	err := h.Mailer.Deliver(ctx, c.GetDedupeId(), c.GetToEmail(), c.GetTemplate(), c.GetVars())
	if errors.Is(err, application.ErrUnknownTemplate) {
		return kafkax.Permanent(err)
	}
	return err
}

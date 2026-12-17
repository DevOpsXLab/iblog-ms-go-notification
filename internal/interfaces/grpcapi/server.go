// Package grpcapi exposes the notification context as NotificationService.
package grpcapi

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	notificationv1 "github.com/iBlog/iblog-ms-go-notification/gen/iblog/notification/v1"
	"github.com/iBlog/iblog-ms-go-notification/internal/application"
	"github.com/iBlog/iblog-ms-go-notification/internal/domain/notification"
	"github.com/iBlog/iblog-ms-go-notification/internal/infrastructure/cachex"
	"github.com/iBlog/iblog-ms-go-notification/internal/interfaces/grpcx"
)

// unreadTTL bounds staleness for bulk deliveries that skip invalidation.
const unreadTTL = 30 * time.Second

func unreadKey(uid int64) string { return "unread:" + strconv.FormatInt(uid, 10) }

// Cache holds unread counts: clients poll them on every page.
type Cache struct {
	C   *cachex.Cache
	Log *slog.Logger
}

func (c Cache) InvalidateUnread(ctx context.Context, userIDs ...int64) {
	keys := make([]string, len(userIDs))
	for i, id := range userIDs {
		keys[i] = unreadKey(id)
	}
	if err := c.C.Del(ctx, keys...); err != nil {
		c.Log.WarnContext(ctx, "cache invalidate", "err", err)
	}
}

type Server struct {
	notificationv1.UnimplementedNotificationServiceServer
	App   *application.Service
	Cache *cachex.Cache
}

var kinds = map[notification.Kind]notificationv1.Kind{
	notification.Follow: notificationv1.Kind_KIND_FOLLOW, notification.Like: notificationv1.Kind_KIND_LIKE,
	notification.Clap: notificationv1.Kind_KIND_CLAP, notification.Comment: notificationv1.Kind_KIND_COMMENT,
	notification.CommentLike: notificationv1.Kind_KIND_COMMENT_LIKE, notification.NewPost: notificationv1.Kind_KIND_NEW_POST,
	notification.Mention: notificationv1.Kind_KIND_MENTION,
}

func kindFromProto(k notificationv1.Kind) notification.Kind {
	for d, p := range kinds {
		if p == k {
			return d
		}
	}
	return ""
}

func me(ctx context.Context) (int64, error) {
	c, err := grpcx.RequireUser(ctx)
	if err != nil {
		return 0, err
	}
	return c.UserID, nil
}

func (s *Server) ListNotifications(ctx context.Context, r *notificationv1.ListNotificationsRequest) (*notificationv1.ListNotificationsResponse, error) {
	uid, err := me(ctx)
	if err != nil {
		return nil, err
	}
	items, next, err := s.App.List(ctx, uid, r.GetUnreadOnly(), int(r.GetLimit()), r.GetCursor())
	if err != nil {
		return nil, err
	}
	out := make([]*notificationv1.Notification, len(items))
	for i, n := range items {
		out[i] = &notificationv1.Notification{
			Id: n.ID, Kind: kinds[n.Kind], ActorId: n.ActorID, Count: int32(n.Count), PostId: n.PostID,
			CommentId: n.CommentID, Excerpt: n.Excerpt, Read: n.Read, UpdatedAt: timestamppb.New(n.UpdatedAt),
		}
	}
	return &notificationv1.ListNotificationsResponse{Notifications: out, NextCursor: next}, nil
}

func (s *Server) UnreadCount(ctx context.Context, _ *notificationv1.UnreadCountRequest) (*notificationv1.UnreadCountResponse, error) {
	uid, err := me(ctx)
	if err != nil {
		return nil, err
	}
	return cachex.Get(ctx, s.Cache, unreadKey(uid), unreadTTL, &notificationv1.UnreadCountResponse{},
		func(ctx context.Context) (*notificationv1.UnreadCountResponse, error) {
			n, err := s.App.Unread(ctx, uid)
			return &notificationv1.UnreadCountResponse{Count: n}, err
		})
}

func (s *Server) MarkRead(ctx context.Context, r *notificationv1.MarkReadRequest) (*notificationv1.MarkReadResponse, error) {
	uid, err := me(ctx)
	if err != nil {
		return nil, err
	}
	n, err := s.App.MarkRead(ctx, uid, r.GetIds())
	if err != nil {
		return nil, err
	}
	return &notificationv1.MarkReadResponse{Unread: n}, nil
}

func prefsProto(ps []notification.Preference) []*notificationv1.Preference {
	out := make([]*notificationv1.Preference, len(ps))
	for i, p := range ps {
		out[i] = &notificationv1.Preference{Kind: kinds[p.Kind], InApp: p.InApp, Email: p.Email}
	}
	return out
}

func (s *Server) GetPreferences(ctx context.Context, _ *notificationv1.GetPreferencesRequest) (*notificationv1.GetPreferencesResponse, error) {
	uid, err := me(ctx)
	if err != nil {
		return nil, err
	}
	ps, err := s.App.Preferences(ctx, uid)
	if err != nil {
		return nil, err
	}
	return &notificationv1.GetPreferencesResponse{Preferences: prefsProto(ps)}, nil
}

func (s *Server) UpdatePreferences(ctx context.Context, r *notificationv1.UpdatePreferencesRequest) (*notificationv1.UpdatePreferencesResponse, error) {
	uid, err := me(ctx)
	if err != nil {
		return nil, err
	}
	in := make([]notification.Preference, len(r.GetPreferences()))
	for i, p := range r.GetPreferences() {
		in[i] = notification.Preference{Kind: kindFromProto(p.GetKind()), InApp: p.GetInApp(), Email: p.GetEmail()}
	}
	ps, err := s.App.UpdatePreferences(ctx, uid, in)
	if err != nil {
		return nil, err
	}
	return &notificationv1.UpdatePreferencesResponse{Preferences: prefsProto(ps)}, nil
}

func (s *Server) UnsubscribeByLink(ctx context.Context, r *notificationv1.UnsubscribeByLinkRequest) (*notificationv1.UnsubscribeByLinkResponse, error) {
	return &notificationv1.UnsubscribeByLinkResponse{}, s.App.UnsubscribeByLink(ctx, r.GetUserId(), kindFromProto(r.GetKind()), r.GetSignature())
}

// Package notification is the notification context's domain: what is worth
// telling a user, how repeated activity folds into one row, and the user's
// delivery preferences.
package notification

import (
	"context"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/iBlog/iblog-ms-go-notification/internal/domain/shared/errs"
)

type Kind string

const (
	Follow      Kind = "follow"
	Like        Kind = "like"
	Clap        Kind = "clap"
	Comment     Kind = "comment"
	CommentLike Kind = "comment_like"
	NewPost     Kind = "new_post"
	Mention     Kind = "mention"
)

// Kinds lists every kind in display order.
var Kinds = []Kind{Follow, Like, Clap, Comment, CommentLike, NewPost, Mention}

func (k Kind) Valid() bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

const maxExcerpt = 140

// Activity is one thing that happened to Recipient, caused by Actor.
type Activity struct {
	Recipient int64
	Kind      Kind
	Actor     int64
	PostID    int64
	CommentID int64
	Excerpt   string
	At        time.Time
}

// Worth reports whether the activity should reach the recipient at all:
// nobody is told about their own actions.
func (a Activity) Worth() bool {
	return a.Recipient > 0 && a.Actor > 0 && a.Recipient != a.Actor && a.Kind.Valid()
}

// GroupKey folds activity of the same kind on the same target into one unread
// row ("Ann and 4 others liked your post"). Comments are never folded: each
// carries its own text.
func (a Activity) GroupKey() string {
	switch a.Kind {
	case Follow:
		return string(Follow)
	case Like, Clap, NewPost:
		return string(a.Kind) + ":" + strconv.FormatInt(a.PostID, 10)
	case CommentLike:
		return string(a.Kind) + ":" + strconv.FormatInt(a.CommentID, 10)
	case Mention:
		return string(a.Kind) + ":" + strconv.FormatInt(a.PostID, 10) + ":" + strconv.FormatInt(a.CommentID, 10)
	default:
		return string(a.Kind) + ":" + strconv.FormatInt(a.CommentID, 10) + ":" + strconv.FormatInt(a.Actor, 10)
	}
}

// Trimmed returns the excerpt cut to maxExcerpt runes.
func (a Activity) Trimmed() string {
	if utf8.RuneCountInString(a.Excerpt) <= maxExcerpt {
		return a.Excerpt
	}
	r := []rune(a.Excerpt)
	return string(r[:maxExcerpt-1]) + "…"
}

// Notification is one row in a user's inbox.
type Notification struct {
	ID        int64
	Kind      Kind
	ActorID   int64
	Count     int
	PostID    int64
	CommentID int64
	Excerpt   string
	Read      bool
	UpdatedAt time.Time
}

// Preference says where a kind is delivered.
type Preference struct {
	Kind  Kind
	InApp bool
	Email bool
}

// Default delivery: everything in-app; email only for what a reader would
// miss (new posts from subscriptions, comments on their work).
func Default(k Kind) Preference {
	return Preference{Kind: k, InApp: true, Email: k == NewPost || k == Comment || k == Mention}
}

// Preferences is a user's settings with defaults filled in.
type Preferences map[Kind]Preference

func (p Preferences) For(k Kind) Preference {
	if x, ok := p[k]; ok {
		return x
	}
	return Default(k)
}

// List returns all kinds in display order.
func (p Preferences) List() []Preference {
	out := make([]Preference, len(Kinds))
	for i, k := range Kinds {
		out[i] = p.For(k)
	}
	return out
}

// Validate rejects unknown kinds in an update.
func Validate(ps []Preference) error {
	for _, x := range ps {
		if !x.Kind.Valid() {
			return errs.Invalid("notification.kind_invalid", "unknown notification kind")
		}
	}
	return nil
}

// Recipient is what this context knows about a user for email.
type Recipient struct {
	UserID   int64
	Username string
	Email    string
	Verified bool
}

// CanEmail: mail goes only to confirmed addresses.
func (r *Recipient) CanEmail() bool { return r != nil && r.Email != "" && r.Verified }

// Email is one message to hand to the mailer.
type Email struct {
	DedupeID string
	To       Recipient
	Template string
	Vars     map[string]string
}

// Repository stores inboxes, preferences and the identity/social projections.
type Repository interface {
	// Deliver applies one event exactly once (eventID is the inbox key): it
	// folds acts into inboxes and enqueues emails, all in one transaction.
	// It returns the recipients whose unread count changed.
	Deliver(ctx context.Context, eventID string, acts []Activity, emails []Email) ([]int64, error)
	Preferences(ctx context.Context, userIDs []int64) (map[int64]Preferences, error)
	SavePreferences(ctx context.Context, userID int64, ps []Preference) error
	Recipients(ctx context.Context, userIDs []int64) (map[int64]Recipient, error)
	UpsertRecipient(ctx context.Context, r Recipient) error
	VerifyEmail(ctx context.Context, userID int64) error
	List(ctx context.Context, userID int64, unreadOnly bool, limit int, cursor string) ([]Notification, string, error)
	Unread(ctx context.Context, userID int64) (int64, error)
	MarkRead(ctx context.Context, userID int64, ids []int64) error
	Subscribe(ctx context.Context, subscriberID, authorID int64, on bool) error
	// Subscribers pages an author's email subscribers by user id.
	Subscribers(ctx context.Context, authorID, after int64, limit int) ([]int64, error)
	PurgeUser(ctx context.Context, userID int64) error
	// UserIDs resolves lower-cased usernames to ids (unknown names drop out).
	UserIDs(ctx context.Context, usernames []string) ([]int64, error)
	// Silence records (on) or clears that userID blocks or mutes targetID.
	Silence(ctx context.Context, userID, targetID int64, kind string, on bool) error
	// Silenced returns which recipients block or mute actorID.
	Silenced(ctx context.Context, actorID int64, recipients []int64) (map[int64]bool, error)
}

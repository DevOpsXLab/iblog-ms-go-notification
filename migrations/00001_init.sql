-- +goose Up
CREATE TABLE notifications (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT      NOT NULL,
    kind       TEXT        NOT NULL,
    group_key  TEXT        NOT NULL,
    actor_id   BIGINT      NOT NULL,
    actors     INT         NOT NULL DEFAULT 1,
    post_id    BIGINT      NOT NULL DEFAULT 0,
    comment_id BIGINT      NOT NULL DEFAULT 0,
    excerpt    TEXT        NOT NULL DEFAULT '',
    read_at    TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- At most one unread row per group: new activity folds into it.
CREATE UNIQUE INDEX notifications_unread_group ON notifications (user_id, group_key) WHERE read_at IS NULL;
CREATE INDEX notifications_feed_idx ON notifications (user_id, updated_at DESC, id DESC);
CREATE INDEX notifications_unread_idx ON notifications (user_id) WHERE read_at IS NULL;
CREATE INDEX notifications_actor_idx ON notifications (actor_id);

-- Distinct actors folded into a row, so a repeat like is not counted twice.
CREATE TABLE notification_actors (
    notification_id BIGINT NOT NULL REFERENCES notifications (id) ON DELETE CASCADE,
    actor_id        BIGINT NOT NULL,
    PRIMARY KEY (notification_id, actor_id)
);
CREATE INDEX notification_actors_actor_idx ON notification_actors (actor_id);

-- Only overrides of the defaults are stored.
CREATE TABLE preferences (
    user_id BIGINT  NOT NULL,
    kind    TEXT    NOT NULL,
    in_app  BOOLEAN NOT NULL,
    email   BOOLEAN NOT NULL,
    PRIMARY KEY (user_id, kind)
);

-- From identity.user.v1.
CREATE TABLE recipients (
    user_id  BIGINT PRIMARY KEY,
    username TEXT    NOT NULL DEFAULT '',
    email    TEXT    NOT NULL DEFAULT '',
    verified BOOLEAN NOT NULL DEFAULT false
);

-- From social.v1 Subscribed/Unsubscribed.
CREATE TABLE subscriptions (
    author_id     BIGINT NOT NULL,
    subscriber_id BIGINT NOT NULL,
    PRIMARY KEY (author_id, subscriber_id)
);
CREATE INDEX subscriptions_subscriber_idx ON subscriptions (subscriber_id);

-- Mailer dedupe.
CREATE TABLE sent_emails (
    dedupe_id TEXT PRIMARY KEY,
    sent_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE processed_events (
    consumer     TEXT        NOT NULL,
    event_id     TEXT        NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, event_id)
);

CREATE TABLE outbox (
    id           UUID PRIMARY KEY,
    topic        TEXT        NOT NULL,
    key          TEXT        NOT NULL,
    payload      BYTEA       NOT NULL,
    event_type   TEXT        NOT NULL,
    trace_parent TEXT        NOT NULL DEFAULT '',
    available_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX outbox_available_idx ON outbox (available_at);

-- +goose Down
DROP TABLE outbox;
DROP TABLE processed_events;
DROP TABLE sent_emails;
DROP TABLE subscriptions;
DROP TABLE recipients;
DROP TABLE preferences;
DROP TABLE notification_actors;
DROP TABLE notifications;

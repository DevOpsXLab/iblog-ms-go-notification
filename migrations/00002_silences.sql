-- +goose Up
-- From social.v1 RelationSet/RelationCleared: user_id blocks or mutes target_id.
CREATE TABLE silences (
    user_id   BIGINT NOT NULL,
    target_id BIGINT NOT NULL,
    kind      TEXT   NOT NULL,
    PRIMARY KEY (user_id, target_id, kind)
);
CREATE INDEX silences_target_idx ON silences (target_id);
CREATE INDEX recipients_username_idx ON recipients (lower(username));

-- +goose Down
DROP INDEX recipients_username_idx;
DROP TABLE silences;

# notification-service

In-app notifications (folded: "Ann and 4 others liked your story"), per-kind delivery preferences, and the mailer.

```sh
go run ./cmd/migrate up
go run ./cmd/api
go run ./cmd/worker
```

Env: base env + `JWKS_URL`. Mail: `SMTP_ADDR` (empty = log only), `SMTP_FROM`, `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_TIMEOUT`, `PUBLIC_URL`. `UNSUBSCRIBE_KEY` signs one-click unsubscribe links (empty = no links). The link carries `k=<kind>` in snake_case (`new_post`); the client sends it as `KIND_NEW_POST`.

Consumes `engagement.v1`, `social.v1`, `content.post.v1`, `identity.user.v1`, `account.purge.v1` (group `notification`) and `notification.email.cmd.v1` (group `notification-mailer`). Produces `notification.email.cmd.v1` and purge acks.

- Every delivery is claimed per event id (inbox), so redelivery is a no-op.
- New-post emails go only to verified addresses of email subscribers, once per post (re-publish does not resend).
- The mailer sends each `dedupe_id` at most once; a failed send releases the id so the retry can resend.
- Unread count is cached in Redis for 30s.

Layout is DDD: `internal/domain` (incl. `domain/shared/{ddd,errs}`), `internal/application`, `internal/infrastructure` (incl. `pgxx`, `kafkax`, `outbox`, `inbox`, ...), `internal/interfaces` (incl. `grpcx`), `internal/app` (incl. `boot`, `config`, `runx`). Contracts (`proto/` → `gen/`, `internal/infrastructure/topics`) come from the `contracts` repo via `contracts/scripts/sync-proto.sh`; do not edit those here.
- **Mentions:** `@username` in a published post (an edit tells only newly mentioned users) or in a comment. The post author is not told twice about their own comment thread.
- **Silences:** recipients who block or mute an actor never hear from them, for any kind. These come from `social.v1` `RelationSet`/`RelationCleared`.

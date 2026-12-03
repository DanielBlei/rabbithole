# HTTP API

`rabbithole serve` exposes a small JSON API for reading items and marking them seen, hidden or
unread. Rating, notes and bookmarks are in the web UI and the `items` CLI (see
[docs/cli.md](cli.md)); sources, profiles and ingest runs are managed from the web UI.

The API sits behind the web UI's login ([docs/auth.md](auth.md)). A request needs the
session cookie a browser gets from logging in; without one it gets `401 unauthorized` (with
`WWW-Authenticate: Cookie realm="rabbithole"`), unless the login has been switched off. There
is no API token yet.

## GET /api/items

Query params (all optional):

| Param | Meaning |
|---|---|
| `status` | filter by status: `unread` \| `read` \| `skipped` |
| `source` | filter by source name |
| `sort` | `score` (default, best first), `latest` (newest first), or `oldest` (oldest first) |
| `after` | RFC3339 timestamp; only items at or after this |
| `before` | RFC3339 timestamp; only items before this |
| `limit` | max items to return |

If both `after` and `before` are omitted, the window defaults to the last three days,
`[now - 3d, now)`. If only `before` is given, `after` is derived as `before - 3d`, so paging
"older" by echoing the previous response's `window.after` back as the next request's `before`
keeps every page the same width without the client needing to know that width itself. If only
`after` is given, the window is open-ended.

The three days are fixed, not configurable: `defaultListWindow` in `internal/api/api.go`.

Response:

```json
{
  "items": [
    {
      "id": "...",
      "source": "...",
      "title": "...",
      "link": "...",
      "status": "unread",
      "llm_score": 8,
      "llm_score_reason": "...",
      "llm_score_model": "qwen3.5:4b",
      "llm_profile_id": "profile-...",
      "llm_profile_name": "Systems",
      "llm_profile_hash": "4bcf...",
      "llm_feedback_positive": 5,
      "llm_feedback_negative": 3,
      "llm_feedback_hash": "9d2e...",
      "user_score": null,
      "published_at": "2026-01-01T00:00:00Z"
    }
  ],
  "window": { "after": "2026-01-01T00:00:00Z", "before": "2026-01-04T00:00:00Z" }
}
```

`llm_score`, `llm_score_reason`, `llm_score_model`, the three `llm_profile_*` provenance
fields, the three `llm_feedback_*` provenance fields, `user_score` and `published_at` are
omitted when unset. Rows scored before profile or feedback provenance was added remain
readable and simply omit the missing fields.

The `llm_feedback_*` fields describe the adaptive context recorded for that score: counts of
selected examples and a hash over their identities and polarity, not the prompt text. They are
absent for profile-only scores, including those from the heuristic scorer.

## GET /api/sources

Returns distinct source names with item counts:

```json
[{ "source": "Red Hat Emerging Tech", "count": 12 }]
```

## POST /api/items/{id}/seen

## POST /api/items/{id}/hide

## POST /api/items/{id}/unread

Sets the item's status. The action verbs match the web frontend (`seen`/`hide`),
which map to the store's `read`/`skipped` statuses respectively. `{id}` is the
item's id (not its link, unlike the CLI's `items read|skip|unread` which accepts
either). Returns `204 No Content` on success, `404` if the id doesn't exist.

## GET /healthz

Liveness. Answers `200 {"status":"ok"}` for as long as the process is serving, and
checks nothing else: a database it cannot reach is not a fault a restart repairs,
so that condition belongs to `/readyz` instead.

## GET /readyz

Readiness: whether this instance should be sent traffic. Pings the store and answers
`200 {"status":"ok"}`, or `503` with a reason when the store is unreachable or the
process has begun shutting down. An ingest run in flight is normal operation and does
not affect it.

Use `/readyz` for a container healthcheck or a proxy's upstream check, and `/healthz`
for a restart policy. Neither appears in the request log at the default level, since
both are polled on a timer.

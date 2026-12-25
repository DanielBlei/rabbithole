# Store

Everything persists through `internal/store`, on one of two engines. A file path is SQLite, the
local default, kept in your per-user data folder (`~/.local/share/rabbithole/rabbithole.db` on
Linux). A `postgres://` URL is Postgres instead, for reaching the same store from more than one
machine. The location comes from `--db`, `RABBITHOLE_DB`, a `--config` file's `store` block, or the
default, in that order; see [configuration](configuration.md#store-location). The `--config` flag
is deprecated in favour of `config import`. A `store` block locates the store only for the command
that reads the file; it is never saved, so later commands still need `--db` or `RABBITHOLE_DB`.

## One implementation, two engines

There is no `Store` interface and no second implementation. Queries are written once, in the
form SQLite accepts, and a `dialect` (`internal/store/dialect.go`) translates the few things
the engines spell differently. With 57 methods and a single implementation, an interface would
duplicate every signature and buy nothing.

The whole divergence is five items:

| | SQLite | Postgres |
|---|---|---|
| Placeholders | `?` | `$1, $2, …`, renumbered by `rebind` |
| Substring test | `instr(…)` | `strpos(…)` |
| DDL | beside each feature, e.g. `todoSchema` | its twin, e.g. `todoSchemaPG` |
| Schema version | `PRAGMA user_version` | a one-row `schema_version` table |
| Unique violation | message text | SQLSTATE 23505 |

That list is a budget rather than an observation. Most of what looks like a dialect problem is
only old SQL: the driver embeds SQLite 3.53, so `RETURNING`, `IS DISTINCT FROM` and
`TRUE`/`FALSE` all work, and writing SQL both engines accept removes the branch instead of
hiding it. If the table above grows past a handful of rows, two separate implementations
become easier to reason about than a seam that wide.

Queries never touch the database handle directly; they go through `query`/`queryRow`/`exec`
and the transaction wrappers, which is what applies `rebind`. A statement that bypassed them
would work on SQLite and fail on Postgres, so `TestNoDirectDatabaseAccess` fails the build
instead of leaving that to review.

## One writer at a time

Only one `rabbithole serve` may point at a store, on either engine. Machines take turns. Four
things depend on it:

- **Ingest runs are reconciled at startup.** `InterruptStaleIngestRuns` flips every `running`
  row to `error`, which is right after a crash and wrong if another server is mid-run. Fixing
  it properly needs an owner and a heartbeat on `ingest_history`, and so a schema version bump.
- **The run manager is single-flight per process**, so two servers would score the same items
  twice and spend the model calls twice.
- **Sessions live in memory** (`internal/web/auth.go`), so each server keeps its own. The `gen`
  and `signing_key` columns do carry password changes and remember-me cookies across
  processes correctly.
- **The login rate limiter is per process**, so lockout could be sidestepped via the second one.

On Postgres the last one is not left to convention: `serve` takes a session advisory lock at
startup (`claimSingleWriter`) and a second server comes back with `ErrStoreInUse` rather than
quietly interfering with the first. Three details make the lock worth having:

- It is held on a connection taken out of the pool for the life of the process, because a session
  lock belongs to a backend; on a pooled handle it would be gone the moment the query that took
  it returned.
- Its key is a hash of `current_database()` and `current_schema()`, not a constant. Two installs
  on one server, or one database shared by two installs in two schemas, are different stores and
  must not block each other; only processes reaching the same tables do.
- It is claimed before any DDL, so only one process is ever creating tables.

A platform that starts the new server before stopping the old one would never get past that
refusal, so `serve --store-wait 20m` retries the claim instead, with the port open and
`/readyz` failing until the first server lets go. The two still take turns: nothing is read or
written before the lock is held. See [deploy.md](deploy.md#cloud-run).

What it is **not** is a lease. If something in front of the database drops that connection later,
the lock leaves with the session and nothing re-takes it. It guarantees two servers cannot both
get as far as reconciling ingest runs, which is the damage that matters; keeping that guarantee
for hours would mean the owner-and-heartbeat schema change above. SQLite has nothing to lock on,
so the rule there is still one you keep.

One-shot commands (`items`, `auth`, `ingest`) open through `OpenFrom` and take no claim, so they
keep working while a server holds the guard, which is the point: the machine serving the UI is
also the machine you run `items prune` on.

Two concurrent requests inside one server are fine and are handled: the feed conflict probe is
a check-then-act, and on Postgres the loser comes back as `ErrFeedNameTaken` rather than a raw
constraint error, so the Sources page still shows it against the field.

## Postgres connections

The pool defaults to 10 open, 5 idle, a 30 minute lifetime and a 5 minute idle timeout.
`store.max_conns` and `store.conn_max_lifetime` move the first and the third; they exist to go
down, since a hosted database caps connections per role and a free tier shares that cap with
everything else using it. The lifetime is the one that matters against a hosted database, where
a pooler recycles server connections underneath a handle held open forever. `serve` keeps one
connection for the single-writer guard on top of that pool, held for the life of the process, so
the queries never wait on it and `store.max_conns` is what they get.

Timestamps are `TIMESTAMPTZ`, which resolves to microseconds, where SQLite stores the
nanosecond text layout below. Nothing in the feed pipeline works at that scale, but two
timestamps less than a microsecond apart are distinguishable on one engine and equal on the
other.

**Every scanned time is normalized to UTC**, because the engines disagree about the zone
rather than the instant: SQLite returns UTC, since its stored text ends in `Z`, while pgx
returns the process's local zone no matter what the server's `timezone` is set to. Setting
it on the connection does not help, and the difference is invisible until something buckets
by day. A row written at 23:30 UTC would otherwise fall on a different date depending on the
engine and the machine, which reaches the Maze's completed-by-date grouping and the digest's
day-window stats. `TestScannedTimesAreUTC` pins it.

The other default they disagree on is NULL ordering: SQLite sorts NULL last under `DESC`,
Postgres first. `ORDER BY` over a nullable column therefore says `NULLS LAST` explicitly, and
`unscoredSentinel` exists for the same reason.

**The URL has to say who connects, and the connect is bounded.** Two failures used to be silent,
and silence at boot is the worst shape a startup error can take: no listener to connect to, no
error to read, nothing to interrupt but the process. `store.url` is now checked before anything is
dialled: a URL naming no host, no user or no database is refused, with the part that is missing.
The driver fills each of them in from the operating system (its user name, a database of that
name, the local socket, port 5432), so the original mistake would surface as `authentication
failed` a minute later, or never, against a host that does not answer.

The connect itself is bounded by `config.PostgresConnectTimeout` (10 s unless `?connect_timeout=`
says otherwise), twice over: the value goes into the DSN as the driver's own `connect_timeout`, and
the ping gets a context with the same deadline. A port that is filtered rather than closed is the
case this exists for; TCP retries run for minutes per resolved address, and nothing in the output
distinguishes that from a hung schema step. `serve` logs `connecting to postgres` before it dials,
and a timeout is reported as `gave up after 10s`.

The deadline covers the connect only. The DDL and the writer-lock claim run on the startup context,
which has no deadline of its own: the lock is non-blocking by construction
(`pg_try_advisory_lock`), and a statement on an established connection comes back with an error
rather than waiting indefinitely.

## SQLite pragmas

Applied per pooled connection via the DSN:

| Pragma | Reason |
|---|---|
| `journal_mode(WAL)` | Readers do not block the writer, the web UI stays responsive during an ingest run |
| `busy_timeout(5000)` | Wait rather than fail when a write is in progress |
| `foreign_keys(1)` | Enforce `REFERENCES` and `ON DELETE CASCADE` |
| `auto_vacuum(incremental)` | Reclaim space; only takes effect on a database created fresh |

## Schema at a glance

```mermaid
erDiagram
    items {
        TEXT id PK
        TEXT link UK
        TEXT source "feed name"
        INTEGER llm_score "model-owned"
        TEXT llm_profile_id "score provenance"
        TEXT status "user-owned"
    }
    profiles {
        TEXT id PK
        TEXT name
        TEXT content
        TIMESTAMP updated_at
    }
    profile_state {
        INTEGER singleton PK "always 1"
        TEXT active_profile_id
    }
    profile_imports {
        TEXT source PK
        TEXT profile_id
        TIMESTAMP imported_at
    }
    feeds {
        TEXT id PK "sha256(url)[:12], frozen"
        TEXT name UK "items.source holds this"
        TEXT url UK
        TIMESTAMP deleted_at "soft delete"
    }
    feed_defaults {
        INTEGER id PK "always 1"
        TEXT since "NULL = fall through"
        INTEGER max_items "NULL = fall through"
    }
    feed_fetches {
        INTEGER id PK
        TEXT feed_id "sha256(url)[:12]"
        TEXT status "ok | error"
    }
    ingest_history {
        INTEGER id PK
        TEXT status "running | ok | error | cancelled"
        TEXT triggered_by "manual | cron"
    }
    ingest_run_logs {
        INTEGER run_id PK "FK to ingest_history"
        TEXT log
    }
    ingest_run_fetches {
        INTEGER run_id PK "FK to ingest_history"
        INTEGER fetch_id PK "feed_fetches.id, no FK"
    }
    todos {
        INTEGER id PK
        TEXT title
        BOOLEAN done
    }
    ideas {
        INTEGER id PK
        TEXT body
        TIMESTAMP deleted_at "soft delete"
    }

    ingest_history ||--o| ingest_run_logs : "cascade delete"
    ingest_history ||--o{ ingest_run_fetches : "cascade delete"
    ingest_history }o..o{ items : "a run writes items"
    ingest_history }o..o{ feed_fetches : "a run writes fetches"
    ingest_run_fetches }o..o| feed_fetches : "by fetch_id, no constraint"
    items }o..o{ feed_fetches : "same feed, by name/url"
    feeds }o..o{ feed_fetches : "by id, no constraint"
    feeds }o..o{ items : "by name"
    profiles }o..o{ items : "historical id, no FK"
    profile_state }o..o| profiles : "active local id or built-in"
```

Solid lines are real foreign keys. Dotted lines are conventions the application maintains,
with no database constraint behind them (see [Boundaries](#boundaries)).

Three groups, largely independent:

| Group | Tables | Written by                          |
|---|---|-------------------------------------|
| **Feed config** | `feeds`, `feed_defaults` | The feed sources, from the Sources page or an import |
| **Feed pipeline** | `items`, `feed_fetches` | `internal/ingest`                   |
| **Feed icons** | `feed_icons` | `internal/ingest`; one row per feed, PNG bytes or the lookup outcome |
| **Library hidden** | `library_hidden` | The Library page; one row per hidden library source, keyed on its URL |
| **Run history** | `ingest_history`, `ingest_run_logs` | `internal/ingest`'s run manager     |
| **Content tags** | `tags`, `tag_aliases`, `item_tags`, `item_classification` | `internal/classify`; model-authored keywords, assumptions and queue state |
| **Interest profiles** | `profiles`, `profile_state`, `profile_imports` | Settings UI, CLI/server bootstrap |
| **Maze boards** | `todos`, `ideas` | The web UI only                     |

## items

The core table: one row per article ever seen, whether or not it was scored.

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT PK | Immutable canonical item identity |
| `source` | TEXT | The feed's `name` at the time of ingest |
| `title` | TEXT | |
| `link` | TEXT NULL UNIQUE | Exact article URL; NULL means the feed supplied none |
| `guid` | TEXT NULL UNIQUE | Raw RSS/Atom GUID; NULL means the feed supplied none |
| `feed_id` | TEXT | Stable configured feed ID used by fallback identities |
| `identity_kind` | TEXT NOT NULL DEFAULT '' | `guid`, `link`, `fallback`, or a legacy classification |
| `summary` | TEXT | Feed-provided summary, sent to the model |
| `published_at` | TIMESTAMP | From the feed; NULL when it publishes no date |
| `created_at` | TIMESTAMP | When this row was first written; stands in for `published_at` when the feed gives none |
| `updated_at` | TIMESTAMP | Touched by re-scoring and by user edits |
| `llm_score` | INTEGER | 0 to 10; NULL means seen but not yet scored |
| `llm_score_reason` | TEXT | The model's rationale |
| `llm_score_model` | TEXT | Model that produced the score, captured at scoring time |
| `llm_profile_id` | TEXT | Stable profile identity used for this score; NULL on historical rows |
| `llm_profile_name` | TEXT | Display name captured at scoring time |
| `llm_profile_hash` | TEXT | SHA-256 of the exact comment-stripped profile text used |
| `llm_feedback_positive` | INTEGER | Selected thumbs-up examples (rating 10) used for this score; NULL when no feedback was used |
| `llm_feedback_negative` | INTEGER | Selected thumbs-down examples (rating 0) used for this score; NULL when no feedback was used |
| `llm_feedback_hash` | TEXT | SHA-256 over selected example IDs and polarity; NULL when no feedback was used |
| `digested_on` | DATE | Run day the item's score was produced |
| `status` | TEXT | `unread` \| `read` \| `skipped` |
| `user_score` | INTEGER | 0 to 10, your own rating; outranks `llm_score` in sorting |
| `user_note` | TEXT | Free text |
| `bookmarked` | BOOLEAN | |
| `tags` | TEXT | The source feed's tags, comma-joined; NULL when it has none |

Indexes: `digested_on`, `created_at`, `source + created_at`, the effective-date expression,
`bookmarked`, and `feed_id`.

**Item identity.** Persisted `id` values are immutable. A nonempty raw GUID remains globally
unique and a nonempty exact link remains globally unique. Historical GUID-derived and
link-derived IDs are preserved. GUID-less and link-less entries use a deterministic
feed-scoped fingerprint over the stable feed ID, normalized title, date kind and value, and
normalized summary. If title, date, or summary changes, that fallback changes too; RabbitHole
does not merge the old and new fallback identities. Entries with no usable identity material
are skipped and counted rather than collapsed into the empty-string hash. Missing links and
GUIDs are stored as NULL and exposed through the existing APIs as empty strings.

Incoming identities are resolved by canonical ID, raw GUID, and nonempty link before scoring.
Multiple incoming entries that resolve to one canonical row are scored at most once. An
already-scored row can still receive conservative identity metadata updates without another
model call: RabbitHole backfills a missing GUID, link, or feed ID, and updates a changed link
when it is unowned. It never erases an established GUID or link because a later feed payload
omits it, and it rejects an incoming item that unambiguously matches two different rows.

**Ownership.** The columns split in two, and the split is enforced by the write paths rather
than by the schema:

- **Model-owned**: `llm_score`, `llm_score_reason`, `llm_score_model`, the three
  `llm_profile_*` columns, the three `llm_feedback_*` columns and `digested_on`. `Record`
  writes them during ingest; `ReplaceItemScores` replaces score/provenance fields during an
  explicit rescore without changing `digested_on`.
- **User-owned**: `status`, `user_score`, `user_note`, `bookmarked`. Only `UpdateUserState`
  writes these, and it is the single mutation path shared by the CLI and the HTTP handlers.

`Record` inserts a new row or resolves an existing row inside one write transaction. It adds a
score only when the resolved row is unscored; ordinary ingest never replaces an existing score
or its provenance. A true no-op performs no item-row update and does not change `updated_at`.
Re-seeing an article never resets user state, and metadata-only updates preserve bookmarks,
ratings, notes, status, scores, provenance, classifications, Decision Briefs, story references,
and briefing references.

Profile provenance is historical metadata, not a live join. Renaming, editing, switching or
deleting a local profile does not rewrite scores already produced with it. The hash
distinguishes two versions that share one stable profile ID. Rows from before schema version 4
keep NULL provenance and remain readable. An explicit recent-item rescore replaces provenance
with the exact active-profile snapshot used by that operation.

Feedback provenance is historical metadata in the same way. The counts are the number of
selected positive and negative examples, after excluding the current operation's candidates
and applying the five-per-polarity cap; they are not a count of every rating in the store.
`llm_feedback_hash` is a SHA-256 over a fixed policy-version prefix plus the selected example
IDs and their polarity, not over the example text or the assembled prompt. It is stable for the
same selection and changes when the selected identities or their polarity change. Profile-only
scores, and scores from the promptless heuristic scorer, keep all three columns NULL. Rows from
before schema version 5 keep NULL and remain readable. An explicit rescore replaces them with
the context used by that operation; a rating change by itself leaves old scores untouched.

`RecentScoredItems(cutoff)` supplies the rescore workflow with deterministic, newest-first
stored `feeds.Item` values. It uses `COALESCE(published_at, created_at)`, requires an existing
LLM score, and includes legacy scored rows whose profile provenance is NULL.
`ReplaceItemScores` performs the short database write only after model calls finish. It updates
successful score/reason/model/profile/feedback-provenance fields in one transaction while
leaving user ratings, notes, status, bookmarks, item metadata, tags and digest membership
untouched.

## Content tags and classification state

Four additive tables hold the model's content classification. They are deliberately separate
from `items.tags`, which is the source feed's own metadata: "content tags" in the docs and UI
mean the model-authored keywords and assumptions.

`tags` is the canonical vocabulary. One row per normalized slug; `label` keeps the first-seen
display spelling, so `vLLM` stays a label while `vllm` is the identity.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | Auto-increment identity |
| `slug` | TEXT UNIQUE | Lowercase, NFC, hyphen-separated; see `internal/tags` |
| `label` | TEXT | Display form as first seen |
| `parent_id` | INTEGER | Nullable taxonomy headroom; unused in v1 queries |
| `created_at` | TIMESTAMP | |

`tag_aliases` maps an alternate normalized spelling to one canonical tag. Aliases are curated
(`rabbithole tags alias k8s kubernetes`), never inferred; an alias may not equal its target.

`item_tags` is the item↔tag edge, keyed on `(item_id, tag_id)` so one item cannot carry the
same tag in both lists. `kind` is per edge (`keyword` or `assumption`) because the same tag may
be a fact on one article and an inference on another. `classifier_version` records which
prompt/schema produced the edge. `idx_item_tags_tag(tag_id, kind, item_id)` makes "items with
tag X" an index scan.

`item_classification` is the queue row per item: `pending`, `ok` or `failed`, with `attempts`,
`next_attempt_at` and `last_error`. It is what lets a failed item be retried and then skipped
without poisoning `item_tags`, and what makes "already classified at this version" an
idempotency check rather than a guess. An item already `ok` at the current version is not
re-queued; a version bump makes every older row claimable again.

Writes go through `ReplaceItemTags`, one transaction per item: resolve aliases and get-or-create
the canonical tags, delete the item's old edges, insert the new ones, mark the queue row `ok`,
bump `store_version`. A missing item is ignored, so a concurrent prune cannot turn a valid
classification into an error. `items.tags` is never read or modified by this path.

Reverse lookups are `TagsForItem`, `ItemsForTag` and `TopTags`. `TopTags` is also the source of
the optional vocabulary hint.

## profiles and profile_state

`profiles` holds mutable local profiles:

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT PK | Stable random ID, or deterministic `legacy-*` ID for config bootstrap |
| `name` | TEXT | Non-blank display name |
| `content` | TEXT | Canonical or arbitrary Markdown |
| `created_at` | TIMESTAMP | First insert |
| `updated_at` | TIMESTAMP | Last edit |

The built-in `builtin-default` profile is deliberately **not** a row. Its identity and content
belong to the application binary, so a database write cannot mutate or delete it. The schema
also rejects that reserved ID in `profiles`.

`profile_state` is one optional singleton row naming the active profile. No row means the
built-in Default. Its value may name Default or an existing local profile. Setting a local
profile validates that it exists; deleting the active local profile and switching the row to
Default happen in one transaction.

A legacy Markdown profile named by `profile:` in an explicitly imported config file is validated
when that import saves a version, and inserted under an ID derived from its absolute path. `profile_imports` records the absolute
source path independently of the mutable profile row, making the bootstrap one-time and
non-overwriting even if the imported profile is later deleted. It becomes active only on that
first import and only if `profile_state` has never been set.

**Dedup.** `ScoredLinks` treats only a link with a non-NULL `llm_score` as done. A row
recorded without a score is reported as absent so the next run retries it: a scoring
failure costs one run, not the article. Within a run, the pre-pass also claims each link and
item ID first-wins across feeds: an article two feeds carry — the same link, or the same GUID
under different links — is kept from the first feed in configuration order and skipped,
before scoring, from the rest.

**Date windows.** `List` and `Count` filter on `COALESCE(published_at, created_at)`, an
item's own date falling back to when we first saw it, with a matching index. `After` is
inclusive and `Before` exclusive.

**Text and set filters.** `Search` keeps items whose title, source or tags contain the text,
case-insensitively; it uses `instr` rather than `LIKE '%x%'` so a `%` or `_` in what someone
typed is matched literally. `Sources` and `Tags` are multi-select: OR within each set, AND
with everything else, and `Sources` wins over the single `Source` the way `Statuses` wins
over `Status`. Because `tags` is one comma-joined column, a tag is matched with its
delimiters (`,AI,` against `,Infra,AI,`), so `AI` doesn't pull in `AIOps`. All of it lives in
one `whereClause` shared by `List` and `Count`, so the list and the totals beside it cannot
disagree.

**Deletion.** `PruneItems` deletes items matching a `PruneFilter` (source, a date window, or
both) and reports how many went; `PrunePreview` answers the same question without deleting,
and both build one predicate so they cannot disagree. Nothing references `items`, so a prune
reaches the feed and nothing else.

Unlike `ListFilter`, whose zero value means "everything", a zero `PruneFilter` is invalid.
Emptying the feed takes `All`, which cannot be combined with the other selectors, the point
is that it can't be reached by an unset field, not that it can't be reached. Bookmarked,
rated and noted items are kept
unless `IncludeSaved`: that state is the only part of a row re-ingest cannot restore. A
pruned link its feed still lists returns on the next run, rescored from scratch, because
`ScoredLinks` only sees rows that still exist.

## feeds and feed_defaults

The configured feed set: what to fetch and how. Written by the Sources page, and by a feeds-file
import (the Sources page or `rabbithole sources import`), which only adds feeds the store has never
seen (see [configuration](configuration.md#feeds)).

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT PK | `config.FeedID`: `sha256(url)[:12]`, set on the first write and never changed |
| `name` | TEXT UNIQUE | What `items.source` records; unique so two feeds can't merge |
| `url` | TEXT UNIQUE | One feed per link. A missing scheme is filled in before the row is written, so the same address always gives the same `id` |
| `enabled` | BOOLEAN | NULL falls through to `feed_defaults`, then to the built-in `true` |
| `since` | TEXT | Written as typed (`7d`), NULL to fall through |
| `max_items` | INTEGER | NULL to fall through; `0` is uncapped |
| `tags` | TEXT | Comma-joined, like `items.tags` |
| `deleted_at` | TIMESTAMP | Soft delete |

Three things the column types decide:

- **The tuning columns are nullable because NULL is the point.** It means "take the
  default", matching the pointer fields on `config.Feed`. A zero would mean something
  else: `max_items` 0 is *uncapped*, not *nothing*.
- **`id` never changes after the first write.** `feed_fetches` uses the same value, so a
  feed keeps its history through both a rename and a change of URL. Building it from the URL
  rather than a counter also means a feed you add again, or import into a fresh database,
  picks its old history back up.
- **Deletion is soft.** History stays with the feed in case it comes back, and an import treats
  a deleted feed as one it has already seen, so importing a feeds file again does not bring back a
  feed you removed.

`feed_defaults` is a single row (`CHECK (id = 1)`) holding the same four tuning columns,
applied to any feed that leaves one unset. Names and URLs stay unique across deleted rows
too, so adding back something you removed restores that row rather than clashing with it.

## feed_fetches

Append-only log of every feed fetch attempt, one row per feed per run.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `feed_id` | TEXT | `config.FeedID`: the first 12 hex chars of `sha256(url)` |
| `feed_name` | TEXT | Denormalized label as of that fetch |
| `url` | TEXT | Denormalized |
| `status` | TEXT | `ok` \| `error` |
| `error` | TEXT | Empty on success |
| `items` | INTEGER | Items returned **before** age and cap filtering |
| `elapsed_ms` | INTEGER | |
| `fetched_at` | TIMESTAMP | |

Indexed on `(feed_id, fetched_at DESC, id DESC)`, which is exactly what the health query
walks. `FeedHealthByID` aggregates this into the status dot, failure streak, last success
and recent-attempt strip on the Sources page.

Keying on `feed_id` rather than the name is why renaming a feed keeps its history. The ID
is minted from the URL when the feed is first stored and then frozen on the row, so editing
a feed's URL keeps its history too. Rows for feeds no longer configured are simply never
read, so re-adding a feed restores its history, which is also why there is no foreign key
here: a cascade would throw that away.

`PruneFeedFetches` keeps the newest 200 rows per feed and runs at the end of every fetch
phase. This is the only automatic retention policy; items have a manual one in `PruneItems`.

## ingest_history and ingest_run_logs

One row per run, plus that run's captured log in a side table so listing runs never drags
the log bodies along.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `started_at` | TIMESTAMP | |
| `finished_at` | TIMESTAMP | NULL while the run is live |
| `status` | TEXT | `running` \| `ok` \| `error` \| `cancelled` |
| `triggered_by` | TEXT | `manual` \| `cron` |
| `fetched` | INTEGER | Items inside the recency window, all feeds |
| `new_items` | INTEGER | Not-yet-seen items considered for scoring |
| `scored` | INTEGER | Items the model scored |
| `skipped` | INTEGER | Items skipped by dedup: already scored, or a duplicate link or ID earlier in the run |
| `failed` | INTEGER | Items the model failed to score |
| `error` | TEXT | Failure message for `error` / `cancelled` |

`ingest_run_logs` is `run_id` (PK, FK → `ingest_history` `ON DELETE CASCADE`) plus `log`.
`ingest_run_fetches` is `(run_id, fetch_id)` (PK; `run_id` FK → `ingest_history`
`ON DELETE CASCADE`), one row per `feed_fetches` row a server run wrote, so a run can list
which feeds it fetched and which failed. `fetch_id` has no foreign key, like every other
reference to `feed_fetches`: a link whose fetch row was pruned is ignored on read and swept
by the next prune. The CLI `ingest` and rescore runs write no links. These two tables hold
the only real foreign keys in the database.

`PruneIngestRuns` keeps the newest 100 runs and the log bodies of the newest 25, and runs at
the end of every run. A `running` row is never deleted.

```mermaid
stateDiagram-v2
    [*] --> running: StartIngestRun
    running --> ok: FinishIngestRun
    running --> error: FinishIngestRun
    running --> cancelled: user cancels
    running --> error: process died,<br/>InterruptStaleIngestRuns on next start
    ok --> [*]
    error --> [*]
    cancelled --> [*]
```

`running` is therefore a claim about a live process, not durable truth. A crash leaves the
row stale, and `InterruptStaleIngestRuns` reconciles it at the next startup rather than
letting the UI show a run that has not moved in days.

Only the CLI's `ingest` command bypasses this table: it runs the cycle directly, so
CLI runs do not appear in the run history. Web-triggered runs go through the manager, which
is single-flight.

## todos and ideas

The Maze board, entirely separate from the feed pipeline and written only by the web UI.

**todos**: `id`, `title` (≤80 chars), `note`, `done`, `due_on` (`YYYY-MM-DD` text, sortable
lexicographically), `completed_at`, `tags` (comma-joined), `created_at`, `updated_at`.
Indexed on `done` and `due_on`. Deletes are hard.

**ideas**: `id`, `body` (≤280 chars), `color` (from `store.IdeaColors`), `position`,
`created_at`, `updated_at`, `deleted_at`. Indexed on `(deleted_at, position)`. Deletes are
soft: `DeleteIdea` stamps `deleted_at` and every read filters on it. `ReorderIdeas` rewrites
`position` for drag-and-drop.

Note the inconsistency: todos delete hard, ideas delete soft. That is deliberate: a
sticky note is cheap to restore and easy to knock off a board by accident, but it is worth
knowing before either table grows features.

## auth

The web UI's login, in one row at most (`id` is pinned to 1): `username`, `pass_hash` (an
argon2id string in the PHC format, which records its own parameters), `mode` (`enabled` or
`disabled`), `gen`, `signing_key` and `updated_at`. No row at all means a fresh install, an
instance nobody has claimed yet, which serves only the setup page until a password is set or
the gate is switched off. Written by the web UI's setup page and by `rabbithole auth
reset|disable`.

`gen` is 128 random bits rewritten on every write. Sessions are not stored here: they live in
the server's memory, so a restart ends them, and each records the `gen` it was issued under,
so it stops matching once the row changes. That is how a CLI reset ends the sessions of a
server running in another process. The setup page's writes are conditional on the state it
read (`ON CONFLICT DO NOTHING` over no row, `WHERE gen = ?` over one), so two of them racing
cannot undo each other; the loser gets `ErrAuthChanged` and writes nothing.

`signing_key` is 256 random bits for the HMAC that signs "stay signed in" cookies, which carry
a session through a restart. Those cookies hold the `gen` too, so `RetireSessionsIf` (log out
everywhere: a new `gen`, nothing else) voids them along with every in-memory session; a new
password also brings a new key. It is conditional on the `gen` the caller's session was checked
against, so a password reset that lands first wins and the retire gets `ErrAuthChanged`.

## onboarding

The first-run popup's record. The only step the store accepts is `dismissed`. Any answer to the
popup, the x, the backdrop, Escape, or starting a tour writes it. The first dismissal writes the
row; later ones keep it. Rows under any other step name are ignored.

The popup shows while no items other than the demo item are stored and no `dismissed` row exists,
so a new database greets its user again whatever the browser remembers.

The popup is for new installs only. A database that predates this table gets the `dismissed` row
at upgrade, and the first time the web UI finds such items, it writes that row too.

The tour's position is not stored. It lives in the browser tab, so a reload keeps it and closing
the tab ends it.

## config_versions

The run config as an append-only history. `version` is the primary key, one row per saved change,
and the highest is the one in force. No row means the defaults, applied when read, so a store that
was never configured picks up new defaults on upgrade.

| Column | Type | Notes |
|---|---|---|
| `version` | INTEGER PK | A save inserts `expected + 1`, so two saves from the same version collide and the loser is told its copy is stale |
| `schema_version` | INTEGER | Format of `content`, for migrating old rows |
| `content` | TEXT | Canonical YAML: what was set, not the defaults. Holds `$RABBITHOLE_*_API_KEY` references, never a key |
| `content_hash` | TEXT | sha256 of the normalised config; equal hashes mean equal settings, whatever the YAML spelling |
| `source` | TEXT | `ui`, `import:<absolute path>` or `rollback:<version>` |
| `created_at` | TEXT | When it was saved |

Rows are never updated or deleted. A rollback copies an old row forward as a new latest version.
The table is added to an existing database on the first start of a release that has it, with no
schema bump, and nothing else changes. Written by the Settings page, `rabbithole config import`,
`config rollback` and the deprecated `--config` flag; read on every ingest run and web request,
cached by version.

## An ingest run, end to end

```mermaid
sequenceDiagram
    participant M as run manager
    participant I as ingest.Run
    participant F as feeds
    participant DB as store
    participant L as model

    M->>DB: StartIngestRun(triggered_by) → run id
    Note over M,DB: status = running

    I->>F: FetchAll(enabled feeds)
    I->>DB: RecordFeedFetches + PruneFeedFetches
    Note right of DB: best-effort:<br/>never fails the run
    I->>DB: SyncSourceTags(feed tags)

    loop each feed
        I->>I: filter by age (feed's since)
        I->>I: cap to max_items, newest first
        I->>DB: ScoredLinks(links)
        DB-->>I: already-scored subset
        I->>I: drop duplicate links and IDs already claimed
    end

    I->>L: score every batch through one run-wide pool
    L-->>I: score, reason per item

    loop each feed with new items
        I->>DB: Record(items, scores + profile provenance, day)
        Note right of DB: one tx per feed
    end

    M->>DB: FinishIngestRun(status, counts, error)
    M->>DB: SaveIngestRunLog(lines)
```

Two properties worth preserving:

- **Run-wide scoring, per-feed recording.** Every feed's batches share one scoring pool, so
  `max_parallel` is a ceiling for the whole run rather than for each feed alone. Recording
  still happens per feed, in that feed's own transaction: a feed that fails to record is
  logged and skipped, and feeds already committed are not lost.
- **Dedup precedes scoring.** `ScoredLinks` runs before the model is called, and the pre-pass
  also drops a duplicate link or item ID already claimed by an earlier feed, so the expensive
  step only ever sees genuinely new items. The scorer itself is built lazily, so a run with
  nothing new never contacts the backend at all.

A cancel that arrives while scoring is in flight stops the run after the pool stops and
before recording, so none of that run's feeds are written; rows committed by earlier runs are
untouched.

The explicit rescore path is separate: it selects scored rows from a fixed seven-day window,
never fetches feeds, and intentionally scores every selected candidate even when its stored
profile hash already matches. It shares the same run manager and `ingest_history`; the
`profile-rescore` trigger distinguishes it from ordinary manual or cron ingest runs.

## Item lifecycle

```mermaid
stateDiagram-v2
    [*] --> seen: Record (llm_score NULL)
    seen --> scored: next run scores it
    [*] --> scored: Record with a score
    scored --> unread: default status
    unread --> read: UpdateUserState
    unread --> skipped: UpdateUserState
    read --> unread: UpdateUserState
    skipped --> unread: UpdateUserState

    note right of seen
        bookmarked, user_score and user_note
        are independent of status
    end note
```

`status` is a single value; bookmarking and rating are orthogonal flags on the same row, not
states. Nothing on the ingest or web paths deletes an item; the one way out is `PruneItems`,
which you drive from `items prune`.

## Boundaries

Three relationships exist by convention only, with no constraint enforcing them:

- **`items.source` → the feed's `name`.** Renaming a feed leaves already-stored items under
  the old name, where they appear as a separate source. History follows the URL; stored
  items follow the name.
- **`items.tags` → the feed's tags.** Copied in at insert time. Since a scored item is never
  re-inserted, retagging a feed reaches existing items only through `SyncSourceTags`, which
  runs at server startup and at the start of every ingest run.
- **`feed_fetches.feed_id` → `feeds.id`.** Deliberately soft: history outlives the feed so
  that re-adding one restores it, which a foreign key with a cascade would prevent.

The first two follow from `items.source` holding the feed's *name*. `RenameSource` re-files
existing items when a feed is renamed, which keeps them from splitting into two sources, but
an `items.feed_id` column is the real fix and the natural next step.

## Schema version

Each table's DDL lives beside its feature (`todos.go`, `ideas.go`, `profiles.go`, …), as a
pair: the SQLite form and its Postgres twin, adjacent so neither can be changed without the
other being in view. Each dialect lists its own set in `schemas()`.

On a database that has never been set up, `Open` applies them all and stamps `schemaVersion`.
On an existing one it compares the two and returns `ErrSchemaVersion` on a mismatch, naming
the database rather than touching it. **Both engines carry the same number**; only where it
is kept differs, since `PRAGMA user_version` has no Postgres equivalent and a `schema_version`
table stands in.

Schema version 4 adds the profile tables and the three nullable provenance columns on `items`.
On SQLite that is an in-place upgrade from version 3, run in one transaction; a Postgres database
was never version 3, so its upgrade for that version is a refusal naming the number it expects.

Schema version 5 adds the three nullable `llm_feedback_*` provenance columns on `items`. SQLite
upgrades a version 4 database in place in one transaction; Postgres, which started at version 4,
adds the same columns and updates its `schema_version` row. Both engines carry the same number.

Schema version 6 adds item identity metadata, makes `link` nullable, and enforces uniqueness
for nonempty GUIDs and links. SQLite rebuilds the `items` table transactionally because its
inline `NOT NULL UNIQUE` definition cannot be relaxed in place. The migration preserves every
supported column, index, trigger, canonical ID, and dependent row; converts historical empty
links to NULL; validates foreign keys and integrity before committing; and stamps version 6
only after validation succeeds. Postgres adds the new columns, drops `link NOT NULL`, converts
empty links to NULL, and adds the checks, GUID uniqueness, and feed index transactionally.

Stop every RabbitHole process before upgrading a SQLite store. The migration uses the SQLite
write lock, but WAL readers can retain an older snapshot while it commits. Before upgrading,
make a backup while the application is stopped, using SQLite's `.backup` command so committed
data still in the write-ahead log is included:

```sh
sqlite3 rabbithole.db '.backup rabbithole.db.pre-v6.bak'
```

RabbitHole does not create this backup automatically. If validation fails before the migration
commits, the transaction rolls back and the database remains at version 5; fix the reported
integrity issue and reopen the database to retry. If verification fails after the commit, the
database is already at version 6 and reopening does not rerun the migration; restore the
pre-upgrade backup to return to version 5. Previously collapsed historical link-less entries are
not recovered or merged automatically.

The freshness check asks after a table the application owns rather than after the version
record, so a Postgres database holding these tables but no version row is refused instead of
being stamped over whatever is in it.

Changing an owned live-state schema therefore means editing **both** `CREATE TABLE` blocks,
adding an ordered transactional migration from the previous version, and raising `schemaVersion`.
Databases with recognized older versions are upgraded in place; unknown versions are refused
without being modified.

A new table that nothing older depends on is the exception. It goes in `additiveTables`
instead, whose DDL runs on every open, after a `tableExists` check, not on the strength of
`IF NOT EXISTS` alone. Postgres checks a role's rights on the schema before it notices the table
is already there, so an unconditional create would need `CREATE` on every start and rule out a
DML-only runtime role, which is how a hosted database is normally set up. `auth` was the first
such table and `onboarding` the second. The four content-classification tables (`tags`,
`tag_aliases`, `item_tags`, `item_classification`) were added the same way without a schema
version bump: nothing older depends on them, and an existing database gains them on the next
open. `additiveTables` entries carry the name they check
alongside the DDL they run, and `TestAdditiveTablesNameTheirOwnTable` keeps the two honest, since
a mismatch would mean a table that is never created and never complained about.

Which leaves two kinds of database role: one that can create, needed once per release that
changes the schema, and one that can only read and write, which is enough to run everything after
that. Both of them also need `USAGE` on the schema the tables live in. That grant is separate
from the table grants, and a role without it is not told permission denied; it is told the table
does not exist, since a schema it cannot enter has no visible contents, which reads like a
missing migration rather than a missing grant. `public` grants it to everyone already; a schema
of your own does not.

## Postgres TLS background

**Why not `verify-full` by default.** Supabase signs its database certificate with its own
"Supabase Intermediate" CA rather than a public one, so `verify-full` cannot complete a
handshake at all until you point the client at that CA. Measured against a live project, both
`verify-full` and `verify-ca` fail there out of the box while `require` connects. A default that
refuses to start on the database the docs recommend is a default people work around by deleting
the setting entirely, which lands them somewhere worse and unlogged.

**What the weaker default costs.** With no certificate check, an attacker positioned between you
and the database can terminate your TLS with a certificate of their own making and read what
passes. This store carries the login's argon2 hash and the `signing_key` that HMACs the "stay
signed in" cookies, so an intercepted session is not only a row leak: it can be enough to mint
cookies that keep working. Loopback is exempt from all of this, which is why local Postgres needs
no certificates at all.

**What the app does about it.** `serve` reports the connection it made at every boot (engine,
database, `sslmode`, and `encrypted` / `verified` / `loopback` as fields), so what the mode
actually bought is in the log rather than assumed. It is **stated, not warned about**: the default
is a documented trade, and a warning about it every start reads as alarm, which trains you to skim
past the lines that do mean something. The argument is made once, here. Nothing
is ever downgraded behind your back: an explicit `sslmode` is always respected, and at the default
(`require`) a server that will not do TLS is refused rather than accepted in plain text. `prefer`
is the one mode that does fall back, which is why it is not recommended, and `encrypted=false` on
that boot line is how you notice you are running it.

## Postgres privileges background

`USAGE` on the schema is its own grant, and forgetting it is the one privileges mistake that
looks like something else: a role that cannot enter a schema is not told permission denied; it is
told `relation "items" does not exist`, because the names inside are invisible to it. So the
grant looks complete, the tables are there, and every query claims they are not. The store's own
lookup inherits it: the freshness check asks `to_regclass` for `items`, gets NULL for a table it
cannot see, takes the populated database for an empty one and runs its creates, which come back
`no schema has been selected to create in`. Only `public` is spared, since it grants `USAGE` to
every role already; put the tables anywhere else and the grant is part of the setup.

## Known gaps

- **Unbounded growth.** `feed_fetches` and the run history (`ingest_history`,
  `ingest_run_logs`, `ingest_run_fetches`) prune on their own; `items` has `items prune` but
  nothing calls it for you. Completed `todos` grow forever.
- **Deleting does not shrink the file.** `auto_vacuum(incremental)` only takes on a database
  created with it, so on an existing one freed pages go to the freelist and get reused
  rather than returned. Reclaiming disk means running `VACUUM` by hand with the server
  stopped.
- **Two DDL blocks per table.** The engines' schemas are kept in step by hand, and nothing
  compares them. They sit adjacent in each file so a change to one is visible next to the
  other, which is a convention rather than a guarantee.
- **`items.source` holds the feed's name, not its ID.** Feeds are in the database now, so
  the link could be real; making it one means adding `items.feed_id`, backfilling it, and
  reworking every query that filters on `source`. Until then `RenameSource` keeps a rename
  from splitting a feed's items into two sources.
- **Deleted feed rows accumulate.** Nothing collects them, and each one goes on holding its
  name and URL against reuse. That is deliberate: it is what stops a re-import from
  resurrecting a feed you removed, and it can be undone: the Sources page lists deleted
  feeds under the state filter's `deleted` option with a restore button, and adding the same
  URL again undeletes the row rather than failing.

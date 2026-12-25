# Architecture

## How it works

```mermaid
flowchart LR
    CFG[configured sources] --> DISP[source-type dispatcher]
    PROF["active profile snapshot<br/>built-in or stored"] --> RUN

    DISP --> RSS[RSS / Atom]
    DISP --> ACAD[Academic]
    DISP -. planned .-> BLOG[Blog]
    DISP -. planned .-> NEWS[News]

    ACAD --> ARXIV[arXiv]
    ACAD --> S2[Semantic Scholar]
    ACAD --> CROSSREF[Crossref]

    RSS --> RUN
    ARXIV --> RUN
    S2 --> RUN
    CROSSREF --> RUN

    CLI["ingest<br/>(CLI)"] --> RUN
    WEB["serve<br/>(ingest button)"] --> RUN
    RUN[one run:<br/>fetch, filter, score, record] --> DB[(SQLite or Postgres)]
    RUN -. "--markdown" .-> MD[markdown digest]
    DB --> UI[web UI]
    DB --> API[JSON API]
    DB --> ITEMS[items CLI]
```

`ingest` and `serve` share the same cycle and store: `ingest` runs it once from the CLI and
can write the result as a markdown digest, while `serve` exposes the store over HTTP and can
trigger the same cycle in the background (see [docs/api.md](api.md)). State (seen items,
scores, digest history, local profiles, active-profile selection and user status/notes)
lives in the store (a local SQLite file by default, or Postgres when `RABBITHOLE_DB` names a
database), so re-runs only score genuinely new items.

Everything `serve` exposes, the JSON API included, sits behind one login (see
[auth.md](auth.md)). The credentials live in the store's `auth` table; sessions live only in
the server's memory, and a browser that opts to stay signed in carries its own through a
restart in a cookie the server signs. The `auth` command changes the login from the CLI, writing the store
directly the way `items` does.

## Scoring flow

```mermaid
flowchart TD
    P[resolve active profile once] --> A
    A[configured sources] --> B[fetch by source type<br/>through the guarded client]
    B --> C{inside the<br/>window?}
    C -- no --> D[skip]
    C -- yes --> R[resolve canonical identity<br/>by ID, GUID, and exact link]
    R --> E{existing score?}
    E -- no --> S[title + source + summary<br/>summary capped at 1500 chars]
    E -- yes --> M[persist conservative<br/>identity metadata only]
    S --> F[group into batches<br/>batch_size per request]
    F --> G[send with your profile and<br/>optional feedback snapshot<br/>max_parallel requests in flight]
    G --> H[score 0-10 + a reason,<br/>as JSON of a fixed shape]
    H --> I[(store: score, reason, model,<br/>profile and feedback provenance)]
```

**What gets sent.** Three things per item: the source name, the title, and the normalized
summary supplied by the source. The scorer does not fetch the linked full text, so a score is
a judgement on the metadata or summary available from RSS/Atom or the academic provider.
The summary is capped at 1,500 characters before scoring.

**Adaptive context.** With `adaptive_ranking` enabled, a run snapshots a bounded set of
explicitly rated articles once, before scoring begins, and reuses that immutable context for
every batch in the run. Items in the current ingest or rescore are excluded, so an article
cannot coach its own score. The active profile remains authoritative; the examples only
illustrate how the reader has applied it. Ingest and explicit rescore each take a fresh
snapshot, while a rating change never rewrites historical scores or starts a rescore. The
selection policy and prompt limits live in [configuration.md](configuration.md#adaptive-ranking).

**How it's grouped.** Articles are gathered into batches of `batch_size` and each batch is one
request, with at most `max_parallel` requests in flight across every feed in the run — the
ceiling is run-wide, not per feed. Both default to 1: a small local model reads
one article better than five, and Ollama queues concurrent requests anyway. Raise them against
a bigger model or an endpoint that genuinely serves in parallel, such as vLLM. Your profile
goes with every request, since the question is always "worth reading for this reader"; when
adaptive ranking is active, the bounded feedback snapshot rides with it too.

**What comes back.** A score from 0 to 10 and a sentence or two of reasoning per article, as
JSON in a fixed shape that the inference server enforces while the model writes rather than
asking it to comply. A verdict that fits the shape but carries no usable score, or a reason
with no words or with fragments of the JSON itself, is re-asked like a failed request rather
than stored; an article that never gets a real verdict counts as failed. Score, reason, model
name, profile identity/name and a SHA-256 hash of the exact effective profile text are saved
against the article. Historical rows may have no profile provenance. Editing or switching
profiles never rewrites old scores and does not trigger automatic rescoring.

The active profile is resolved once before a run starts. A profile switch during a live run
is visible to the next run only, so one run cannot mix profile versions between feeds or
batches.

An explicit **Rescore recent items** action is the bounded exception to ingest dedup. It uses
the same scorer construction and batching stack, but reads already-scored item metadata from
the store for a fixed seven-day window instead of fetching feeds. Successful replacements update
only model score/reason/model/profile provenance; failed items keep their previous score.
Ingest and rescore share the same background manager, history, log capture, cancellation and
single-flight slot, so they cannot write scores concurrently. A demo run (trigger `demo`)
reads one built-in in-memory item instead of the feeds, with a fixed score and no model, leaves the
saved settings alone, and is left out of classification and briefings.

Each step has a knob, all of them in [configuration.md](configuration.md). The knobs are settings
saved in the store as numbered versions, read when each ingest run starts, so a change applies to the
next run without a restart:

| Step | Knobs |
|---|---|
| What's eligible | a feed's own `since` and `max_items`, then the feed defaults, then 7d |
| What informs it | `adaptive_ranking`; up to five explicit 0/10 ratings per polarity |
| How much text | the 1,500-character cap (fixed), `model_tuning.num_ctx` for how much the model actually reads |
| How it's split | `inference.batch_size`, `inference.max_parallel` |
| How much reply | `model_tuning.tokens_per_item`, `tokens_overhead`, `reason_max_chars`, and `tokens_thinking` when `think` is on |

The limit of all this is the source material: an RSS feed that publishes a two-line teaser is
scored on that teaser, and academic sources are scored on the metadata or summary returned by
their provider. Full-text page retrieval is **not** part of the scoring path. Direct ingestion of
ordinary pages without a feed remains on the roadmap below.

## Classification flow

After an item has a score, a second, separate pass labels it with **keywords** (facts the
content states) and **assumptions** (relations it implies but does not name). Classification
never touches the scoring path and never runs inside ingest's single-flight slot.

```mermaid
flowchart LR
    A[ingest records scored items] --> B[notify worker]
    B --> C[claim: scored, not ok<br/>at this classifier version]
    C --> D[classifier request<br/>title + summary]
    D --> E[strict JSON parse<br/>caps, normalize, keyword wins]
    E -->|valid| F[(replace item_tags<br/>mark ok, one transaction)]
    E -->|invalid| G[decompose to per-item<br/>retry with backoff]
    G -->|still failing| H[(mark failed<br/>attempts + next attempt)]
    T[10-minute tick] --> C
```

- **Wake sources.** Ingest completion notifies the worker. A periodic scan (`classification.interval`,
  10 minutes by default) repairs anything a crash or CLI-recorded item missed. An explicit
  `rabbithole classify backfill` queues history.
- **Failure isolation.** A failing item is marked `failed` with its last error and a backoff;
  the pass moves on. A batch whose reply fails validation is decomposed to one item per request,
  which isolates the article the model chokes on.
- **Idempotency.** The classifier version is stored on every tag edge and on the queue row. An
  item already `ok` at the current version is never re-sent; bumping the version makes older
  rows claimable again. Storing an item's tags is one transaction, so a re-run cannot leave a
  half-old/half-new set.
- **Canonicalization.** Labels are normalized to slugs, aliases resolve first, and a new tag is
  created only when neither exists. A label in both lists stays a keyword. The vocabulary is
  open; aliases are curated with the `tags` CLI, never inferred.
- **Display rule.** Assumptions are guesses and must never be shown without keywords. Config
  validation rejects the combination, and the display shaping/API/UI gates are enforced where
  those layers are implemented.

The model interface is `internal/classify`'s `Classifier`, deliberately shaped like
`rank.Scorer`. It is injected with a factory, so the package stays backend-agnostic; the
provider wiring lives in `internal/inference`.

## On-demand Decision Brief

A **dive** is the only path that fetches an article page, and only after the reader asks for
one. It never runs during ingest and never writes the feed score.

```mermaid
flowchart TD
    U[reader clicks dive] --> S[decisionbrief service<br/>single-flight per item, cap 2]
    S --> F[articlefetch: hardened client<br/>20 s, 5 MiB, HTML only]
    F --> X[articleextract: x/net/html,<br/>plain text, no JavaScript]
    X --> P[articletext.Prepare:<br/>bound, word count, reading time]
    P --> G[one ChatJSON call<br/>+ at most one retry]
    G --> V[validate score/enum/text]
    V --> B[(item_briefs)]
    B --> R[ready panel: both scores,<br/>why, ideas, caveats, provenance]
```

The feed score and the full-text score are stored and displayed separately. A failed dive is a
product state with a stable code; it never removes the row, its feed score, or an older ready
brief. The fetch client refuses loopback, private, link-local and metadata destinations on every
redirect hop, allows only ports 80/443, and treats the page text as untrusted data in the prompt.
Only the latest brief per item is kept; there is no brief history in v1.

## Provider startup checks

Not every model has a reasoning mode. On Ollama, `think: true` is probed once at startup: a model
that rejects it falls back to `think: false` with a warning, rather than failing every scoring
request. Any other error during the probe leaves thinking on, so a transient problem is not
mistaken for a missing feature.

On `vllm`, `think: false` sends `chat_template_kwargs: {"enable_thinking": false}`, which switches
thinking off for models whose chat template has that switch (Qwen3 and similar). Other templates
ignore it. `vllm` sends `max_tokens`; `openai` sends `max_completion_tokens`, which OpenAI's
reasoning models require.

`openai` and `vllm` both check the model against `/v1/models`, and fall back to a minimal chat
request when it is missing there, since gateways sometimes route models their catalog does not
list. On `openai`, the reasoning level is probed once with small requests:

- `think: true` sends `inference.effort`. A model that rejects that level, or takes no
  `reasoning_effort` at all, gets the field left out, with a warning naming the server's reply.
- `think: false` ignores `inference.effort` and sends the lowest level the model accepts, trying
  `none` (gpt-5.1 and later), then `minimal` (gpt-5), then `low`. A model that takes none of them
  gets the field left out.

An auth or unknown-model reply fails startup, and a probe that keeps timing out keeps the plain
choice (`inference.effort`, or `low`). A gateway can accept these switches and ignore them: the
request succeeds, so startup cannot tell.

## Layout

```
cmd/                  cobra CLI (root, serve, ingest, classify, tags, config, sources, store, auth, items, eval)
internal/config       typed settings, the per-provider field table, secret references, .env loading, feeds-file parsing
internal/profile      built-in Default, profile text validation/editor format and hashing
internal/profilemgr   built-in + stored composition, legacy bootstrap and active resolution
internal/ingest       source dispatch -> fetch -> filter -> score -> record cycle, plus the background run manager
internal/feeds        RSS/Atom normalization plus academic providers (arXiv, Crossref, Semantic Scholar)
internal/feedback     bounded selection of explicit ratings for adaptive scoring
internal/rank         Scorer interface, scoring-context and prompt construction, batching, heuristic
internal/classify     Classifier interface, classification prompt/schema, strict parser, background worker
internal/tags         content-tag slug normalization, validation and keyword-wins deduplication
internal/inference    provider factory (ollama | openai | vllm | heuristic)
internal/ollama       Ollama JSON-mode client
internal/vllm         OpenAI-compatible JSON-mode client, in openai and vllm flavors
internal/httpclient   shared HTTP transport (bearer auth injection), plus the safe client (library and feed fetches) that refuses private addresses
internal/library      the source library: format checks and the loader that fetches it from GitHub main
internal/retry        exponential backoff for a still-starting-up inference server
internal/digest       markdown renderer
internal/articlefetch on-demand article retrieval through the hardened client
internal/articleextract HTML to readable plain text, bounded and script-free
internal/decisionbrief per-item full-text Decision Brief lifecycle
internal/store        SQLite or Postgres (items, profiles, feed config, config versions, run history, user state, item briefs)
internal/server       composition root for serve: mounts api + web behind the login gate, health endpoints
internal/api          JSON API route set (/api/*)
internal/web          server-rendered htmx UI, the login gate and sessions, templates and static assets
internal/httplog      HTTP access-log middleware
internal/httpgzip     response compression middleware
internal/eval         eval benchmark and eval audit: datasets, metrics and reports
internal/claude       Claude CLI scorer, reachable only from eval benchmark
internal/logger       zerolog setup for --debug/--trace
scripts/              install.sh (the release installer), a throwaway Postgres for the store tests
                      and the container smoke test
Dockerfile            the container image; compose.yaml runs it (docs/deploy.md)
```

## Roadmap

- **More source types**: `blog` and `news` (reserved in the feed schema, skipped by ingest
  today), including ordinary pages that publish no feed.
- **Scheduled deep dives**: automatic full-text analysis of top-N items. Today the Decision
  Brief is strictly on demand, one explicit dive at a time.
- **Scheduling & delivery**: systemd timer or cron to run ingest unattended, plus email,
  push or an output feed so the digest reaches you instead of waiting to be opened.

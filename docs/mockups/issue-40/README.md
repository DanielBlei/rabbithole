# Issue #40 — content categorisation mockups

> **Status:** design exploration only. This directory does not change production
> behaviour and must not be merged as an implementation. The presentation choice
> is an explicit product decision that blocks the remaining frontend work on
> [#40](https://github.com/DanielBlei/rabbithole/issues/40).

The backend shipped on `main` (`internal/classify/`, `internal/store/classify.go`,
`internal/tags/`). The issue's remaining scope is **frontend rendering only**:
show keywords and assumptions on item rows and detail, keep assumptions visibly
distinct, add the two display settings, and enforce the hard rule server-side.

These three prototypes test the open presentation decision with the same mock
content and the same three legal visibility states. They are plain HTML, CSS and
JavaScript: no build step, no package install, no CDN, no network request.

### Why not category navigation or filtering?

Category-oriented navigation and integrated filtering were considered as
possible axes. The issue's current status (2026-12-04) explicitly makes the
category view, tag filtering/search, taxonomy and user-defined tags non-goals;
the remaining scope is rendering keywords and assumptions on rows and detail.
Building navigation or filtering variants would contradict the recorded product
scope and produce mockups that cannot be implemented under #40. Those ideas need
a separate issue. The three variants therefore test the decision the issue
actually blocks: chip style, row-versus-detail placement, and how assumptions
are distinguished from keywords.

## Open it

```sh
# from the repository root
xdg-open docs/mockups/issue-40/index.html     # Linux
open docs/mockups/issue-40/index.html         # macOS
```

Any browser can open the file directly. The shared stylesheet references the
repository's embedded IBM Plex / Archivo font files with relative paths; if the
folder is copied elsewhere the font stacks fall back to system faces and every
layout still works.

JavaScript is required for the visibility control and the row actions. Without
it the preview renders with both kinds of tag and the why/note/dive tabs still
work, because those are native radio controls.

Start at `index.html` for the side-by-side comparison, then open a variant for
the full five-row specimen. The visibility control is shared: on browsers that
allow storage for local files, choosing a state on the index carries into a
variant in the same tab; otherwise use the control again (or Reset).

## Files

| File | Purpose |
|---|---|
| `index.html` | Comparison console: shared visibility control, live mini-specimens, matrix summary, scope guard. |
| `variant-a.html` | **Row chips** — every keyword and assumption on the row; dive repeats the set. |
| `variant-b.html` | **Progressive disclosure** — three keywords plus counts on the row; the complete labelled set in dive. *Recommended.* |
| `variant-c.html` | **Classification ledger** — explicit `Keywords` / `Assumptions` rows in the card; dive repeats with provenance. |
| `styles.css` | Shared Oceanic tokens, typography, row card, chips, ledger and responsive rules. |
| `interactions.js` | Tri-state visibility control, boolean mapping, row actions, mock links, announcements. |
| `decision-matrix.md` | Scores, rationale, implementation sketch, open questions and decision-record template. |

## The three variants

All variants use the same five specimens: three classified items (including one
with four keywords, to exercise the row cap), one pending classification and one
failed classification. All three:

- render keywords with a solid teal chip and assumptions with a dashed, dimmer
  chip prefixed by `~`;
- expose only the three legal states: hidden, keywords only, keywords and
  assumptions;
- keep tags non-interactive, carrying `data-slug` for a future click handler;
- use `data-kind="keyword"` / `data-kind="assumption"` and `data-assumption-group`
  so the same server-side gate can map to the same markup;
- show pending in the row, and the failure reason in **dive** while the row
  carries a quiet unavailable label, so classification never
  breaks the item list.

### A — Row chips

Lowest-risk integration. Every tag is visible without opening the row. The cost
is variable row height: the backend caps the model at eight keywords and five
assumptions, so a densely tagged item can add two full lines to the card.

### B — Progressive disclosure

The row shows at most three keywords, a `+N keyword` overflow count, and a
`+N inferred` count when assumptions are enabled. The **dive** panel is the
complete record. The row height stays bounded at the tag cap, and assumptions never
occupy row space. The cost is a second presentation path that must agree with the
detail, which one template helper can own.

### C — Classification ledger

A two-row definition list with visible `Keywords` and `Assumptions` labels. The
label, dashed border and `~` marker make the fact/guess distinction survive
without colour. It is the clearest and the tallest option, and the label column
stacks on mobile.

## Architecture map

- **Rendering.** Server-rendered Go templates under `internal/web/templates`,
  embedded with `go:embed` (`internal/web/embed.go`). htmx is vendored; there is
  no SPA or client router. Row mutations (seen, hide, note, bookmark) post and
  swap the row partial.
- **Row data.** `rowData` (`internal/web/web.go:545`) is populated at `:1393`
  and consumed by `partials/row.html`; the dive panel is
  `partials/brief.html`. Content tags have no fields or markup yet.
- **Settings.** `internal/web/settings_fields.go` is the single list of editable
  fields; the saved config is versioned in the store. No `classification.*`
  field specs exist, so the display controls are still to be added.
- **Classification storage.** `tags`, `tag_aliases`, `item_tags` and
  `item_classification`. `item_tags.kind` is `keyword` or `assumption`, and
  `idx_item_tags_tag(tag_id, kind, item_id)` backs reverse lookup. Content tags
  are deliberately separate from `items.tags`, which is the source feed's own
  metadata (see `docs/store.md`).
- **Navigation and filtering.** Feed / Sources / Briefing / Maze; the feed bar
  filters source, feed tags, search, published window, score, view and sort.
  Content tags are not wired into it, and that is out of scope for #40.
- **Frontend conventions.** Oceanic palette and IBM Plex Mono terminal register;
  elevated row cards; radio-driven why/note/dive tabs; pill-shaped feed tags and
  chips; `prefers-reduced-motion` and visible focus rings.

## Verified architecture notes

These were checked against `main` at `9b050e7` while writing the mockups.

- **Row view model.** `rowData` is defined at `internal/web/web.go:545` and
  populated at `internal/web/web.go:1393`. It has no classification fields today.
- **Row template.** `internal/web/templates/partials/row.html` renders the card,
  the existing why/note/dive radio tabs and the bookmark. Classification has no
  markup yet.
- **Store API.** `internal/store/classify.go` already provides
  `TagsForItem` (`:534`), `ItemsForTag` (`:564`) and `TopTags` (`:605`).
  **There is no batch `TagsForItems`.** Rendering a page of rows naively would be
  one query per row; an implementation should add a single batch read (or reuse
  a join) rather than N+1. That is a query addition, not a reimplementation of
  the classifier.
- **Caps.** `internal/classify/classify.go:23-24` sets `MaxKeywords = 8` and
  `MaxAssumptions = 5`. A row cap is a display choice, not a backend change.
- **Display settings exist in config, not in the UI.** `ShowKeywords` and
  `ShowAssumptions` are at `internal/config/classification.go:44-45`. The hard
  rule is enforced at `internal/config/run.go:520`. `internal/web/settings_fields.go`
  currently has **zero** `classification` field specs, and no web handler reads
  the two booleans; the settings section and the server-side gate are still to be
  added.
- **Existing chip language.** The app already has the pill-shaped tag chip and
  Oceanic colour palette at `internal/web/static/style.css:3429` (`.tag--c0` …
  `.tag--c7`) and the row card at `:1167`. The mockups reuse those tokens rather
  than inventing a palette.
- **Docs.** `docs/configuration.md:268` documents `classification.show_keywords`
  and `show_assumptions` and the hard rule.
- **Decision record location.** The issue asks for the decision in
  `frontend-changelog.md`, but no such file exists on `main` (checked with
  `git log --all` and a filename search). Do not create it with an unapproved
  decision; create it at the path maintainers prefer when the choice is recorded.

## Scope guard

In scope for this decision:

- row and detail rendering of content keywords and assumptions;
- visual and semantic distinction between facts and guesses;
- the two display settings and their hard rule;
- server-side visibility enforcement in API and UI;
- UI tests for valid/invalid state combinations and rendering.

Explicitly out of scope (the architecture must not block them later):

- category or interest views over feeds;
- tag filtering and search UI;
- taxonomy or implication inference;
- user-defined tags;
- clicking a tag. The markup carries `data-slug` so it is cheap to wire later.

## Validation performed

Text-only, as requested:

- HTML parsed with Python's `html.parser` and checked for balanced structure,
  duplicate IDs, missing label associations, missing `lang`/viewport/description,
  and external resource references;
- CSS brace balance and a scan for `@import` and external `url()` targets;
- a `file` check that every deliverable is UTF-8 text;
- `node --check` on `interactions.js`;
- static DOM assertions for the three legal states, the absence of an
  assumptions-only state, one `data-kind="assumption"` per assumption chip, and
  every internal link resolving to a file that exists;
- `git diff --check`.

**Not verified:** visual appearance. No screenshot or image tool was used in this
session. Manual browser acceptance is required, which is why the review checklist
on `index.html` names the resize, keyboard and state transitions to exercise.

## Proposed issue comment

Prepared for [#40](https://github.com/DanielBlei/rabbithole/issues/40). **Not
posted**; it needs the maintainer's approval and the product choice.

> Three frontend mockups for the remaining #40 decision are ready for review in
> `docs/mockups/issue-40/` (start at `index.html`). They use the same five
> specimens and the same three legal display states.
>
> 1. **A — Row chips:** every keyword and assumption on the row; dive repeats
>    the set. Smallest patch, variable row height.
> 2. **B — Progressive disclosure (recommended):** three keywords plus `+N`
>    counts on the row; the complete labelled set in the existing dive panel.
>    Stable row height and the best mobile scan.
> 3. **C — Classification ledger:** explicit `Keywords` / `Assumptions` rows
>    in the card. Clearest semantics, tallest rows.
>
> All three keep tags non-interactive, carry `data-slug` for later, never offer
> assumptions without keywords, and treat pending/failed classification as
> non-blocking. Category views, tag filtering/search, taxonomy and user tags
> remain out of scope.
>
> Please confirm the variant, the row cap (B uses three keywords), and whether
> assumptions should ever appear in the row. I will record the decision in
> `frontend-changelog.md` and implement the selected rendering and settings.
> Maintainer decision requested.

## Next step

A maintainer decision, recorded before any production template is changed. The
recommended default is **B**. See `decision-matrix.md` for the trade-offs and the
questions that still need an answer.

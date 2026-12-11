# Frontend changelog

User-visible frontend decisions, newest first. Each entry records what was
decided, why, and what it deliberately does not cover.

## Issue #40 — content categorisation display (2026-12-11)

**Decision: Variant B — progressive disclosure.** Feed rows show a bounded
classification rail; the existing Dive panel is the complete, labelled record.

- **Rows**: at most **three keyword chips per item**, followed by a
  `+1 keyword` / `+N keywords` overflow indicator when more remain. The three
  shown are the first three by the canonical slug order the store already
  returns (`internal/store/classify.go`, `ORDER BY kind, slug`); there is **no
  relevance ranking** and no stored position, by decision.
- **Assumptions never appear as individual chips on rows.** When assumptions are
  displayed at all, the row carries one compact indicator: `~N inferred`
  (dashed, dimmer, `~` marker, screen-reader label "Inferred assumptions").
- **Dive** shows the complete permitted set in two separately labelled groups —
  *Keywords* (explicitly mentioned topics) and *Assumptions* (inferred topics or
  relationships). Assumptions are dashed, unfilled, prefixed with `~` and carry
  an accessible "Inferred" label; the distinction never rests on colour alone.
- **Keywords are explicitly mentioned topics, not verified facts.** Assumptions
  are inferred topics or relationships. Keyword extraction is not verification
  of factual claims, and the UI copy does not claim otherwise.
- **Chips are non-interactive.** Markup carries `data-slug` and `data-kind` so
  a future iteration can wire click-through without rework.
- **Provenance** (`classifier vN · counts`) appears in Dive only, and only when
  the classification metadata exists to support it.
- **Backend caps unchanged**: at most 8 keywords / 5 assumptions per item,
  enforced by the classifier and stored per `internal/store/classify.go`.
  Three-per-row is a display cap only.

**Display settings** (Settings → General → Basics): one **tri-state control** —

| State | `classification.show_keywords` | `classification.show_assumptions` |
|---|---|---|
| Hidden | `false` | `false` |
| Keywords only (default) | `true` | `false` |
| Keywords and assumptions | `true` | `true` |

The invalid assumptions-only combination is unrepresentable in the UI; the
server keeps rejecting it in config validation (`internal/config/run.go`), so
the rule holds for YAML imports, API saves and the settings form alike.
Hidden classification data is **omitted from HTML and JSON**, not merely
CSS-hidden.

**States.** Pending classification shows a subtle `classifying…` indicator in
the row and an explanation in Dive. Failed classification shows a quiet
`classification unavailable` in the row; Dive shows a generic failure line with
the attempt count — never raw provider errors, credentials or provider request
contents. Successfully classified items without tags produce no row rail; Dive
says no content tags were found. A missing classification record renders
nothing in the row; Dive says the item has not been classified yet. Items with
**no keywords never show assumptions**, in the row or in Dive — an inference is
never displayed independently of the facts it was derived from.

**Rationale.** The feed is a triage surface; a stable row height beats seeing
every tag before the click. Assumptions are guesses and must stay visually and
semantically subordinate to keywords. Reusing the existing Dive panel avoids a
new surface. Decided in #40 after the Variant A (row chips, variable height)
and Variant C (labelled ledger, strongest semantics, tallest rows)
comparisons recorded in PR #97; Variant B was recommended there and confirmed
by the maintainer. See `docs/mockups/issue-40/` in #97 for the prototypes and
the decision matrix.

**Explicitly out of scope** (rejected for #40, need separate issues):
category/interest views over feeds, tag filtering or search UI, taxonomy or
implication inference, user-defined tags, clickable tags, relevance ranking,
database migrations for tag ordering.

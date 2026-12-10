# Issue #40 — decision matrix

> **This is a recommendation, not an approved product decision.** The issue
> explicitly blocks production coding on the mockup choice. Record the chosen
> variant (and the answers below) in `frontend-changelog.md` before changing
> production templates.

## How to read the scores

Each criterion is scored **1–5, where 5 is most favourable to the project**.
For **implementation complexity** and **regression risk**, 5 means the *least*
complexity or risk, so a higher total is better. The scores are engineering
judgement against the current code, not measurements.

| Criterion | A · Row chips | B · Progressive | C · Ledger | Why |
|---|---:|---:|---:|---|
| User experience | 4 | 5 | 4 | B keeps the feed scannable; A shows everything but grows rows; C is explicit but heavy. |
| Implementation complexity (5 = least) | 5 | 4 | 3 | A is one partial; B adds a truncation helper; C adds a ledger partial and more CSS. |
| Maintainability | 4 | 4 | 3 | A and B have one obvious template path; C has two semantic groups and a label column to keep responsive. |
| Accessibility | 4 | 4 | 5 | C's `dl`/`dt`/`dd` names the groups semantically; A/B rely on list labels and the `~` marker. All three avoid colour-only signalling. |
| Mobile usability | 3 | 5 | 3 | B's row is stable at the tag cap; A and C can wrap to several lines and push the next item down. |
| Architectural compatibility | 5 | 5 | 4 | A/B fit the existing `rowData` + `row.html` shape directly; C needs a new ledger partial but no route. |
| Extensibility | 3 | 4 | 5 | C is the natural home for provenance, taxonomy and future grouping; B can add detail without growing the row. |
| Regression risk (5 = least) | 5 | 4 | 3 | A touches the least template surface; B has a row/detail consistency risk; C changes row height and density most. |
| **Total** | **33** | **35** | **30** | |

## Variant notes

### A — Row chips (33)

- **Strengths:** smallest diff; every tag is visible in the scan; the dive panel
  is a straight repeat, so there is no second source of truth. Best fallback if
  the maintainer wants the smallest possible patch.
- **Weaknesses:** the backend cap is eight keywords and five assumptions. At the
  cap, the row gains two full lines, which changes the feed's rhythm and pushes
  items below the fold. On mobile the chip rail competes with the title and the
  gauge.
- **Implementation:** add keyword and assumption slices to `rowData`, render two
  lists in `partials/row.html`, repeat them in the dive panel. No helper, no new
  partial.

### B — Progressive disclosure (35) — recommended

- **Strengths:** the row is stable at any tag count. Three keywords carry the
  scan; a keyword overflow count and `+N inferred` say what is held back without spending
  height. The existing dive panel is already the place for complete detail, so
  the information architecture does not change. Best mobile result.
- **Weaknesses:** two presentation paths. The row's truncation and the dive's
  complete set must come from one helper, or a count can disagree with the list.
  Assumptions are not visible in the row at all except as a count, which is a
  deliberate product choice, not an oversight.
- **Implementation:** one helper in the view model or template computes
  `rowKeywords = first 3`, `moreKeywords = len - 3`, `assumptionCount`. The dive
  renders the full slices. No client-side state, no new route.

### C — Classification ledger (30)

- **Strengths:** the clearest semantics. A visible `Keywords` label and a visible
  `Assumptions` label, backed by `dl`/`dt`/`dd`, make the distinction legible to
  screen readers and to anyone who cannot rely on colour. The natural place for
  classifier provenance and a future taxonomy.
- **Weaknesses:** the tallest row by a clear margin; the label column costs
  horizontal space until it stacks; more template and CSS surface. On a phone it
  becomes two labelled blocks per item, which slows the scan.
- **Implementation:** a ledger partial used by the row and the dive panel. The
  `dt`/`dd` structure is the accessible name; the `~` and dashed border remain as
  a second signal. The mobile breakpoint stacks the label above the values.

## Recommendation

**Variant B**, with A as the low-risk fallback and C only if explicit per-row
labelling is judged more important than scan density.

Reasons grounded in the repository:

1. The issue's remaining scope explicitly keeps category views, filtering and
   taxonomy out. B adds no navigation and no filtering; it only changes where the
   existing data appears in the existing row/dive structure.
2. The backend cap (8/5) is real. A and C make the row's height a function of the
   classifier's output; B does not. The feed is a triage surface, so a stable row
   is worth more than showing every tag before the click.
3. The dive panel already exists and already carries the "why" and "note"
   detail. Putting the complete classification there reuses an established
   interaction instead of inventing one.
4. B's two-path risk is containable: one helper owns the truncation and the dive
   renders the same slices. A test can assert the count equals the remainder.

## Implementation sketch (any variant)

1. **View model.** Add to `rowData` (`internal/web/web.go:545`):
   `Keywords []contentTag`, `Assumptions []contentTag`,
   `Classification state` (`ok`/`pending`/`failed`) and, for the dive,
   `ClassificationError string`. Do not add HTML strings; keep the template
   escaping.
2. **Load once.** Add `TagsForItems(ctx, ids)` to `internal/store/classify.go`
   (or a join on the item query). `TagsForItem` exists at `:534` but is per item;
   using it in a row loop is N+1. Reuse the existing `ItemTag` shape.
3. **Gate before the template.** Read the saved `show_keywords` /
   `show_assumptions` from the same config snapshot the page already uses. If
   assumptions are off, omit the slice entirely (not "render hidden") so the HTML
   and the JSON API cannot leak it. The config rule is already enforced by
   `Config.validate` in `internal/config/run.go` (the
   `classification.show_assumptions` check).
4. **Render one partial.** `partials/classification.html` (or a `define` in
   `row.html`) renders the chosen variant. The dive panel includes the same
   partial. B's helper supplies the truncated row slice and counts.
5. **Settings.** Add `classification.show_keywords` and
   `classification.show_assumptions` specs to `internal/web/settings_fields.go`
   (currently zero classification specs). For the tri-state control, either a
   custom field kind that writes both booleans or two switches where the
   assumptions switch is disabled and cleared while keywords is off. The server
   must reject the invalid pair even if the UI is bypassed.
6. **Tests.** Template tests for the three states (hidden / keywords / both),
   a pending row, a failed row, and the assumption-without-keyword rejection.
   Add an API test that the assumptions field is absent when disabled. B adds a
   test that `moreKeywords + len(rowKeywords) == len(allKeywords)`.
7. **Record it.** Create `frontend-changelog.md` with the chosen variant, the row
   cap, the wording and the date. The issue names that file; it does not exist on
   `main` yet.

## Open questions — these block the decision

1. **Variant:** A, B or C?
2. **Row cap (B only):** three keywords? Four? The proposal writes the
   overflow as `+N keywords`; the mockups render `+N` with singular/plural
   agreement (`+1 keyword`, `+2 keywords`). Confirm the final wording and
   whether a small overflow should show a count at all.
3. **Assumptions on the row:** should they ever appear there (A and C), or only
   in the detail (B)? This is the core placement decision.
4. **Control shape:** one tri-state control (the mockups) or two switches with
   the assumptions switch disabled while keywords is off? Both map to the same
   two booleans and the same server rule.
5. **Pending and failure:** is the row's one-line status enough, with the detail
   in **dive**, or should a failure be silent in the row?
6. **Provenance:** keep the `classifier v1 · model · counts` line in the detail,
   or omit it until a later provenance feature?
7. **Wording:** "assumptions" in the labels versus "inferred" in the compact
   count. The issue's domain term is *assumptions*; the mockups use "inferred"
   only to make the count read as a guess.
8. **Zero-keyword items:** if the classifier returns assumptions but no keywords,
   should the row show nothing, a pending line, or the assumptions only in
   detail? The hard rule says a guess is never shown alone; an assumptions-only
   row count would break that even though the setting is legal.

## Decision record template

When the maintainer answers, record it in `frontend-changelog.md`:

```md
## Issue #40 — content categorisation display (YYYY-MM-DD)

- Variant: A | B | C
- Row cap: N keywords (B only); count wording: ...
- Assumptions on the row: yes | no
- Control: tri-state | two switches
- Pending state: row line | dive only
- Failure state: row line + dive reason | dive only
- Provenance line: keep | omit
- Notes: ...
```

## Risks and mitigations

| Risk | Mitigation |
|---|---|
| N+1 tag queries on a full feed page | Add `TagsForItems` or join tags into the existing item query; do not loop `TagsForItem`. |
| Assumptions leak through the JSON API while hidden in HTML | Gate in the view model / API serialisation, not only in CSS or the template. |
| Row and dive disagree (B) | One helper computes the truncation and the counts; test the invariant. |
| Settings UI can produce the forbidden pair | Disable/clear the assumptions control and keep the existing config validation as the second gate. |
| Category view arrives later and fights the chosen markup | Keep `data-slug` and `data-kind` on every chip; do not make tags clickable yet. |
| An item has assumptions but no keywords | Never render an assumptions-only row count; hide the rail or show the unclassified state, and keep the detail honest. |
| `frontend-changelog.md` is created with an unapproved choice | Do not create it until the maintainer answers; use the template above. |

## Acceptance checklist for the eventual implementation

- [ ] The chosen variant renders keywords and assumptions on rows and detail.
- [ ] Assumptions are visually and semantically distinct (dashed + `~` + label or
      `sr-only` text), never colour-only.
- [ ] An item with no keywords never shows an assumptions-only row count.
- [ ] Only three legal states are reachable from the UI.
- [ ] `show_assumptions: true` with `show_keywords: false` is rejected by config
      validation, the API and the UI.
- [ ] Hidden assumptions are absent from the rendered HTML and JSON, not merely
      CSS-hidden.
- [ ] Pending and failed classifications never block ingestion, scoring or the
      item list.
- [ ] Tags are non-interactive and carry `data-slug` for later.
- [ ] The feed page loads tags in one query, not N+1.
- [ ] `frontend-changelog.md` records the decision and its date.

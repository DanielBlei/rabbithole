// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// Package ingest implements the fetch -> score -> record cycle shared by the
// ingest command today and a future serve command's API/scheduler. It returns
// the cycle's Outcome as data; rendering it (markdown digest, stdout, JSON, ...)
// is the caller's concern (see the digest package).
package ingest

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/inference"
	"github.com/DanielBlei/rabbithole/internal/profile"
	"github.com/DanielBlei/rabbithole/internal/rank"
	"github.com/DanielBlei/rabbithole/internal/redact"
	"github.com/DanielBlei/rabbithole/internal/store"
)

// Options configures a single cycle.
type Options struct {
	Think  bool // enable model reasoning during scoring
	Record bool // write the cycle's items and results to the store
	// Client fetches the feeds; nil means feeds.NewClient.
	Client *http.Client
	// RunID is the history row of the run this cycle belongs to. Its feed
	// fetches are linked to it; 0 links none (CLI and dry runs).
	RunID int64
	// Demo runs the cycle over the built-in demo feed instead of the
	// configured feeds, with a fixed score and no model.
	Demo bool
}

// Outcome is the result of one cycle. Rendering it (markdown file, stdout,
// JSON response, ...) is the caller's concern.
type Outcome struct {
	Fetched int           // items within the configured recency window (age-filtered, pre-dedup), across all feeds
	Unseen  []feeds.Item  // fresh, not-yet-seen items considered for scoring
	Results []rank.Result // every scored item, sorted best-first
	Scored  int           // items the model scored, across all feeds
	Skipped int           // items skipped as already scored or as duplicate links or ids in this run
	Failed  int           // items the model failed to score
	// Sites pairs every fetched feed with the site that stands for it, for the
	// icon pass that follows the run.
	Sites []IconSite
}

// preparedFeed is one feed's post-fetch filtering result. Computing these
// before scoring lets Run assemble the whole operation's candidate set first,
// while the per-feed progress lines keep their original shape.
type preparedFeed struct {
	start         time.Time
	raw           int
	aged          int
	fetched       int
	skipped       int
	items         []feeds.Item
	scoreItems    []feeds.Item
	recordItems   []feeds.Item
	alreadyScored int
}

// Run fetches every feed in cfg, then scores every feed's fresh items whose
// link isn't already scored in db through ONE run-wide scoring pool, so
// max_parallel is a ceiling for the whole run rather than for each feed alone.
// Batches stay feed-pure: each feed is chunked separately before all batches
// share the pool, keeping per-feed progress exact. If opts.Record is set, each
// feed is then recorded under day in its own transaction (every item with its
// score, plus a digest date for the selected ones). Dedup keys on link, so a
// feed re-issuing a different id for the same article — or several feeds
// carrying one link in the same run — doesn't trigger a needless re-score.
// Per-feed recording keeps each feed's work isolated and durable — a feed that
// fails to record is logged and skipped without losing the feeds already
// committed. The returned Outcome aggregates every feed, with Results sorted
// best-first across all.
func Run(
	ctx context.Context,
	cfg config.Config,
	activeProfile profile.Snapshot,
	db *store.Store,
	day time.Time,
	opts Options,
) (Outcome, error) {
	return run(ctx, cfg, activeProfile, db, day, opts, resolveConfiguredScorer)
}

// scorerResolver resolves the configured scoring backend. Run passes
// resolveConfiguredScorer; tests inject deterministic scorers through run.
type scorerResolver func(context.Context, config.Config, bool) (rank.Scorer, error)

// run is Run with the scorer resolver injected as a seam.
func run(
	ctx context.Context,
	cfg config.Config,
	activeProfile profile.Snapshot,
	db *store.Store,
	day time.Time,
	opts Options,
	resolve scorerResolver,
) (Outcome, error) {
	logger := zerolog.Ctx(ctx)
	if opts.Client == nil {
		opts.Client = feeds.NewClient("")
	}
	var (
		configured []config.ResolvedFeed
		active     []config.ResolvedFeed
		results    []feeds.Result
		failed     int
	)
	if opts.Demo {
		logger.Info().Str("feed", demoFeed.Name).Msg("demo feed: Demo (built-in, no network)")
		active = []config.ResolvedFeed{demoFeed}
		results = []feeds.Result{fetchDemo()}
		if opts.Record {
			if err := db.RestoreDemoItem(ctx); err != nil {
				return Outcome{}, err
			}
		}
		_, failed = tallyFetches(results)
	} else {
		// One read of the feed set for the whole run. The Sources page can edit
		// feeds while this is in flight, and a run that re-read the store partway
		// through would fetch one set and tag against another.
		var err error
		configured, err = ResolveFeeds(ctx, db)
		if err != nil {
			return Outcome{}, err
		}
		// Only enabled feeds are fetched; a disabled one is parked, not deleted,
		// so it stays in the store (and on the Sources page) without costing a request.
		active = config.EnabledFeeds(configured)
		for _, f := range active {
			logger.Debug().Str("feed", f.Name).Str("url", redact.URL(f.URL)).Str("type", string(f.Type)).
				Str("since", f.Since.String()).Int("max_items", f.MaxItems).Msg("configured feed")
		}
		if disabled := len(configured) - len(active); disabled > 0 {
			logger.Info().Int("disabled", disabled).Msg("skipping disabled feeds")
		}
		if len(active) == 0 {
			// Not an early return: the cycle still runs to completion (over nothing)
			// so a successful run always ends with the "ingest complete" line the
			// run manager and its log tail rely on.
			logger.Warn().Msg("no enabled feeds; nothing to ingest")
		}
		logger.Info().Int("feeds", len(active)).Msg("ingesting feeds")

		// The effective inference settings, once per run, so a log can answer
		// "how was this run scored" without digging through the config file.
		// Logged whether or not the scorer ends up resolving: it describes the
		// run's configuration, not a connection.
		logger.Info().Str("provider", cfg.Inference.Provider).Str("model", cfg.Inference.Model).
			Int("batch_size", cfg.Inference.BatchSize).Int("max_parallel", cfg.Inference.MaxParallel).
			Bool("think", opts.Think).Bool("adaptive_ranking", cfg.AdaptiveRankingEnabled()).
			Msg("inference settings")

		fetchStart := time.Now()
		// dispatchFetch returns one Result per feed, positionally: results[i] is
		// active[i]'s outcome. That pairing is used directly below rather than
		// flattening the items and regrouping them by feed name.
		results = dispatchFetch(ctx, opts.Client, active)
		var fetched int
		fetched, failed = tallyFetches(results)
		logger.Info().Int("items", fetched).Int("failed_feeds", failed).
			Str("elapsed", time.Since(fetchStart).Round(100*time.Millisecond).String()).Msg("fetched items")

		// Per-feed fetch outcomes are recorded whether or not the run records
		// items: a dead feed should surface even on a --dry-run. Best-effort:
		// history is observability and must never fail the run.
		if err := recordFeedFetches(ctx, db, opts.RunID, active, results); err != nil {
			logger.Warn().Err(err).Msg("recording feed fetch history failed")
		}

		// Items carry their feed's tags, written when they're inserted. An already
		// scored item is never re-inserted, so retagging a feed in the feeds file
		// reaches its existing items only through this sync. Best-effort, like the
		// history above.
		if err := db.SyncSourceTags(ctx, ConfiguredTags(configured)); err != nil {
			logger.Warn().Err(err).Msg("syncing feed tags failed")
		}
	}

	// Apply each feed's filters before scoring so the feedback snapshot can
	// exclude every item this run may score. Otherwise an explicitly rated
	// candidate could appear as an example for its own score, and batches would
	// see different feedback depending on which feed had been processed first.
	prepared := make([]preparedFeed, len(active))
	var candidates []feeds.Item
	// feedOfItem maps each candidate back to the active feed it came from, so
	// the post-scoring pass can attribute a score to exactly one feed without
	// trusting the item's Source label. Observations of one article are grouped
	// under a single canonical row, so every key here has exactly one owner.
	feedOfItem := make(map[string]int)

	// Observation of one filtered item against its resolved identity. Resolution
	// may point at a persisted row (Exists) or, for a brand-new item, carry a
	// provisional canonical ID (its parser-derived ID) that the database does not
	// store yet.
	type observation struct {
		feed int
		item feeds.Item
		res  store.ItemIdentityResolution
	}
	var observations []observation

	// Filter and resolve each feed independently; grouping is decided only after
	// every feed is resolved, so cross-feed duplicates reconcile the same way
	// regardless of feed processing order.
	for i, f := range active {
		feedItems := results[i].Items
		p := preparedFeed{raw: len(feedItems)}
		if len(feedItems) > 0 {
			p.start = time.Now()
			fresh := filterByAge(feedItems, f.Since)
			p.aged = len(fresh)
			fresh = capNewest(fresh, f.MaxItems)
			p.fetched = len(fresh)
			if len(fresh) > 0 {
				resolutions, rerr := db.ResolveItems(ctx, fresh)
				if rerr != nil {
					return Outcome{}, rerr
				}
				for _, res := range resolutions {
					observations = append(observations, observation{feed: i, item: res.Item, res: res})
				}
			}
		}
		prepared[i] = p
	}

	// Reconcile provisional owners with persisted rows. A provisional owner is a
	// canonical ID claimed for a new item the database has not stored yet; when a
	// later observation resolves that same article to a persisted row, the two
	// claims must be unified rather than reported as a conflict between two rows
	// (only the provisional claim does not exist). Two distinct persisted rows
	// linked to one article remain a genuine conflict.
	persistedID := make(map[string]bool)
	for _, o := range observations {
		if o.res.Exists {
			persistedID[o.res.CanonicalID] = true
		}
	}
	parent := make(map[string]string)
	var find func(string) string
	find = func(x string) string {
		root, ok := parent[x]
		if !ok {
			parent[x] = x
			return x
		}
		if root != x {
			root = find(root)
			parent[x] = root
		}
		return root
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		// A persisted row wins as the root so the group keeps its real ID;
		// otherwise the smaller string wins so results are order-independent.
		switch {
		case persistedID[ra] && !persistedID[rb]:
			parent[rb] = ra
		case persistedID[rb] && !persistedID[ra]:
			parent[ra] = rb
		default:
			if rb < ra {
				ra, rb = rb, ra
			}
			parent[rb] = ra
		}
	}
	keyOwners := make(map[string][]string)
	var keyOrder []string
	addKey := func(key, canonical string) {
		if key == "" {
			return
		}
		if _, ok := keyOwners[key]; !ok {
			keyOrder = append(keyOrder, key)
		}
		keyOwners[key] = append(keyOwners[key], canonical)
	}
	for _, o := range observations {
		addKey("id:"+o.item.ID, o.res.CanonicalID)
		if strings.TrimSpace(o.item.GUID) != "" {
			addKey("guid:"+o.item.GUID, o.res.CanonicalID)
		}
		if strings.TrimSpace(o.item.Link) != "" {
			addKey("link:"+o.item.Link, o.res.CanonicalID)
		}
	}
	for _, key := range keyOrder {
		owners := keyOwners[key]
		var persisted []string
		seenPersisted := make(map[string]bool, len(owners))
		for _, c := range owners {
			if persistedID[c] {
				root := find(c)
				if !seenPersisted[root] {
					seenPersisted[root] = true
					persisted = append(persisted, root)
				}
			}
		}
		if len(persisted) > 1 {
			return Outcome{}, fmt.Errorf(
				"%w: identity key %s maps to persisted rows %v",
				store.ErrItemIdentityConflict, key, persisted,
			)
		}
		target := owners[0]
		if len(persisted) == 1 {
			target = persisted[0]
		}
		for _, c := range owners {
			union(target, c)
		}
	}

	type identityGroup struct {
		canonical string
		persisted bool
		scored    bool
		members   []int // observation indices, in feed order
	}
	groupByRoot := make(map[string]*identityGroup)
	var groupOrder []string
	for idx, o := range observations {
		root := find(o.res.CanonicalID)
		g := groupByRoot[root]
		if g == nil {
			g = &identityGroup{canonical: root, persisted: persistedID[root]}
			groupByRoot[root] = g
			groupOrder = append(groupOrder, root)
		}
		if o.res.Exists && o.res.Scored {
			g.scored = true
		}
		g.members = append(g.members, idx)
	}

	keptScored := make([]int, len(active))
	for _, root := range groupOrder {
		g := groupByRoot[root]
		rep := observations[g.members[0]]
		// Link and GUID come from the most authoritative observation: the one
		// that carries a GUID (so a GUID-based move or backfill wins), else the
		// first with a link. The synthesized record item is placed in the feed of
		// the first observation so cross-feed duplicates persist exactly once.
		link := ""
		guid := ""
		feedID := ""
		for _, mi := range g.members {
			m := observations[mi].item
			if guid == "" && strings.TrimSpace(m.GUID) != "" {
				guid = m.GUID
			}
			if link == "" && strings.TrimSpace(m.GUID) != "" && strings.TrimSpace(m.Link) != "" {
				link = m.Link
			}
			if feedID == "" && strings.TrimSpace(m.FeedID) != "" {
				feedID = m.FeedID
			}
		}
		if link == "" {
			for _, mi := range g.members {
				if m := observations[mi].item; strings.TrimSpace(m.Link) != "" {
					link = m.Link
					break
				}
			}
		}

		fi := rep.feed
		keep := rep.item
		keep.ID = g.canonical
		prepared[fi].items = append(prepared[fi].items, keep)
		feedOfItem[g.canonical] = fi
		if !g.scored {
			prepared[fi].scoreItems = append(prepared[fi].scoreItems, keep)
		} else {
			keptScored[fi]++
		}

		needRecord := !g.persisted || !g.scored
		for _, mi := range g.members {
			if observations[mi].res.RequiresMetadataUpdate {
				needRecord = true
				break
			}
		}
		if needRecord {
			record := rep.item
			record.ID = g.canonical
			record.GUID = guid
			record.FeedID = feedID
			record.Link = link
			prepared[fi].recordItems = append(prepared[fi].recordItems, record)
		}
	}

	obsPerFeed := make([]int, len(active))
	for _, o := range observations {
		obsPerFeed[o.feed]++
	}
	for i := range prepared {
		// Items that grouped into a row first claimed by another feed were
		// skipped as duplicates; kept items already scored are skipped too.
		prepared[i].skipped = (obsPerFeed[i] - len(prepared[i].items)) + keptScored[i]
		prepared[i].alreadyScored = keptScored[i]
		candidates = append(candidates, prepared[i].scoreItems...)
	}

	// Run-wide scoring progress: batches are counted across every feed, so a
	// long run can report its position in the whole scoring operation and
	// not only within the feed currently being scored. batchCount mirrors
	// rank.Chunk's chunking so the run-wide "of" is the exact sum of the
	// per-feed totals the progress callbacks report.
	runBatches := 0
	for _, p := range prepared {
		runBatches += batchCount(len(p.scoreItems), cfg.Inference.BatchSize)
	}

	// One accounting record per enabled feed — including feeds that fetched
	// nothing, failed to fetch, or had nothing new to score — so the log alone
	// answers what each feed contributed. Emitted as a pass of its own before
	// scoring setup: loadScoringContext and scorer resolution can both abort the
	// run, and the per-feed counts are already known from results and prepared,
	// so a failed run still accounts for every feed. raw is what the fetch
	// returned, filtered what survived the age window and item cap, new the
	// candidates actually scored, skipped what dedup removed. A fetch failure
	// is a plain boolean: transport errors can embed the full request URL,
	// credentials in query parameters included, so the raw error string must
	// not reach the log.
	//
	// This pass also precomputes each feed's batch total. The run-wide pool
	// completes batches in completion order, not feed order, so the per-feed
	// progress line needs its own exact "of" from the pre-pass.
	feedBatchTotals := make([]int, len(active))
	for i, f := range active {
		p := prepared[i]
		feedBatchTotals[i] = batchCount(len(p.scoreItems), cfg.Inference.BatchSize)
		logger.Info().Str("feed", f.Name).
			Int("raw", p.raw).Int("filtered", p.fetched).
			Int("new", len(p.scoreItems)).Int("skipped", p.skipped).
			Bool("fetch_failed", results[i].Err != nil).
			Msg("feed accounting")
	}

	var err error
	scoringContext := rank.ProfileContext(activeProfile.Content)
	if len(candidates) > 0 && !opts.Demo {
		scoringContext, err = loadScoringContext(
			ctx, db, activeProfile, candidates, cfg.AdaptiveRankingEnabled(),
		)
		if err != nil {
			return Outcome{}, err
		}
	}

	runStart := time.Now()
	// Counts are written straight into outcome as each feed is processed
	// (rather than into locals assigned at the end), so a feed that aborts the
	// run early (a DB error, a backend that fails to resolve) still returns
	// accurate counts for the feeds already completed, instead of resetting
	// everything to zero.
	outcome := Outcome{}
	if !opts.Demo {
		outcome.Sites = iconSites(active, results)
	}
	for i, f := range active {
		p := prepared[i]
		if p.raw == 0 {
			continue
		}
		logger.Debug().Str("feed", f.Name).Int("before", p.raw).Int("after", p.aged).
			Int("dropped_old", p.raw-p.aged).Str("since", f.Since.String()).
			Msg("age filter applied")
		if p.aged > p.fetched {
			logger.Debug().Str("feed", f.Name).Int("dropped_over_cap", p.aged-p.fetched).
				Int("max_items", f.MaxItems).Msg("item cap applied")
		}
		outcome.Fetched += p.fetched
		outcome.Skipped += p.skipped

		// One line per feed says what there is to do: how many new items to
		// score and how many were skipped as already scored. new=0 means there
		// was nothing to process for this feed.
		logger.Info().Str("feed", f.Name).Int("new", len(p.scoreItems)).Int("skipped", p.skipped).
			Msg("processing feed")
	}

	var scores map[string]rank.ItemScore
	model := store.DemoItemModel
	if len(candidates) > 0 {
		// Resolve/validate the backend only when there is something to score,
		// so a run with nothing new never reaches the model.
		var scorer rank.Scorer = demoScorer{}
		if !opts.Demo {
			if cfg.Inference.Provider != config.ProviderHeuristic {
				logger.Info().Str("backend", cfg.Inference.Provider).Msg("connecting to model")
			}
			scorer, err = resolve(ctx, cfg, opts.Think)
			if err != nil {
				return outcome, err
			}
			model = cfg.Inference.Model
		}

		// One shared pool for the whole run. groups is indexed by active feed,
		// so a completed batch's Group identifies the feed whose per-feed
		// progress line it advances. Empty groups contribute no batches.
		groups := make([][]feeds.Item, len(active))
		for i := range prepared {
			groups[i] = prepared[i].scoreItems
		}
		scoreStart := time.Now()
		scores = rank.ScoreGroups(
			ctx, scorer, scoringContext.Profile, groups, cfg.Inference.BatchSize, cfg.Inference.MaxParallel,
			rank.WithFeedback(scoringContext.Feedback),
			rank.OnBatchProgress(func(p rank.BatchProgress) {
				f := active[p.Group]
				logger.Info().Str("feed", f.Name).Int("done", p.GroupDone).Int("of", feedBatchTotals[p.Group]).
					Str("elapsed", time.Since(scoreStart).Round(100*time.Millisecond).String()).
					Msg("scoring progress")
				logger.Info().Int("done", p.Done).Int("of", runBatches).
					Int("in_flight", p.InFlight).Int("peak", p.Peak).
					Str("elapsed", time.Since(runStart).Round(100*time.Millisecond).String()).
					Msg("run scoring progress")
			}),
		)
		// A cancel that arrived while batches were in flight stops the run
		// before the Record loop. Nothing from this run is persisted, while
		// rows committed by earlier runs stay untouched.
		if err := ctx.Err(); err != nil {
			return outcome, err
		}
	}

	// Persist per feed, in active (config/display) order, even though
	// scoring completed run-wide. Each feed keeps its own transaction and
	// its own Result select, so one feed's record failure cannot roll back
	// another's already committed work.
	for i, f := range active {
		p := prepared[i]
		if len(p.items) == 0 && len(p.recordItems) == 0 {
			// A feed can be duplicate-only (its items all resolved to a row an
			// earlier feed already claimed) yet still carry metadata the owner
			// lacks, e.g. a GUID backfill. Skip only when there is nothing at
			// all to persist.
			continue
		}
		feedScores := scoresForFeed(scores, p.scoreItems, feedOfItem, i)
		failed := len(p.scoreItems) - len(feedScores)
		outcome.Failed += failed
		logger.Info().Str("feed", f.Name).Int("processed", len(feedScores)).Int("failed", failed).
			Msg("items processed")
		selected := rank.Select(p.items, feedScores)

		if opts.Record && len(p.recordItems) > 0 {
			if err := record(ctx, db, p.recordItems, feedScores, model, activeProfile, day); err != nil {
				logger.Warn().Str("feed", f.Name).Err(err).Msg("recording feed failed, skipping")
				continue
			}
			logger.Info().Str("feed", f.Name).Int("recorded", len(p.recordItems)).Int("scored", len(feedScores)).
				Int("results", len(selected)).Int("failed", failed).
				Str("elapsed", time.Since(p.start).Round(100*time.Millisecond).String()).Msg("ingested to db")
		}

		outcome.Unseen = append(outcome.Unseen, p.scoreItems...)
		outcome.Results = append(outcome.Results, selected...)
		outcome.Scored += len(feedScores)
	}

	// Each feed selected its own results; re-sort the merged set so the digest
	// is ordered best-first across every feed.
	rank.SortResults(outcome.Results)
	logger.Info().Int("feeds", len(active)).Int("fetched", outcome.Fetched).
		Int("failed_feeds", failed).
		Int("scored", outcome.Scored).Int("skipped", outcome.Skipped).Int("failed", outcome.Failed).
		Int("selected", len(outcome.Results)).
		Str("elapsed", time.Since(runStart).Round(100*time.Millisecond).String()).Msg("ingest complete")

	return outcome, nil
}

func resolveConfiguredScorer(
	ctx context.Context,
	cfg config.Config,
	think bool,
) (rank.Scorer, error) {
	return inference.Resolve(ctx, cfg.Inference, think, cfg.Inference.EffectiveSystemPrompt())
}

// ResolveFeeds reads the configured feeds out of the store and walks them
// through the defaults cascade, answering "what will this feed actually fetch".
func ResolveFeeds(ctx context.Context, db *store.Store) ([]config.ResolvedFeed, error) {
	doc, err := db.FeedsDoc(ctx)
	if err != nil {
		return nil, err
	}
	return config.ResolveFeeds(doc)
}

// ConfiguredTags maps every configured feed's name — the value items record as
// their source — to its resolved tags. Disabled feeds are included: their
// items are still in the store and still belong to their tags.
func ConfiguredTags(configured []config.ResolvedFeed) map[string][]string {
	tags := make(map[string][]string, len(configured))
	for _, f := range configured {
		tags[f.Name] = f.Tags
	}
	return tags
}

// tallyFetches counts the items fetched across every source and how many
// sources failed.
func tallyFetches(results []feeds.Result) (items, failed int) {
	for _, r := range results {
		items += len(r.Items)
		if r.Err != nil {
			failed++
		}
	}
	return items, failed
}

// recordFeedFetches appends each source's fetch outcome to the feed history so
// a feed that has stopped resolving is visible in the UI instead of only in
// one run's log, then trims the history to its retention bound. feeds and
// results are positionally paired (see Run). A positive runID links the rows
// to that run's history row.
func recordFeedFetches(
	ctx context.Context,
	db *store.Store,
	runID int64,
	feedCfgs []config.ResolvedFeed,
	results []feeds.Result,
) error {
	fetches := make([]store.FeedFetch, 0, len(results))
	for i, r := range results {
		f := store.FeedFetch{
			FeedID:  feedCfgs[i].ID,
			Name:    r.Source.Name,
			URL:     redact.URL(r.Source.URL),
			Items:   len(r.Items),
			Elapsed: r.Elapsed,
			At:      r.At,
		}
		if r.Err != nil {
			f.Error = redact.String(r.Err.Error())
		}
		fetches = append(fetches, f)
	}
	if err := db.RecordRunFetches(ctx, runID, fetches); err != nil {
		return err
	}
	// Append-only needs a ceiling; trimming here keeps it tied to the only
	// thing that grows the table.
	return db.PruneFeedFetches(ctx, 0)
}

// batchCount reports how many scoring batches rank.Chunk splits items into,
// mirroring its batchSize < 1 means 1 rule, so run-wide progress totals are
// the exact sum of the per-feed totals.
func batchCount(items, batchSize int) int {
	if items <= 0 {
		return 0
	}
	if batchSize < 1 {
		batchSize = 1
	}
	return (items + batchSize - 1) / batchSize
}

// scoresForFeed slices one feed's verdicts out of the run-wide score map.
// feedOfItem was built during the pre-pass, so attribution follows the feed
// that actually contributed the candidate rather than re-deriving it from the
// item's Source label.
func scoresForFeed(
	scores map[string]rank.ItemScore,
	items []feeds.Item,
	feedOfItem map[string]int,
	feed int,
) map[string]rank.ItemScore {
	out := make(map[string]rank.ItemScore, len(items))
	for _, item := range items {
		owner, ok := feedOfItem[item.ID]
		if !ok || owner != feed {
			continue
		}
		if score, ok := scores[item.ID]; ok {
			out[item.ID] = score
		}
	}
	return out
}

// capNewest keeps at most maxItems items, newest first. maxItems <= 0 means
// uncapped. Items with no publish date sort last: an unknown date shouldn't
// outrank a known-recent one for a scarce slot.
func capNewest(items []feeds.Item, maxItems int) []feeds.Item {
	if maxItems <= 0 || len(items) <= maxItems {
		return items
	}
	sorted := make([]feeds.Item, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i].Published, sorted[j].Published
		if a.IsZero() != b.IsZero() {
			return b.IsZero()
		}
		return a.After(b)
	})
	return sorted[:maxItems]
}

// filterByAge keeps items published within the window. Items with no publish
// date are kept (age unknown) and deduped later by the store.
func filterByAge(items []feeds.Item, since time.Duration) []feeds.Item {
	cutoff := time.Now().Add(-since)
	out := items[:0:0]
	for _, it := range items {
		if it.Published.IsZero() || it.Published.After(cutoff) {
			out = append(out, it)
		}
	}
	return out
}

// record persists every scored item's verdict. Each scored item is stamped with
// the run day (digested_on), so the store retains when a score was produced.
func record(
	ctx context.Context,
	db *store.Store,
	all []feeds.Item,
	scores map[string]rank.ItemScore,
	model string,
	activeProfile profile.Snapshot,
	day time.Time,
) error {
	var entries []store.DigestEntry
	for _, it := range all {
		sc, ok := scores[it.ID]
		if !ok {
			continue
		}
		entries = append(entries, store.DigestEntry{
			Item:             it,
			Score:            sc.Score,
			Reason:           sc.Reason,
			Model:            model,
			ProfileID:        activeProfile.ID,
			ProfileName:      activeProfile.Name,
			ProfileHash:      activeProfile.Hash,
			FeedbackPositive: sc.Feedback.Positive,
			FeedbackNegative: sc.Feedback.Negative,
			FeedbackHash:     sc.Feedback.Hash,
			Digested:         true,
		})
	}
	return db.Record(ctx, all, entries, day)
}

// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/DanielBlei/rabbithole/internal/briefing"
	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/decisionbrief"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/httplog"
	"github.com/DanielBlei/rabbithole/internal/inference"
	"github.com/DanielBlei/rabbithole/internal/ingest"
	"github.com/DanielBlei/rabbithole/internal/library"
	"github.com/DanielBlei/rabbithole/internal/profilemgr"
	"github.com/DanielBlei/rabbithole/internal/rank"
	"github.com/DanielBlei/rabbithole/internal/store"
)

// Each page gets its own template set — layout + the shared partials + that one
// page file — rather than one global set. The pages both define "content" and
// "scripts" blocks for the layout to fill; parsing them into a single set would
// make the second page's blocks clobber the first's. Per-page sets keep them
// apart. The partials are uniquely named, so loading all of them into every set
// is harmless (a page just ignores the ones it doesn't use). Parsed once at
// startup; a parse failure is a build-time mistake, so fail fast.
var (
	feedTmpl     = pageTmpl("feed.html")
	mazeTmpl     = pageTmpl("maze.html")
	sourcesTmpl  = pageTmpl("sources.html")
	briefingTmpl = pageTmpl("briefing.html")
)

// pageTmpl builds the template set for one page: the shared layout and partials
// plus the named page file under templates/.
func pageTmpl(page string) *template.Template {
	return template.Must(
		template.New(page).
			Funcs(template.FuncMap{
				"tip": tipFor, "ttl": ttl, "monogram": monogram, "fav": fav, "clip": clipText, "tier": tierWords,
				"findFailed": func() string { return findErrorFallback },
			}).
			ParseFS(
				templatesFS,
				"templates/layout.html",
				"templates/partials/*.html",
				"templates/"+page,
			),
	)
}

// ttl renders a section title with each space wrapped in a span.sp, so the
// Default theme can draw the space as a hyphen (a space is invisible in CSS
// once wrapped). The words are escaped first, so the result is safe HTML.
func ttl(s string) template.HTML {
	return template.HTML(strings.ReplaceAll(html.EscapeString(s), " ", `<span class="sp"> </span>`))
}

var pageSizes = []int{10, 25, 50}

const defaultPageSize = 10

func pageSize(v string) int {
	if n, err := strconv.Atoi(v); err == nil && slices.Contains(pageSizes, n) {
		return n
	}
	return defaultPageSize
}

func nextPageSize(size int) int {
	i := slices.Index(pageSizes, size)
	return pageSizes[(i+1)%len(pageSizes)]
}

func pageNumber(v string) int {
	if n, err := strconv.Atoi(v); err == nil && n > 1 {
		return n
	}
	return 1
}

func pageCount(total, size int) int {
	return max(1, (total+size-1)/size)
}

func pageURL(q url.Values, page int) string {
	left := url.Values{}
	for k, vs := range q {
		if k != "page" {
			left[k] = vs
		}
	}
	if page > 1 {
		left.Set("page", strconv.Itoa(page))
	}
	if len(left) == 0 {
		return "/feed"
	}
	return "/feed?" + left.Encode()
}

func sizeURL(q url.Values, size int) string {
	left := url.Values{}
	for k, vs := range q {
		if k != "page" && k != "size" {
			left[k] = vs
		}
	}
	left.Set("size", strconv.Itoa(size))
	return "/feed?" + left.Encode()
}

// maxSearchLen caps the search control's text. Long enough for a headline,
// short enough that the query string stays a link someone can share.
const maxSearchLen = 120

// Score tiers: high signal at 7 and above, mid at 4, low below. Aliased from
// rank so the page and the benchmark's digest cutoff cannot drift apart.
const (
	highSignalScore = rank.HighSignalScore
	midSignalScore  = rank.MidSignalScore
)

// The score scale the slider runs, and the one the store records: 0-10, both
// ends included. A selection spanning the whole of it is the filter off.
const (
	scoreFloor = 0
	scoreCeil  = 10
)

// What the thumbs write to user_score. Both sit inside the store's 0-10 range,
// so a finer-grained control can replace them without touching the column.
const (
	rateUp   = 10
	rateDown = 0
)

// Web renders the HTML frontend over the same store the JSON API uses.
type Web struct {
	db       *store.Store
	src      config.Source
	ing      *ingest.Manager
	profiles *profilemgr.Service
	library  *library.Loader
	briefs   *decisionbrief.Service

	// feedClient is the guarded client the Add form's find and preview fetch
	// through; nil builds a default one on first use.
	feedClient     *http.Client
	feedClientOnce sync.Once

	// now is the clock the Sources page reads; nil is time.Now.
	now      func() time.Time
	srcStats statsCache // per-source volume and signal, shared by every Sources response
	feed     feedCache
	undo     undoLog // recent Manage changes their Undo toast can reverse

	sessions    *sessionStore // logged-in browsers, in memory: a restart logs everyone out
	imports     *importPlanStore
	limiter     *loginLimiter
	hashing     chan struct{}  // password-hash slots, hashSlots wide
	trusted     []netip.Prefix // proxies whose forwarding headers are believed
	proxyMu     sync.Mutex
	proxyWarned map[netip.Addr]bool // peers already given the untrusted-proxy warning
	dev         bool                // serve assets no-cache, for editing them live

	managedBy string // the --config file, "" without one

	env       EnvSource  // where api key variables came from, for the settings page
	storeInfo *StoreInfo // what boot knew about the store, nil when not reported

	// libraryWait bounds how long the Library page waits for a library that has not loaded.
	libraryWait time.Duration

	envFile    *config.EnvFile // the .env a pasted key is written to
	noEnvWrite bool            // --no-env-write: pasting a key is refused
	// scorerCheck builds the scorer for "Test connection"; nil uses the real one.
	scorerCheck func(context.Context, config.Config) error
	// briefingGen builds the briefing generator; nil uses the configured provider.
	briefingGen func(context.Context, config.Config) (briefing.Generator, error)
	// briefingSvc is shared across requests so single-flight spans them.
	briefingSvc *briefing.Service
}

// New returns a Web backed by db, reading the run config from src once per request. ing owns the
// in-process ingest runs the UI triggers and watches.
func New(db *store.Store, src config.Source, ing *ingest.Manager) *Web {
	w := &Web{
		db: db, src: src, ing: ing,
		profiles:    profilemgr.New(db),
		library:     library.NewLoader(library.Options{}),
		libraryWait: libraryWaitDefault,
		sessions:    newSessionStore(), imports: newImportPlanStore(), limiter: newLoginLimiter(),
		hashing: make(chan struct{}, hashSlots), trusted: DefaultTrustedProxies,
	}
	w.briefingSvc = w.newBriefingService()
	w.briefs = decisionbrief.New(
		db,
		w.profiles,
		func(ctx context.Context) (decisionbrief.Generator, decisionbrief.Provenance, error) {
			cfg, _, err := src.Active(ctx)
			if err != nil {
				return nil, decisionbrief.Provenance{}, err
			}
			eff := cfg.Effective()
			return inference.ResolveBrief(ctx, eff.Inference, eff.Inference.ThinkEnabled())
		},
	)
	return w
}

// SetBriefGenerator replaces the Decision Brief generator. It exists for tests
// so a dive can run without a model server.
func (s *Web) SetBriefGenerator(f decisionbrief.GeneratorFunc) {
	s.briefs = decisionbrief.New(s.db, s.profiles, f)
}

// SetBriefFetcher replaces the article fetcher. It exists for tests.
func (s *Web) SetBriefFetcher(f decisionbrief.Fetcher) { s.briefs.SetFetcher(f) }

// pagePromptUser is the shell-prompt name the pages wear. A stored config that
// cannot be read is logged and the default name is used: these pages need
// nothing else from it, so they keep rendering.
func (s *Web) pagePromptUser(ctx context.Context) string {
	cfg, _, err := s.src.Active(ctx)
	return promptUserFrom(cfg, err)
}

func promptUserFrom(cfg config.Config, err error) string {
	if err != nil {
		log.Warn().Err(err).Msg("run config unreadable; using the default prompt user")
		return promptUser("")
	}
	return promptUser(cfg.User)
}

func groupedParam(param string) string {
	if param == "0" || param == "1" {
		return param
	}
	return ""
}

// An explicit grouped=1 or 0 wins; otherwise the config default applies (on when
// unset or unreadable).
func groupedFrom(cfg config.Config, err error, param string) bool {
	switch param {
	case "1":
		return true
	case "0":
		return false
	}
	if err != nil {
		log.Warn().Err(err).Msg("run config unreadable; grouping stories by default")
		return true
	}
	return cfg.GroupStoriesEnabled()
}

// promptUser picks the shell-prompt name: the configured user, or the OS login
// name when config leaves it blank. If even that can't be read, it stays empty
// and the prompt renders as just "@rabbithole".
func promptUser(configured string) string {
	if configured != "" {
		return configured
	}
	return config.DefaultUser()
}

// Routes returns the web handler: the digest ("feed") page — the landing page,
// served at both "/" and "/feed" — the Maze day-to-day tools page at "/maze",
// their htmx mutation routes, and the embedded static assets at "/static/".
func (s *Web) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleFeed)
	mux.HandleFunc("GET /feed", s.handleFeed)
	mux.HandleFunc("GET /maze", s.handleMaze)
	mux.HandleFunc("GET /briefing", s.handleBriefing)
	mux.HandleFunc("POST /briefing/generate", s.handleBriefingGenerate)
	mux.HandleFunc("GET /briefing/status", s.handleBriefingStatus)
	mux.HandleFunc("GET /briefing/calendar", s.handleBriefingCalendar)
	mux.HandleFunc("GET /briefing/export", s.handleBriefingExport)
	mux.HandleFunc("GET /settings", s.handleSettingsIndex)
	mux.HandleFunc("GET /settings/{tab}", s.handleSettings)
	mux.HandleFunc("POST /settings/review", s.handleSettingsReview)
	mux.HandleFunc("POST /settings/save", s.handleSettingsSave)
	mux.HandleFunc("POST /settings/test", s.handleSettingsTest)
	mux.HandleFunc("POST /settings/key", s.handleSettingsKey)
	mux.HandleFunc("POST /settings/rollback", s.handleSettingsRollback)
	mux.HandleFunc("GET /settings/versions/{n}/diff", s.handleSettingsVersionDiff)
	mux.HandleFunc("GET /settings/export", s.handleSettingsExport)
	mux.HandleFunc("GET /settings/import", s.handleSettingsImportDialog)
	mux.HandleFunc("POST /settings/import/preview", s.handleSettingsImportPreview)
	mux.HandleFunc("POST /settings/import/apply", s.handleSettingsImportApply)
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.handleLogout)
	mux.HandleFunc("GET /setup", s.handleSetupPage)
	mux.HandleFunc("POST /setup", s.handleSetup)
	mux.HandleFunc("POST /account/remember", s.handleRemember)
	mux.HandleFunc("POST /account/everywhere", s.handleEverywhere)
	mux.HandleFunc("GET /profiles", s.handleProfiles)
	mux.HandleFunc("GET /profiles/new", s.handleProfileNew)
	mux.HandleFunc("GET /profiles/{id}/edit", s.handleProfileEdit)
	mux.HandleFunc("GET /profiles/{id}/confirm-delete", s.handleProfileConfirmDelete)
	mux.HandleFunc("POST /profiles", s.handleProfileCreate)
	mux.HandleFunc("POST /profiles/{id}", s.handleProfileUpdate)
	mux.HandleFunc("POST /profiles/{id}/duplicate", s.handleProfileDuplicate)
	mux.HandleFunc("POST /profiles/{id}/active", s.handleProfileActive)
	mux.HandleFunc("GET /profiles/rescore", s.handleProfileConfirmRescore)
	mux.HandleFunc("POST /profiles/rescore", s.handleProfileRescore)
	mux.HandleFunc("DELETE /profiles/{id}", s.handleProfileDelete)
	mux.HandleFunc("GET /sources", s.handleSources)
	mux.HandleFunc("GET /sources/manage", s.handleSourcesManage)
	mux.HandleFunc("GET /sources/new", s.handleSourceNew)
	mux.HandleFunc("GET /sources/live", s.handleSourcesLive)
	mux.HandleFunc("GET /sources/check", s.handleSourceCheck)
	mux.HandleFunc("GET /sources/defaults", s.handleSourceDefaults)
	mux.HandleFunc("GET /sources/export", s.handleSourceExport)
	mux.HandleFunc("GET /sources/import", s.handleSourceImportDialog)
	mux.HandleFunc("GET /sources/feed/{id}", s.handleSourceSelect)
	mux.HandleFunc("GET /sources/libfill", s.handleLibraryFill)
	mux.HandleFunc("GET /sources/library", s.handleLibrary)
	mux.HandleFunc("GET /sources/library/{group}", s.handleLibraryGroup)
	mux.HandleFunc("POST /sources/library/apply", s.handleLibraryApply)
	mux.HandleFunc("POST /sources/library/restore", s.handleLibraryRestore)
	mux.HandleFunc("POST /sources/library/hide", s.handleLibraryHide)
	mux.HandleFunc("POST /sources/library/unhide", s.handleLibraryUnhide)
	mux.HandleFunc("POST /sources/library/refresh", s.handleLibraryRefresh)
	mux.HandleFunc("POST /sources", s.handleSourceAdd)
	mux.HandleFunc("POST /sources/bulk", s.handleSourcesBulk)
	mux.HandleFunc("POST /sources/discover", s.handleSourceDiscover)
	mux.HandleFunc("POST /sources/preview", s.handleSourcePreview)
	mux.HandleFunc("POST /sources/undo/{token}", s.handleSourcesUndo)
	mux.HandleFunc("POST /sources/import", s.handleSourceImport)
	mux.HandleFunc("POST /sources/import/preview", s.handleSourceImportPreview)
	mux.HandleFunc("POST /sources/import/apply", s.handleSourceImportApply)
	mux.HandleFunc("POST /sources/defaults", s.handleSourceSaveDefaults)
	mux.HandleFunc("POST /sources/feed/{id}", s.handleSourceSave)
	mux.HandleFunc("POST /sources/feed/{id}/enabled", s.handleSourceEnabled)
	mux.HandleFunc("POST /sources/feed/{id}/restore", s.handleSourceRestore)
	mux.HandleFunc("DELETE /sources/feed/{id}", s.handleSourceDelete)
	mux.HandleFunc("GET /ingestion", s.handleIngestion)
	mux.HandleFunc("GET /ingestion/live", s.handleIngestionLive)
	mux.HandleFunc("GET /ingestion/runs/{id}", s.handleIngestionRun)
	mux.HandleFunc("GET /ingestion/runs/{id}/log", s.handleIngestionRunLog)
	mux.HandleFunc("GET /ingest", s.handleIngest)
	mux.HandleFunc("GET /ingest/status", s.handleIngestStatus)
	mux.HandleFunc("GET /ingest/chrome", s.handleIngestChrome)
	mux.HandleFunc("GET /ingest/runs/{id}/log", s.handleIngestRunLog)
	mux.HandleFunc("POST /ingest/run", s.handleIngestRun)
	mux.HandleFunc("POST /ingest/cancel", s.handleIngestCancel)
	mux.HandleFunc("POST /welcome/{step}", s.handleWelcomeStep)
	mux.HandleFunc("GET /items/{id}/note", s.handleNotePanel)
	mux.HandleFunc("POST /items/{id}/note", s.handleNote)
	mux.HandleFunc("POST /items/{id}/seen", s.handleSeen)
	mux.HandleFunc("POST /items/{id}/hide", s.handleHide)
	mux.HandleFunc("POST /items/{id}/bookmark", s.handleBookmark)
	mux.HandleFunc("POST /items/{id}/rate", s.handleRate)
	mux.HandleFunc("POST /items/{id}/brief", s.handleBriefStart)
	mux.HandleFunc("POST /items/{id}/brief/refresh", s.handleBriefRefresh)
	mux.HandleFunc("GET /items/{id}/brief/status", s.handleBriefStatus)
	mux.HandleFunc("GET /items/matching", s.handleItemsMatching)
	mux.HandleFunc("POST /items/bulk", s.handleItemsBulk)
	mux.HandleFunc("POST /todos", s.handleAddTodo)
	mux.Handle("GET /icons/{feedID}", httplog.QuietHandler(http.HandlerFunc(s.handleIcon)))
	mux.Handle("GET /icons/library/{id}", httplog.QuietHandler(http.HandlerFunc(s.handleLibraryIcon)))
	mux.HandleFunc("POST /todos/{id}/toggle", s.handleToggleTodo)
	mux.HandleFunc("POST /todos/{id}/tags", s.handleSetTodoTags)
	mux.HandleFunc("DELETE /todos/{id}", s.handleDeleteTodo)
	mux.HandleFunc("POST /ideas", s.handleAddIdea)
	mux.HandleFunc("POST /ideas/reorder", s.handleReorderIdeas)
	mux.HandleFunc("POST /ideas/{id}", s.handleUpdateIdea)
	mux.HandleFunc("DELETE /ideas/{id}", s.handleDeleteIdea)

	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		// staticFS is embedded with a known "static" dir — can't happen.
		panic(err)
	}
	// Assets are quiet: one line per file on every cold load, none of it signal.
	mux.Handle("GET /static/", httplog.QuietHandler(
		http.StripPrefix("/static/", cacheable(static, s.staticControl(), http.FileServer(http.FS(static))))))
	return mux
}

// staticMaxAge is how long a browser may reuse an asset without asking. Short,
// because a rebuild changes the assets and nothing in their URLs says which
// build they came from: this is the window in which a reload can still show the
// previous CSS. The ETag below closes it — past this the browser asks, and gets
// a 304 costing headers rather than the file.
const staticMaxAge = "public, max-age=300"

// staticDev drops that window to nothing while assets are being edited: the
// browser revalidates every time, so a rebuilt stylesheet shows on the next
// reload instead of up to staticMaxAge later. It still costs only headers,
// since the ETag answers most of these with a 304. "no-cache" is revalidate
// before use, not "do not store".
const staticDev = "no-cache"

// cacheable stamps each embedded asset with a content ETag so a browser can
// revalidate instead of re-downloading.
//
// It exists because embed.FS reports a zero modification time for every file.
// http.FileServer turns that into no Last-Modified header at all, which leaves
// a conditional request nothing to ask about — so every reload re-fetched all
// of the fonts, the stylesheet and the scripts in full.
//
// The tag is set before the FileServer runs on purpose: net/http checks
// If-None-Match against whatever is already on the header, so setting it here
// is enough for the 304 to be handled for us, ranges and all.
func cacheable(files fs.FS, control string, next http.Handler) http.Handler {
	tags := contentTags(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tag, ok := tags[strings.TrimPrefix(r.URL.Path, "/")]; ok {
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", control)
		}
		next.ServeHTTP(w, r)
	})
}

// staticControl is the Cache-Control the embedded assets carry.
func (s *Web) staticControl() string {
	if s.dev {
		return staticDev
	}
	return staticMaxAge
}

// SetDev turns on the asset handling that suits editing them: assets are served
// no-cache, so a rebuild shows on the next reload rather than after the normal
// cache window.
func (s *Web) SetDev(on bool) { s.dev = on }

// SetFeedClient sets the client the Add form's find and preview fetch through;
// call it before serving. Without one a default guarded client is built on first use.
func (s *Web) SetFeedClient(c *http.Client) { s.feedClient = c }

// feedHTTP returns the feed client, building the default once when none was set.
func (s *Web) feedHTTP() *http.Client {
	s.feedClientOnce.Do(func() {
		if s.feedClient == nil {
			s.feedClient = feeds.NewClient("")
		}
	})
	return s.feedClient
}

// SetLibrary sets the loader the Library page reads. Without one the library
// reports not loaded and nothing is fetched.
func (s *Web) SetLibrary(l *library.Loader) {
	if l != nil {
		s.library = l
	}
}

// SetManagedBy names the --config file, so the settings page can say that edits
// made there are kept until the file changes.
func (s *Web) SetManagedBy(path string) { s.managedBy = path }

// contentTags hashes every embedded asset once, at startup. The whole tree is
// under a megabyte, and doing it here means no hashing on the request path and
// no cache to invalidate — the files cannot change while the process runs.
func contentTags(files fs.FS) map[string]string {
	tags := make(map[string]string)
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		// Quoted and unprefixed: a strong validator, which is what allows the
		// byte-range requests a font or an image may make.
		tags[path] = `"` + hex.EncodeToString(sum[:16]) + `"`
		return nil
	})
	if err != nil {
		// Embedded and read-only, so this cannot fail in a built binary. Losing
		// the tags costs caching, not correctness.
		log.Warn().Err(err).Msg("hashing static assets for cache validators")
	}
	return tags
}

// pageData is the top-level template model passed to layout.html.
type pageData struct {
	Title              string
	Active             string
	Chrome             chromeData // shared topbar/rail state (ingest chip + rail action)
	PromptUser         string     // shell-prompt user in the pane title bar
	Stats              statsData
	Sources            []pickChip // every source in the store, with the picked ones flagged
	SourcesPick        pickState  // what the source button reads while closed
	FilterPublished    string
	FilterPublishedTxt string // the window named for the filter's closed button
	FilterCustom       bool
	FilterFrom         string
	FilterTo           string
	FilterSort         string
	FilterShowUnread   bool
	FilterShowSeen     bool
	FilterShowHidden   bool
	FilterShowBookmark bool
	FilterSearch       string // the search control's text, echoed back into its field and button
	// The score band's two ends, as the slider's thumbs stand. Both are always
	// rendered (a range input always has a value); scoreFloor-scoreCeil is the
	// filter off, which is what ScorePick.On reports.
	ScoreMin  int
	ScoreMax  int
	ScorePick pickState
	Tags      []pickChip // every tag in the store, with the picked ones flagged
	// Tags and View name themselves on the button rather than wearing their
	// value, so their pickState is what the tooltip lists and what decides
	// whether they count towards Narrowed — not a label.
	TagsPick pickState
	ViewPick pickState
	SortPick pickState // what the sort button reads while closed
	// Narrowed is whether anything in the bar is filtering, which is the whole
	// question the "clear" button answers — so it decides whether one renders.
	Narrowed bool
	// Args is the same narrowing as the arguments of the line the pane's title
	// bar reads, each carrying the URL that drops it. Built from the fields
	// above, so the bar and the zero-state can't say different things.
	Args []cmdArg
	// Matching is how many items the status-scoped filter matches, which can
	// exceed the rows shown. Zero when no status chip is on.
	Matching          int
	Page, Pages, Size int
	From, To          int
	NextSize          int
	SizeKept          bool // Size is not the default, so the filter form carries it
	FirstURL          string
	PrevURL           string
	NextURL           string
	SizeURL           string
	Rows              []rowData
	Groups            []feedGroup
	Grouped           bool
	// GroupedParam is the explicit grouped=0|1 the request carried, so the
	// filter form can send it back; empty when the setting decides.
	GroupedParam string
	Empty        emptyData // the zero-state, filled only when Rows is empty
}

// pickChip is one option in a multi-select filter menu.
type pickChip struct {
	Value string
	On    bool
}

// pickState is what a filter's closed button wears: the selection's first
// value, a "+N" for the rest, the full list as a tooltip, and whether the
// filter is narrowing anything (which lights the amber dot). Every control in
// the bar carries one, so they all read the same way shut.
type pickState struct {
	Label string
	More  string
	Title string
	On    bool
}

// emptyData drives the zero-state the pane renders when no rows come back. Kind
// separates the three reasons a feed can be empty, because they want different
// words and a different next action: nothing ingested yet (never), a run that
// brought nothing home (dry), or a view that filters everything out (filtered).
type emptyData struct {
	Kind string // never | dry | filtered
	Cmd  string // the faux shell line that came back with nothing
}

const (
	emptyNever    = "never"
	emptyDry      = "dry"
	emptyFiltered = "filtered"
)

type statsData struct {
	Available     int
	HighSignal    int // count of shown items in the high tier (the "read these" set)
	HighThreshold int // the tier bound, for the tile label and the JS recalc
	AvgScore      float64
	SourcesActive int
}

// rowData is the per-item view model consumed by partials/row.html.
type rowData struct {
	ID         string // item id; scopes the per-row why/note radio group and field ids
	URLID      string // path-escaped ID, for the row's request URLs
	Time       string
	Title      string
	Link       string
	Score      int    // 0-10; drives the gauge bar width (--score)
	Scored     bool   // whether the item has any score; gates data-score for the live avg recalc
	Tier       string // high | mid | low — gauge colour class
	GaugeBar   string // bar glyphs (visually hidden; kept for the markup)
	Source     string
	Date       string
	Reason     string        // raw markdown source
	ReasonHTML template.HTML // Reason rendered to sanitised HTML for display
	// LLM-specific attribution for the "why" footnote, kept separate from Score
	// (which is the effective score — user's rating wins over the model's).
	HasLLMScore      bool
	LLMScore         int
	ScoreModel       string
	ScoreProfile     string
	ScoreProfileHash string
	ScoreFeedback    string
	Demo             bool // the built-in demo item
	// The user's own rating. It lights a thumb; when adaptive feedback is
	// active, explicit ratings may also inform future scores. Either one
	// re-posted clears it.
	RatedUp   bool
	RatedDown bool
	HasNote   bool
	Note      string        // raw markdown source (also the textarea value)
	NoteHTML  template.HTML // Note rendered to sanitised HTML for the view
	// Triage state, derived from the item's Status: Seen == read, Hidden ==
	// skipped. Read-only here; the seen/hide mutation routes are a follow-up.
	Seen   bool
	Hidden bool
	// Bookmarked is the "keep for later" flag — orthogonal to triage status,
	// toggled via the bookmark route, and the basis for the future library page.
	Bookmarked bool
	// TagsAttr is the source feed's tags as recorded, comma-joined — the row's
	// data-tags, which the client-side tag filter matches against.
	TagsAttr string
	// Brief is the on-demand Decision Brief state rendered in the dive panel.
	Brief briefView
}

// feedQuery is one parsed /feed query: the store filter the rows are drawn
// with, and the page fields the filter bar reads back.
type feedQuery struct {
	// filter holds the status chips that are on in Statuses, with SortBy and
	// Limit set. Empty Statuses means every chip is cleared, which matches
	// nothing.
	filter store.ListFilter
	// pool is filter without its statuses or limit: the status-agnostic set
	// the "available" stat counts.
	pool store.ListFilter

	published string // the window, with "custom" and the date fields reduced to custom
	custom    bool   // the custom fold is open or a date is set
	from, to  string
	sort      string
	search    string

	// page is unclamped until the match count is known.
	page, size int

	scoreLo, scoreHi int
	scoreOn          bool

	pickedSources []string
	pickedTags    []string

	showUnread, showSeen, showHidden bool
	onlyBookmark                     bool
}

// parseFeedQuery reads the /feed filter parameters. It is the one place the
// window is resolved, so the page and the matching-ids route agree on what a
// query selects.
func parseFeedQuery(q url.Values) feedQuery {
	published := q.Get("published")
	from, to := q.Get("from"), q.Get("to")
	sort := q.Get("sort")
	if sort == "" {
		sort = store.SortByLatest
	}
	after, before, custom := windowFor(published, from, to)
	// "custom" is the fold that unfolds the two date fields, not a window of its
	// own: with a date it is the range, with neither it narrows nothing. Either
	// way the word is not a window the rest of the page can read.
	if custom || published == "custom" {
		published = ""
	}

	// The search control's text, matched against title, source and tags.
	// Trimmed (a trailing space would hide every row) and capped, so a stray
	// paste doesn't end up as the URL.
	search := strings.TrimSpace(q.Get("search"))
	if runes := []rune(search); len(runes) > maxSearchLen {
		search = string(runes[:maxSearchLen])
	}

	// The score band, both ends included. Only a narrowed band reaches the store:
	// the full range means the filter is off, and passing it as bounds would
	// drop every unscored item from an unfiltered feed.
	scoreLo, scoreHi, scoreOn := scoreRange(q)

	size := pageSize(q.Get("size"))

	// Source and tag chips: multi-select, OR within each set, AND across them.
	// Repeated params rather than one comma-joined value, so a feed name with a
	// comma in it stays one name.
	pickedSources := cleanPicks(q["source"])
	pickedTags := cleanPicks(q["tag"])

	// Status visibility is unit-based multiselect: the Unread/Seen/Hidden chips
	// each toggle one status independently (rather than unread-always + "show
	// also" extras). "view" is a hidden marker the filter form always submits,
	// so an unchecked Unread box reads as "hide unread" instead of being
	// indistinguishable from a bare GET /, which defaults to unread-only.
	submitted := q.Get("view") == "1"
	showUnread := q.Get("unread") == "1"
	showSeen := q.Get("seen") == "1"
	showHidden := q.Get("hidden") == "1"
	if !submitted {
		showUnread = true // default landing view: unread only
	}
	// Bookmarked is an orthogonal AND-filter, independent of the status set. The
	// chip auto-selects all three statuses client-side so the whole library
	// shows on entry; the user then narrows by unchecking a status.
	onlyBookmark := q.Get("bookmarked") == "1"

	var statuses []string
	if showUnread {
		statuses = append(statuses, store.StatusUnread)
	}
	if showSeen {
		statuses = append(statuses, store.StatusRead)
	}
	if showHidden {
		statuses = append(statuses, store.StatusSkipped)
	}

	filter := store.ListFilter{
		Statuses:   statuses,
		Sources:    pickedSources,
		Tags:       pickedTags,
		After:      after,
		Before:     before,
		Bookmarked: onlyBookmark,
		Search:     search,
		MinScore:   scoreBound(scoreLo, scoreOn),
		MaxScore:   scoreBound(scoreHi, scoreOn),
		SortBy:     sort,
		Limit:      size,
	}
	pool := filter
	pool.Statuses = nil
	pool.Limit = 0

	return feedQuery{
		filter:        filter,
		pool:          pool,
		published:     published,
		custom:        custom,
		from:          from,
		to:            to,
		sort:          sort,
		search:        search,
		page:          pageNumber(q.Get("page")),
		size:          size,
		scoreLo:       scoreLo,
		scoreHi:       scoreHi,
		scoreOn:       scoreOn,
		pickedSources: pickedSources,
		pickedTags:    pickedTags,
		showUnread:    showUnread,
		showSeen:      showSeen,
		showHidden:    showHidden,
		onlyBookmark:  onlyBookmark,
	}
}

// maxSpeculativePage bounds the speculative row read; it also keeps the offset
// from overflowing.
const maxSpeculativePage = 10000

// feedPageRetries bounds the re-reads after a write lands between the tally and
// the page read.
const feedPageRetries = 2

// feedPage reads the page, and re-reads it when the tally promises rows that the
// page read did not return.
func (s *Web) feedPage(
	ctx context.Context,
	fq feedQuery,
) (rows []store.ItemRow, tally store.Tally, page int, err error) {
	rows, tally, page, err = s.readFeedPage(ctx, fq, true)
	for i := 0; i < feedPageRetries && err == nil && tally.Count > 0 && len(rows) == 0; i++ {
		rows, tally, page, err = s.readFeedPage(ctx, fq, false)
	}
	return rows, tally, page, err
}

// readFeedPage reads the asked page's rows beside the tally, and again only when
// the page is past the end. With speculate unset the rows follow the tally, so
// the page is clamped to the count just read.
func (s *Web) readFeedPage(
	ctx context.Context,
	fq feedQuery,
	speculate bool,
) (rows []store.ItemRow, tally store.Tally, page int, err error) {
	if len(fq.filter.Statuses) == 0 {
		return nil, store.Tally{}, 1, nil
	}
	g := newFanout(ctx)
	var asked []store.ItemRow
	g.do(func(ctx context.Context) (err error) {
		tally, err = s.db.Tally(ctx, fq.filter, highSignalScore)
		return err
	})
	speculate = speculate && fq.page <= maxSpeculativePage
	if speculate {
		g.do(func(ctx context.Context) (err error) {
			f := fq.filter
			f.Offset = (fq.page - 1) * fq.size
			asked, err = s.db.List(ctx, f)
			return err
		})
	}
	if err = g.wait(); err != nil {
		return nil, store.Tally{}, 0, err
	}
	page = min(fq.page, pageCount(tally.Count, fq.size))
	if tally.Count == 0 {
		return nil, tally, page, nil
	}
	if speculate && page == fq.page {
		return asked, tally, page, nil
	}
	f := fq.filter
	f.Offset = (page - 1) * fq.size
	if rows, err = s.db.List(ctx, f); err != nil {
		return nil, store.Tally{}, 0, err
	}
	return rows, tally, page, nil
}

type feedChips struct {
	counts    []store.SourceCount
	tags      []string
	available int // items the filter selects before status
}

func (s *Web) feedChipsFor(ctx context.Context, pool store.ListFilter) (feedChips, error) {
	var c feedChips
	ver := s.feedVersion(ctx)
	g := newFanout(ctx)
	g.do(func(ctx context.Context) (err error) {
		c.counts, err = s.sourceCounts(ctx, ver)
		return err
	})
	g.do(func(ctx context.Context) (err error) {
		c.tags, err = s.tagOptions(ctx, ver)
		return err
	})
	g.do(func(ctx context.Context) error {
		if n, err := s.poolCount(ctx, ver, pool); err == nil {
			c.available = n
		}
		return nil
	})
	return c, g.wait()
}

func (s *Web) handleFeed(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fq := parseFeedQuery(q)

	// Independent reads run together. Chips come from the store, not the rows, so
	// picking one never hides the way back. feedPage skips the query on an empty
	// Statuses set, which List reads as "all".
	var (
		rows   []store.ItemRow
		tally  store.Tally
		page   int
		chips  feedChips
		cfg    config.Config
		cfgErr error
		chrome chromeData
	)
	g := newFanout(r.Context())
	g.do(func(ctx context.Context) (err error) {
		rows, tally, page, err = s.feedPage(ctx, fq)
		return err
	})
	g.do(func(ctx context.Context) (err error) {
		chips, err = s.feedChipsFor(ctx, fq.pool)
		return err
	})
	g.do(func(ctx context.Context) error {
		cfg, _, cfgErr = s.src.Active(ctx)
		return nil
	})
	g.do(func(ctx context.Context) error {
		chrome = s.chrome(ctx)
		return nil
	})
	if err := g.wait(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	matching := tally.Count
	counts, tagOptions := chips.counts, chips.tags

	items := toRows(rows)
	ids := rowIDs(items)
	grouped := groupedFrom(cfg, cfgErr, q.Get("grouped"))
	var (
		clusters []store.StoryCluster
		cerr     error
	)
	g = newFanout(r.Context())
	g.do(func(ctx context.Context) error {
		s.applyBriefs(ctx, items, ids)
		return nil
	})
	if grouped {
		g.do(func(ctx context.Context) error {
			clusters, cerr = s.db.StoryClustersForItems(ctx, ids)
			return nil
		})
	}
	_ = g.wait()
	groups := []feedGroup(nil)
	if grouped {
		if cerr != nil {
			log.Warn().Err(cerr).Msg("loading story clusters for the feed")
			grouped = false
		} else {
			if len(clusters) == 0 && len(items) > 1 {
				clusters = exactStoryClusters(items)
			}
			groups = toFeedGroups(items, clusters)
		}
	}
	data := pageData{
		Title:      "The Rabbit Hole",
		Active:     "feed",
		Chrome:     chrome,
		PromptUser: promptUserFrom(cfg, cfgErr),
		// Every narrowing filter belongs in the pool count: "available" is
		// how many items the bar's selection matches.
		Stats:              stats(tally, len(counts), chips.available),
		Matching:           matching,
		Sources:            pickChips(sourceNames(counts), fq.pickedSources),
		SourcesPick:        worn(fq.pickedSources, "All"),
		FilterPublished:    fq.published,
		FilterPublishedTxt: publishedLabel(fq.published, fq.custom),
		FilterCustom:       fq.custom,
		FilterFrom:         fq.from,
		FilterTo:           fq.to,
		FilterSort:         fq.sort,
		FilterShowUnread:   fq.showUnread,
		FilterShowSeen:     fq.showSeen,
		FilterShowHidden:   fq.showHidden,
		FilterShowBookmark: fq.onlyBookmark,
		FilterSearch:       fq.search,
		ScoreMin:           fq.scoreLo,
		ScoreMax:           fq.scoreHi,
		ScorePick:          wornScore(fq.scoreLo, fq.scoreHi, fq.scoreOn),
		Tags:               pickChips(tagOptions, fq.pickedTags),
		TagsPick:           worn(fq.pickedTags, "All"),
		Rows:               items,
		Groups:             groups,
		Grouped:            grouped,
		GroupedParam:       groupedParam(q.Get("grouped")),
	}
	data.ViewPick = wornView(fq.showUnread, fq.showSeen, fq.showHidden, fq.onlyBookmark)
	// Sort always has exactly one value, so it wears it plainly, spelled the way
	// its own chips spell it; latest is the default and so isn't a narrowing.
	data.SortPick = pickState{Label: sortLabel(fq.sort), On: fq.sort != store.SortByLatest}
	data.Narrowed = data.SourcesPick.On || data.TagsPick.On || data.ViewPick.On ||
		fq.published != "" || fq.custom || fq.search != "" || fq.scoreOn || fq.sort != store.SortByLatest
	data.Args = data.args(q)
	data.Page, data.Size = page, fq.size
	data.Pages = pageCount(matching, fq.size)
	data.NextSize = nextPageSize(fq.size)
	data.SizeKept = fq.size != defaultPageSize
	data.SizeURL = sizeURL(q, data.NextSize)
	if len(items) > 0 {
		data.From = (page-1)*fq.size + 1
		data.To = data.From + len(items) - 1
	}
	if page > 1 {
		data.FirstURL, data.PrevURL = pageURL(q, 1), pageURL(q, page-1)
	}
	if page < data.Pages {
		data.NextURL = pageURL(q, page+1)
	}
	if len(items) == 0 {
		data.Empty = s.emptyState(r.Context(), chrome.IngNever, data.cmd())
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := feedTmpl.ExecuteTemplate(w, "layout", data); err != nil {
		// Status is likely already written; log rather than double-write.
		log.Error().Err(err).Msg("render feed")
	}
}

// emptyState explains an empty feed. The store-wide count runs on this path
// only, so a normal render is unchanged. Items in the store mean the active
// filters are what's hiding them; an empty store is either a feed nothing has
// ever been ingested into, or a run that came home with nothing. A failed count
// degrades to the filtered wording, which advises nothing.
func (s *Web) emptyState(ctx context.Context, neverIngested bool, cmd string) emptyData {
	e := emptyData{Kind: emptyFiltered, Cmd: cmd}
	n, err := s.db.Count(ctx, store.ListFilter{ExcludeDemo: true})
	if err != nil {
		log.Warn().Err(err).Msg("counting items for the feed zero-state")
		return e
	}
	if n == 0 {
		e.Kind = emptyDry
		if neverIngested {
			e.Kind = emptyNever
		}
	}
	return e
}

// feedCmd is the command the readout and the zero-state both quote. The
// filters are its arguments, so one line answers "what is this page showing"
// in the vocabulary the CLI already uses. Bare: the prompt beside it already
// says which hole this is, and the line reads as typed rather than as a
// program being named twice.
const feedCmd = "feed"

// cmdArg is one active filter as an argument of that line: the flag, the value
// it carries (empty for a boolean like --unread), and the feed URL with this
// one filter dropped. Drop is empty for an argument that can't be undone on its
// own — a note like "--status none", or any argument built without a query.
type cmdArg struct {
	Flag  string
	Value string
	Quote bool // values that carry spaces: feed names and the search text
	Drop  string
}

// text is the argument as the shell line spells it.
func (a cmdArg) text() string {
	switch {
	case a.Value == "":
		return a.Flag
	case a.Quote:
		return a.Flag + " " + strconv.Quote(a.Value)
	}
	return a.Flag + " " + a.Value
}

// args is the active filters as the readout's arguments, in the order the line
// spells them. q is the request's query, which each argument needs to write the
// URL that drops it; a nil q builds the same list with no links, which is what
// cmd() renders for the zero-state.
func (d pageData) args(q url.Values) []cmdArg {
	var out []cmdArg
	// Unread-only is where a bare feed lands, so the line doesn't spell it out:
	// an argument that is on every page says nothing about this one. The moment
	// another status or the bookmark filter is on, which statuses are showing is
	// a real question, and --unread comes back to answer it.
	landing := d.FilterShowUnread && !d.FilterShowSeen && !d.FilterShowHidden && !d.FilterShowBookmark
	// A status is a way out only while another status survives it: dropping the
	// last one leaves a view holding nothing, which the View menu can still do on
	// purpose but the line should not offer by accident. Bookmarked is orthogonal
	// and always drops.
	onlyStatus := statusCount(d.FilterShowUnread, d.FilterShowSeen, d.FilterShowHidden) == 1
	for _, f := range []struct {
		on     bool
		flag   string
		key    string
		status bool
	}{
		{d.FilterShowUnread && !landing, "--unread", "unread", true},
		{d.FilterShowSeen, "--seen", "seen", true},
		{d.FilterShowHidden, "--hidden", "hidden", true},
		{d.FilterShowBookmark, "--bookmarked", "bookmarked", false},
	} {
		if !f.on {
			continue
		}
		arg := cmdArg{Flag: f.flag}
		if !f.status || !onlyStatus {
			arg.Drop = dropArg(q, f.key, "")
		}
		out = append(out, arg)
	}
	// Every status chip cleared is itself the reason the page is empty — say so
	// rather than rendering a bare command that looks like it should have worked.
	// A note, not a filter: there is nothing to drop.
	if !d.FilterShowUnread && !d.FilterShowSeen && !d.FilterShowHidden {
		out = append(out, cmdArg{Flag: "--status", Value: "none"})
	}
	switch {
	case d.FilterCustom:
		if d.FilterFrom != "" {
			out = append(out, cmdArg{Flag: "--from", Value: d.FilterFrom, Drop: dropArg(q, "from", "")})
		}
		if d.FilterTo != "" {
			out = append(out, cmdArg{Flag: "--to", Value: d.FilterTo, Drop: dropArg(q, "to", "")})
		}
	case d.FilterPublished != "":
		// The window and the two custom dates are one control, so dropping it
		// takes the fields it unfolds with it.
		out = append(out, cmdArg{
			Flag: "--published", Value: d.FilterPublished,
			Drop: dropArg(q, "published", "", "from", "to"),
		})
	}
	// Repeated flags for the multi-selects, the way the query string repeats
	// them, so each pick is its own argument and drops on its own. Quoted, since
	// feed names and the search text carry spaces.
	for _, chip := range d.Sources {
		if chip.On {
			out = append(out, cmdArg{
				Flag: "--source", Value: chip.Value, Quote: true,
				Drop: dropArg(q, "source", chip.Value),
			})
		}
	}
	for _, chip := range d.Tags {
		if chip.On {
			out = append(out, cmdArg{
				Flag: "--tag", Value: chip.Value, Quote: true,
				Drop: dropArg(q, "tag", chip.Value),
			})
		}
	}
	if d.FilterSearch != "" {
		out = append(out, cmdArg{
			Flag: "--search", Value: d.FilterSearch, Quote: true,
			Drop: dropArg(q, "search", ""),
		})
	}
	// The band, spelled the way the closed button spells it, and only while it
	// is narrowing something. The full range is the filter being off, and its two
	// ends are one control: dropping it puts both thumbs back.
	if d.ScorePick.On {
		out = append(out, cmdArg{
			Flag: "--score", Value: d.ScorePick.Label,
			Drop: dropArg(q, "smin", "", "smax"),
		})
	}
	// Sort is an ordering rather than a narrowing, but it is still something the
	// bar is doing that the page cannot show on its own — latest is the default
	// and so says nothing.
	if d.SortPick.On {
		out = append(out, cmdArg{
			Flag: "--sort", Value: d.FilterSort,
			Drop: dropArg(q, "sort", ""),
		})
	}
	return out
}

// statusCount is how many of the three statuses are on.
func statusCount(on ...bool) int {
	n := 0
	for _, s := range on {
		if s {
			n++
		}
	}
	return n
}

// dropArg is the feed URL with one filter taken out: the query minus one value
// of a repeated key (or the whole key when value is empty), minus the companion
// keys a filter is spelled with. Without a query there is nothing to link to,
// which is what leaves an argument unremovable.
func dropArg(q url.Values, key, value string, also ...string) string {
	if q == nil {
		return ""
	}
	left := url.Values{}
	for k, vs := range q {
		for _, v := range vs {
			if k == key && (value == "" || v == value) {
				continue
			}
			left.Add(k, v)
		}
	}
	for _, k := range also {
		left.Del(k)
	}
	left.Del("page")
	if len(left) == 0 {
		return "/feed"
	}
	return "/feed?" + left.Encode()
}

// cmd renders the active filters as a shell line in the filter bar's own
// vocabulary. The pane's title bar reads it as the command this view is, and
// the zero-state as the command that came back with nothing, so an empty page
// says which view is empty.
func (d pageData) cmd() string {
	cmd := feedCmd
	for _, a := range d.args(nil) {
		cmd += " " + a.text()
	}
	return cmd
}

// httpStoreError maps a store error to an HTTP response: a missing item is a
// 404, anything else a 500.
func httpStoreError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrItemNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// editFormLimit bounds the saves where an empty value clears what is stored, so
// an oversized one must be refused, not read as empty.
const editFormLimit = 1 << 20

// handleNote persists a user note for one item, then renders that item's row
// fragment back so htmx can swap it in place. The fragment comes back in view
// mode showing the just-saved note, so a later click on the note tab pulls the
// user's own text from the store rather than the placeholder.
func (s *Web) handleNote(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !parseBoundedForm(w, r, editFormLimit) {
		return
	}
	note := r.FormValue("note")

	if err := s.db.UpdateUserStateByID(r.Context(), id, store.UserPatch{UserNote: &note}); err != nil {
		httpStoreError(w, err)
		return
	}

	row, err := s.db.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := feedTmpl.ExecuteTemplate(w, "row", s.toRow(r.Context(), row)); err != nil {
		// Status is likely already written; log rather than double-write.
		log.Error().Err(err).Msg("render note row")
	}
}

// handleSeen toggles an item between read (seen) and unread; handleHide toggles
// between skipped (hidden) and unread. Both re-render the row fragment so htmx
// can swap the new state in place.
func (s *Web) handleSeen(w http.ResponseWriter, r *http.Request) {
	s.toggleStatus(w, r, store.StatusRead)
}

func (s *Web) handleHide(w http.ResponseWriter, r *http.Request) {
	s.toggleStatus(w, r, store.StatusSkipped)
}

// toggleStatus flips the item's status: if it already equals target, it returns
// to unread (so the same control un-toggles); otherwise it's set to target.
// seen and hide are mutually exclusive states off the unread baseline — setting
// one clears the other. The re-rendered row shows the new state.
func (s *Web) toggleStatus(w http.ResponseWriter, r *http.Request, target string) {
	id := r.PathValue("id")

	cur, err := s.db.GetByID(r.Context(), id)
	if err != nil {
		httpStoreError(w, err)
		return
	}

	next := target
	if cur.Status == target {
		next = store.StatusUnread
	}
	if err := s.db.UpdateUserStateByID(r.Context(), id, store.UserPatch{Status: &next}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Only status changed, so render the in-memory row rather than re-fetching.
	cur.Status = next
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := feedTmpl.ExecuteTemplate(w, "row", s.toRow(r.Context(), cur)); err != nil {
		// Status is likely already written; log rather than double-write.
		log.Error().Err(err).Msg("render toggle row")
	}
}

// handleBookmark toggles an item's "keep for later" flag, then re-renders the
// row fragment so htmx can swap the new state (the gold corner fold) in place.
// Bookmarking is orthogonal to triage status, so unlike toggleStatus it leaves
// read/skip alone — it only flips bookmarked.
func (s *Web) handleBookmark(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	cur, err := s.db.GetByID(r.Context(), id)
	if err != nil {
		httpStoreError(w, err)
		return
	}

	next := !cur.Bookmarked
	if err := s.db.UpdateUserStateByID(r.Context(), id, store.UserPatch{Bookmarked: &next}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Only the bookmark flag changed, so render the in-memory row.
	cur.Bookmarked = next
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := feedTmpl.ExecuteTemplate(w, "row", s.toRow(r.Context(), cur)); err != nil {
		// Status is likely already written; log rather than double-write.
		log.Error().Err(err).Msg("render bookmark row")
	}
}

// handleRate records the user's own score for an item, which outranks the
// model's wherever a score is read. Re-posting the score an item already
// carries clears it, so the same thumb un-rates. The score is validated here
// rather than left to the store, whose range error carries no kind and would
// come back a 500.
func (s *Web) handleRate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	n, err := strconv.Atoi(r.FormValue("score"))
	if err != nil || n < rateDown || n > rateUp {
		http.Error(w, "bad score", http.StatusBadRequest)
		return
	}

	cur, err := s.db.GetByID(r.Context(), id)
	if err != nil {
		httpStoreError(w, err)
		return
	}

	patch := store.UserPatch{UserScore: &n}
	next := &n
	if cur.UserScore != nil && *cur.UserScore == n {
		patch, next = store.UserPatch{ClearUserScore: true}, nil
	}
	if err := s.db.UpdateUserStateByID(r.Context(), id, patch); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Only the rating changed, so render the in-memory row.
	cur.UserScore = next
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := feedTmpl.ExecuteTemplate(w, "row", s.toRow(r.Context(), cur)); err != nil {
		// Status is likely already written; log rather than double-write.
		log.Error().Err(err).Msg("render rate row")
	}
}

// stats computes the dashboard tiles. HighSignal and AvgScore cover every
// match, not just the page shown. SourcesActive is
// the number of distinct sources in the store. Available is the total item
// count under the active source/date selection, regardless of triage status.
func stats(t store.Tally, sourcesActive, available int) statsData {
	st := statsData{
		SourcesActive: sourcesActive, HighThreshold: highSignalScore, HighSignal: t.High,
		Available: available,
	}
	if t.Scored > 0 {
		st.AvgScore = float64(t.ScoreSum) / float64(t.Scored)
	}
	return st
}

// maxPicks bounds how many values one multi-select filter accepts, so a
// hand-written URL can't turn a menu of chips into a thousand-term query.
const maxPicks = 50

// cleanPicks takes a repeated query param and returns the values worth
// filtering on: trimmed, blanks and duplicates dropped, capped.
func cleanPicks(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		if out = append(out, v); len(out) == maxPicks {
			break
		}
	}
	return out
}

// scoreRange reads the score slider's two ends off the query. Both are always
// present once the bar has been submitted (a range input always has a value),
// so the defaults here are for a bare /feed and for a hand-written URL.
//
// A value that doesn't parse leaves that end where it was, one out of range is
// pulled back to it, and a crossed pair is put back in order rather than
// rejected: the thumbs can be dragged past each other, and a band is the two
// numbers whichever way round they arrive. on reports whether the pair narrows
// anything, which is the only thing the rest of the page asks it.
func scoreRange(q url.Values) (lo, hi int, on bool) {
	lo, hi = scoreFloor, scoreCeil
	if n, err := strconv.Atoi(q.Get("smin")); err == nil {
		lo = clampScore(n)
	}
	if n, err := strconv.Atoi(q.Get("smax")); err == nil {
		hi = clampScore(n)
	}
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi, lo != scoreFloor || hi != scoreCeil
}

func clampScore(n int) int {
	return min(max(n, scoreFloor), scoreCeil)
}

// scoreBound is one end of the band as the store wants it: the value while the
// filter is narrowing, nil while it isn't. An unnarrowed feed passes no bounds
// at all, so it keeps the items the model hasn't scored yet.
func scoreBound(n int, on bool) *int {
	if !on {
		return nil
	}
	return &n
}

// wornScore builds the score button's closed state. It wears the band the way
// the menu reads it ("2-5", or a single number when the ends meet), and "All"
// when it spans the scale, the same word every other filter's unnarrowed button
// uses.
func wornScore(lo, hi int, on bool) pickState {
	st := pickState{Label: "All", On: on}
	switch {
	case !on:
	case lo == hi:
		st.Label = strconv.Itoa(lo)
		st.Title = "Only score " + st.Label
	default:
		st.Label = strconv.Itoa(lo) + "-" + strconv.Itoa(hi)
		st.Title = "Scores " + strconv.Itoa(lo) + " to " + strconv.Itoa(hi)
	}
	return st
}

func sourceNames(counts []store.SourceCount) []string {
	out := make([]string, len(counts))
	for i, c := range counts {
		out[i] = c.Source
	}
	return out
}

// pickChips pairs a filter's options with the current selection, so the
// template can render each chip checked or not without a lookup of its own.
func pickChips(options, picked []string) []pickChip {
	on := make(map[string]bool, len(picked))
	for _, p := range picked {
		on[p] = true
	}
	chips := make([]pickChip, len(options))
	for i, opt := range options {
		chips[i] = pickChip{Value: opt, On: on[opt]}
	}
	return chips
}

// worn builds a filter's closed-button state. The first pick is shown and the
// rest become a "+N" in its own element, so ellipsising a long name can never
// eat the count; the full list is the button's tooltip. empty is what the
// button reads when nothing is picked — "All", the same word the menu's
// unnarrowed chip uses.
func worn(picked []string, empty string) pickState {
	st := pickState{Label: empty, On: len(picked) > 0}
	if len(picked) == 0 {
		return st
	}
	st.Label = picked[0]
	if len(picked) > 1 {
		st.More = "+" + strconv.Itoa(len(picked)-1)
	}
	st.Title = strings.Join(picked, ", ")
	return st
}

// wornView is the View menu's version of worn: the statuses on show, with
// "saved" first when the bookmark filter is on. Unread-only is the landing
// view, so it wears its name without counting as narrowed.
func wornView(unread, seen, hidden, bookmarked bool) pickState {
	var picked []string
	if bookmarked {
		picked = append(picked, "saved")
	}
	for _, unit := range []struct {
		on   bool
		name string
	}{{unread, "unread"}, {seen, "seen"}, {hidden, "hidden"}} {
		if unit.on {
			picked = append(picked, unit.name)
		}
	}
	st := worn(picked, "none")
	// Anything other than unread-only is a narrowing; unread-only is where a
	// bare load lands, so it wears its name with the dot off.
	st.On = !unread || seen || hidden || bookmarked
	return st
}

// toRows builds the view models for a page of item rows.
func toRows(rows []store.ItemRow) []rowData {
	out := make([]rowData, len(rows))
	for i, row := range rows {
		out[i] = toRow(row)
	}
	return out
}

// applyBriefs writes only each row's Brief, so it can run beside a read of ids.
func (s *Web) applyBriefs(ctx context.Context, rows []rowData, ids []string) {
	snaps, err := s.briefs.StatusesByIDs(ctx, ids)
	if err != nil {
		logBriefStorageFailure(err, "brief_statuses", "", false)
	}
	applyBriefViews(rows, snaps, err)
}

// toRow builds one row's view model including its brief state, for the
// fragments mutation handlers swap back in place.
func (s *Web) toRow(ctx context.Context, row store.ItemRow) rowData {
	rd := toRow(row)
	snap, err := s.briefs.StatusByID(ctx, row.ID)
	if err != nil {
		logBriefStorageFailure(err, "brief_row", row.ID, false)
		rd.Brief = unavailableView(row.ID)
		return rd
	}
	rd.Brief = briefViewFor(row.ID, snap, true)
	return rd
}

// toRow builds the view model for a single item. Used both for the full page
// render and for the row fragment a mutation handler swaps back via htmx.
func toRow(row store.ItemRow) rowData {
	sc, scored := score(row)
	rd := rowData{
		ID:         row.ID,
		URLID:      url.PathEscape(row.ID),
		Time:       timeOf(row.PublishedAt),
		Title:      row.Title,
		Link:       row.Link,
		Score:      sc,
		Scored:     scored,
		Tier:       tierOf(sc),
		GaugeBar:   "",
		Source:     row.Source,
		Date:       dateOf(row.PublishedAt),
		Reason:     strOf(row.LLMScoreReason),
		Seen:       row.Status == store.StatusRead,
		Hidden:     row.Status == store.StatusSkipped,
		Bookmarked: row.Bookmarked,
		TagsAttr:   strings.Join(row.Tags, ","),
	}
	rd.ReasonHTML = renderMarkdown(rd.Reason)
	// The "why" footnote names the model that scored it alongside the score.
	if row.LLMScore != nil {
		rd.HasLLMScore = true
		rd.LLMScore = *row.LLMScore
		rd.ScoreModel = strOf(row.LLMScoreModel)
		rd.ScoreProfile = strOf(row.LLMProfileName)
		rd.ScoreProfileHash = shortHash(strOf(row.LLMProfileHash))
		rd.ScoreFeedback = feedbackProvenance(row)
	}
	rd.Demo = row.Link == store.DemoItemLink
	if row.UserScore != nil {
		rd.RatedUp = *row.UserScore == rateUp
		rd.RatedDown = *row.UserScore == rateDown
	}
	// A stored empty note reads the same as no note at all — both show the
	// "No note yet" placeholder and the "+ add" affordance.
	if row.UserNote != nil && *row.UserNote != "" {
		rd.HasNote = true
		rd.Note = *row.UserNote
		rd.NoteHTML = renderMarkdown(rd.Note)
	}
	return rd
}

// feedbackProvenance renders the adaptive context a score used, empty for a
// profile-only score. The same counts and hash are available over the API.
func feedbackProvenance(row store.ItemRow) string {
	hash := strOf(row.LLMFeedbackHash)
	if hash == "" {
		return ""
	}
	positive, negative := 0, 0
	if row.LLMFeedbackPositive != nil {
		positive = *row.LLMFeedbackPositive
	}
	if row.LLMFeedbackNegative != nil {
		negative = *row.LLMFeedbackNegative
	}
	return fmt.Sprintf("feedback %dP/%dN @%s", positive, negative, shortHash(hash))
}

func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// score returns the 0-10 score the page shows and whether the item was scored
// at all. A user rating is recorded but does not feed this: the gauge, the
// tiers and the stat tiles all read the model's verdict, so rating an item
// does not move it. The single seam to change if that stops being true.
func score(row store.ItemRow) (int, bool) {
	if row.LLMScore != nil {
		return *row.LLMScore, true
	}
	return 0, false
}

func tierOf(score int) string {
	switch {
	case score >= highSignalScore:
		return "high"
	case score >= midSignalScore:
		return "mid"
	default:
		return "low"
	}
}

// windowFor maps the published-window filter (today/7d/14d/30d or a custom
// from/to range) onto a published [after, before) bound. A custom range wins
// over the pills; an unset window leaves both sides open (all items).
// Both paths resolve in local time — a picked date means the user's calendar
// day, and the store converts to UTC on the way in.
func windowFor(published, from, to string) (after, before time.Time, custom bool) {
	if from != "" || to != "" {
		// A date we can't read is ignored, leaving that end of the range open.
		if from != "" {
			if t, err := time.ParseInLocation("2006-01-02", from, time.Local); err == nil {
				after = t
			} else {
				log.Warn().Str("from", from).Msg("ignoring invalid from date")
			}
		}
		if to != "" {
			if t, err := time.ParseInLocation("2006-01-02", to, time.Local); err == nil {
				before = t.AddDate(0, 0, 1) // make the end date inclusive
			} else {
				log.Warn().Str("to", to).Msg("ignoring invalid to date")
			}
		}
		return after, before, true
	}

	now := time.Now()
	switch published {
	case "today":
		after = startOfDay(now)
	case "7d":
		after = now.AddDate(0, 0, -7)
	case "14d":
		after = now.AddDate(0, 0, -14)
	case "30d":
		after = now.AddDate(0, 0, -30)
	}
	return after, before, false
}

// publishedLabel names the active window on the filter's closed button. No
// window is "All" — the unnarrowed default, the same word Source and Tags use.
func publishedLabel(published string, custom bool) string {
	switch {
	case custom:
		return "custom"
	case published == "":
		return "All"
	default:
		return published
	}
}

// sortLabel names the active sort on the filter's closed button, spelled the
// way the chips inside the menu spell it rather than the way the store does.
func sortLabel(sort string) string {
	switch sort {
	case store.SortByOldest:
		return "Oldest"
	case store.SortByScore:
		return "Score"
	default:
		return "Latest"
	}
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func timeOf(t *time.Time) string {
	if t == nil {
		return "--:--"
	}
	return t.Format("15:04")
}

func dateOf(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2 Jan")
}

func strOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

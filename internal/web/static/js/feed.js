// The feed page: the filter bar, the search preview, the pager, and the
// row-leaves-view animation.

// The filter bar has no submit button — every control submits on change, and
// each one carries data-filter naming what its change should do. Delegated on
// document so it keeps working on a re-rendered pane.
var rangeSubmit; // the score band's coalescing timer, see the bottom of this handler
// Said ahead of every filter submit: the page on screen is about to be replaced.
function announceRefilter(){ document.dispatchEvent(new CustomEvent('feed:refilter')); }
document.addEventListener('change', function(e){
  var el = e.target.closest && e.target.closest('[data-filter]');
  if (!el) return;
  var kind = el.getAttribute('data-filter');
  if (kind === 'window'){
    // A preset window replaces whatever custom range the form still holds.
    document.getElementById('filterFrom').value = '';
    document.getElementById('filterTo').value = '';
  } else if (kind === 'all'){
    // "All" is the absence of a selection rather than a value of its own, so it
    // clears its menu's chips and submits without them. Unchecking it directly
    // would mean what it already means, so it just puts itself back.
    if (!el.checked){ el.checked = true; return; }
    var panel = el.closest('.popmenu__panel');
    panel.querySelectorAll('input[type="checkbox"]').forEach(function(box){
      if (box !== el) box.checked = false;
    });
    // A range has no unchecked state to fall back to: "all" for the score band
    // is both thumbs back on the ends of the scale.
    panel.querySelectorAll('input[type="range"]').forEach(function(slider){
      slider.value = slider.dataset.score === 'lo' ? slider.min : slider.max;
    });
    if (window.scoreRange) window.scoreRange.paint();
  } else if (kind === 'bookmark' && el.checked){
    // Checking Bookmarked enters the saved-library view; auto-tick all three
    // status units first so the whole library shows on entry (a saved item may
    // be unread, seen, or hidden). The user narrows from there by unchecking a
    // status.
    ['unread','seen','hidden'].forEach(function(n){
      var b = el.form.querySelector('input[name="' + n + '"]');
      if (b) b.checked = true;
    });
  }
  // A range is the only control here whose value changes many times from one
  // gesture: every arrow keypress fires change, and so does every drag that
  // ends on a different notch. Coalesce those into one navigation. Everything
  // else submits on the spot, the way the bar has always worked.
  announceRefilter();
  if (el.type === 'range'){
    clearTimeout(rangeSubmit);
    var form = el.form;
    rangeSubmit = setTimeout(function(){ form.submit(); }, 400);
    return;
  }
  el.form.submit();
});

// The score band's two thumbs. They share one track, so this owns the pointer
// for both of them: it decides which thumb a press is reaching for, drags it,
// and keeps the pair in order. The form submit is the delegated handler above,
// on the change this fires when the press ends.
//
// The thumbs are not dragged natively. Two range inputs stacked over one track
// have to stop taking the pointer over their whole width or the upper one
// swallows every press meant for the lower one's thumb, and an input that has
// given up the pointer cannot be dragged. Driving them from here gets the
// other half back too: the track can be pressed anywhere, and the nearer thumb
// comes to meet the press, which is what a slider does.
//
// Global so the "All scores" chip can repaint after putting both thumbs back.
window.scoreRange = (function(){
  var THUMB = 7; // half a thumb's width, the inset the track is painted with

  function ends(){
    return {
      box: document.querySelector('[data-srange]'),
      lo: document.querySelector('[data-score="lo"]'),
      hi: document.querySelector('[data-score="hi"]'),
    };
  }

  // Paint the track from wherever the thumbs stand, and say the band in words
  // above it. Read off the DOM every time: the pane is re-rendered on every
  // filter change and swapped by htmx on a row mutation.
  function paint(){
    var el = ends();
    if (!el.box || !el.lo || !el.hi) return;
    var lo = +el.lo.value, hi = +el.hi.value;
    el.box.style.setProperty('--lo', lo);
    el.box.style.setProperty('--hi', hi);
    document.querySelectorAll('[data-score-out]').forEach(function(out){
      out.textContent = out.dataset.scoreOut === 'lo' ? lo : hi;
    });
    // Two thumbs on the same notch are one thumb to look at. Lifting the low
    // one above the high one keeps which is which stable while they overlap.
    el.lo.classList.toggle('srange__in--over', lo >= hi);
  }

  // Where along the scale a press landed. The track is inset by half a thumb at
  // each end so its 0% is the thumb's centre at 0, and this has to measure the
  // same span or a press at either end would ask for a score off the scale.
  function valueAt(box, x){
    var rect = box.getBoundingClientRect();
    var span = rect.width - THUMB * 2;
    if (span <= 0) return 0;
    var at = Math.round((x - rect.left - THUMB) / span * 10);
    return Math.min(10, Math.max(0, at));
  }

  // Which thumb a press at this score is reaching for: the one outside it if
  // the press is beyond the band, otherwise the nearer of the two. A tie inside
  // the band goes to the low thumb, so a press in the middle of a wide band
  // always does the same thing.
  function nearest(el, at){
    var lo = +el.lo.value, hi = +el.hi.value;
    if (at < lo) return el.lo;
    if (at > hi) return el.hi;
    return at - lo <= hi - at ? el.lo : el.hi;
  }

  // The thumbs push rather than stop: dragging the low one past the high one
  // carries it along. Clamping instead would strand both of them against an end
  // of the scale, with the covered thumb unreachable.
  function move(el, thumb, at){
    thumb.value = at;
    if (thumb === el.lo && +el.hi.value < at) el.hi.value = at;
    if (thumb === el.hi && +el.lo.value > at) el.lo.value = at;
    paint();
  }

  var dragging = null;

  document.addEventListener('pointerdown', function(e){
    var box = e.target.closest && e.target.closest('[data-srange]');
    if (!box || e.button !== 0) return;
    var el = ends();
    if (!el.lo || !el.hi) return;
    e.preventDefault();
    var at = valueAt(box, e.clientX);
    dragging = nearest(el, at);
    // The press hands the keyboard the same thumb it just moved, so the arrows
    // carry on from where the pointer left off.
    dragging.focus();
    box.setPointerCapture(e.pointerId);
    dragging._box = box;
    move(el, dragging, at);
  });

  document.addEventListener('pointermove', function(e){
    if (!dragging) return;
    var el = ends();
    if (el.lo && el.hi) move(el, dragging, valueAt(dragging._box, e.clientX));
  });

  function release(e){
    if (!dragging) return;
    var thumb = dragging;
    dragging = null;
    if (thumb._box && e.pointerId !== undefined && thumb._box.hasPointerCapture(e.pointerId)){
      thumb._box.releasePointerCapture(e.pointerId);
    }
    // The delegated filter handler submits on change, debounced. A range input
    // dispatched to by script doesn't fire one on its own.
    thumb.dispatchEvent(new Event('change', { bubbles: true }));
  }
  document.addEventListener('pointerup', release);
  document.addEventListener('pointercancel', release);

  // The keyboard still drives the inputs themselves, which is the whole reason
  // they are real range inputs: this only has to keep the pair in order and the
  // track painted afterwards.
  document.addEventListener('input', function(e){
    var moved = e.target.closest && e.target.closest('[data-score]');
    if (!moved || dragging) return;
    var el = ends();
    if (el.lo && el.hi) move(el, moved, +moved.value);
  });

  document.addEventListener('htmx:afterSwap', paint);
  paint();
  return { paint: paint };
})();

// Global so the bulk dock can call sync after an action.
var feedPager = (function(){
  var DEFAULT = 10;
  var SIZES = [10, 25, 50];
  // The URL's size wins over the saved one, so a shared link shows what its sender saw.
  var KEY = 'feed.rows';
  var PARTS = ['btnFirst', 'pageInfo', 'pagerNav', 'pagenav'];

  var params = new URLSearchParams(window.location.search);
  var saved = parseInt(localStorage.getItem(KEY), 10);
  if (!params.has('size') && saved !== DEFAULT && SIZES.indexOf(saved) !== -1){
    params.set('size', saved);
    window.location.replace(window.location.pathname + '?' + params.toString());
  }

  document.addEventListener('click', function(e){
    var link = e.target.closest && e.target.closest('[data-rows-btn]');
    if (link) localStorage.setItem(KEY, link.dataset.rowsSize);
  });

  document.addEventListener('click', function(e){
    var link = e.target.closest && e.target.closest('[data-pager-link]');
    if (link && !e.defaultPrevented && !e.ctrlKey && !e.metaKey && !e.shiftKey && e.button === 0) announceRefilter();
  });

  // The server clamps a page past the end, so the address follows when the page differs.
  function sync(doc){
    var pane = document.getElementById('pane');
    var next = doc.getElementById('pane');
    if (!pane || !next) return;
    PARTS.forEach(function(id){
      var cur = document.getElementById(id), fresh = doc.getElementById(id);
      if (cur && fresh) cur.replaceWith(document.importNode(fresh, true));
    });
    if (next.dataset.page !== pane.dataset.page){
      var url = new URL(window.location.href);
      if (next.dataset.page === '1') url.searchParams.delete('page');
      else url.searchParams.set('page', next.dataset.page);
      window.history.replaceState(null, '', url);
    }
    pane.dataset.page = next.dataset.page;
  }

  return { sync: sync };
})();

var feedSearch = (function(){
  // The search control. Every filter in the bar is a store query now, this one
  // included — what's left here is the preview it shows while you type, over
  // the rows already on the page, so narrowing feels instant and Enter goes and
  // gets the rest.

  // The search text is read from the field rather than kept in a variable: the
  // server renders the submitted search back into it, so the field is where the
  // query lives on arrival as well as while typing.
  function searchText(){
    var el = document.querySelector('[data-search-query]');
    return el ? el.value.trim().toLowerCase() : '';
  }

  // What a row is searched on: its title, its feed and that feed's tags — the
  // three things you'd remember about an item, and the same three the server
  // matches on so typing previews what Enter will return.
  function haystack(row){
    var title = row.querySelector('.title');
    return ((title ? title.textContent : '') + ' ' +
      (row.dataset.source || '') + ' ' + (row.dataset.tags || '')).toLowerCase();
  }

  // The rows the server sent are already narrowed by every other control, so
  // this only has to hide the ones the text doesn't match.
  function apply(){
    var search = searchText();
    var rows = document.querySelectorAll('.pane__body .row');
    var shown = 0;
    rows.forEach(function(row){
      var hit = !search || haystack(row).indexOf(search) !== -1;
      row.classList.toggle('row--filtered', !hit);
      if (hit) shown++;
    });
    wearSearch();
    sayNothing(shown, rows.length, search);
  }

  // The closed search button wears its query, like Source and Tags wear theirs —
  // the menu is shut most of the time, and a filter you can't see is one you
  // forget is on.
  function wearSearch(){
    var el = document.querySelector('[data-search-label]');
    if (!el) return;
    var input = document.querySelector('[data-search-query]');
    var typed = input ? input.value.trim() : '';
    // Empty label, not a placeholder word: the button is a bare magnifier until
    // there's something to say, and CSS hides the span while it holds nothing.
    el.textContent = typed;
    var btn = el.closest('.popmenu__btn');
    if (btn) {
      btn.title = typed ? 'Searching for "' + typed + '"' : 'Search title, source or tag';
      // Same lit state every narrowing control in the bar wears, and in Minimal
      // it's what shows the query on the closed button.
      btn.classList.toggle('is-on', !!typed);
    }
    // Nothing to clear on an empty field.
    var clear = document.querySelector('[data-search-clear]');
    if (clear) clear.hidden = !typed;
  }

  // On a partial page the item may be on another page, so this does not claim
  // nothing matches.
  function sayNothing(shown, total, search){
    var el = document.querySelector('[data-search-none]');
    if (!el) return;
    el.hidden = shown !== 0 || total === 0;
    if (el.hidden) return;
    var pane = document.getElementById('pane');
    var matching = parseInt(pane.dataset.matching, 10);
    if (search && matching > total){
      el.textContent = 'no match on this page · ↵ searches all ' + matching;
    } else {
      el.textContent = search ? 'nothing matches that search' : 'nothing matches those filters';
    }
  }

  var searchMenu = document.querySelector('.popmenu--search');
  var searchInput = document.querySelector('[data-search-query]');
  var searchSugg = document.querySelector('[data-search-sugg]');
  var activeOpt = -1; // index into the suggestions, -1 = none

  // Completion covers what the page can enumerate: the feeds and tags its rows
  // carry, read off the chips the server already rendered for the other two
  // filters. Titles are matched while typing but never suggested — there are as
  // many as there are items, and a list of them is the feed itself.
  function vocabulary(){
    var out = [];
    document.querySelectorAll('.src-filter__chk').forEach(function(box){
      out.push({ kind: 'source', value: box.value });
    });
    document.querySelectorAll('.tag-filter__chk').forEach(function(box){
      out.push({ kind: 'tag', value: box.value });
    });
    return out;
  }

  function suggest(){
    if (!searchSugg) return;
    var text = searchText();
    var hits = [];
    if (text){
      vocabulary().forEach(function(item){
        var lower = item.value.toLowerCase();
        var at = lower.indexOf(text);
        // Nothing to complete once it's typed in full.
        if (at !== -1 && lower !== text) hits.push({ item: item, at: at });
      });
      // A name that starts with what was typed is the likelier target than one
      // that merely contains it somewhere.
      hits.sort(function(a, b){ return a.at - b.at; });
      hits = hits.slice(0, 6);
    }
    activeOpt = -1;
    searchSugg.textContent = '';
    hits.forEach(function(hit, i){
      // Built as nodes rather than markup: feed names are user text. Options,
      // not buttons — the field keeps focus and the arrows move
      // aria-activedescendant, which is what a combobox's list is.
      var opt = document.createElement('div');
      opt.className = 'search__opt';
      opt.id = 'searchOpt' + i;
      opt.setAttribute('role', 'option');
      opt.setAttribute('aria-selected', 'false');
      opt.dataset.searchOpt = hit.item.value;
      var kind = document.createElement('span');
      kind.className = 'search__opt-kind';
      kind.textContent = hit.item.kind;
      var value = document.createElement('span');
      value.className = 'search__opt-val';
      value.textContent = hit.item.value;
      opt.appendChild(kind);
      opt.appendChild(value);
      searchSugg.appendChild(opt);
    });
    searchSugg.hidden = !hits.length;
    if (searchInput) searchInput.setAttribute('aria-expanded', hits.length ? 'true' : 'false');
    highlight();
  }

  function options(){
    return searchSugg ? Array.prototype.slice.call(searchSugg.querySelectorAll('.search__opt')) : [];
  }

  function highlight(){
    var opts = options();
    opts.forEach(function(opt, i){
      opt.classList.toggle('is-active', i === activeOpt);
      opt.setAttribute('aria-selected', i === activeOpt ? 'true' : 'false');
    });
    if (searchInput) {
      searchInput.setAttribute('aria-activedescendant', opts[activeOpt] ? opts[activeOpt].id : '');
    }
  }

  function closeSuggestions(){
    if (searchSugg) searchSugg.hidden = true;
    activeOpt = -1;
    if (searchInput) searchInput.setAttribute('aria-expanded', 'false');
    highlight();
  }

  // Back to the unnarrowed feed, from the ✕ or from Escape. Clearing a search
  // the server ran has to go back for the full set; clearing one that was only
  // ever typed is a local change, so it costs no round trip.
  function clearSearch(){
    if (!searchInput) return;
    searchInput.value = '';
    if (searchInput.dataset.searchSubmitted){ announceRefilter(); searchInput.form.submit(); return; }
    apply();
    closeSuggestions();
    // Only when the panel is open: the bar's ✕ clears without opening it, and
    // pulling focus into a collapsed panel would be a jump to nowhere.
    if (searchMenu && searchMenu.open) searchInput.focus();
  }

  if (searchInput){
    // Emptying the field does not go back to the server: only Enter and Escape
    // run a search, so mid-edit keystrokes never navigate.
    searchInput.addEventListener('input', function(){
      apply();
      suggest();
    });

    // Bound on the input, not on document, so it runs before chrome.js's
    // Escape (which closes every popmenu) and can stop the event reaching it —
    // Escape unwinds this control a step at a time instead of shutting it.
    searchInput.addEventListener('keydown', function(e){
      var opts = options();
      if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && opts.length){
        e.preventDefault();
        activeOpt += e.key === 'ArrowDown' ? 1 : -1;
        if (activeOpt >= opts.length) activeOpt = -1;   // past the end, back to the raw text
        if (activeOpt < -1) activeOpt = opts.length - 1;
        highlight();
        return;
      }
      if (e.key === 'Enter'){
        // The control sits inside the GET filter form, so Enter would submit
        // anyway — but with the highlighted suggestion left out of the field.
        e.preventDefault();
        if (opts[activeOpt]) searchInput.value = opts[activeOpt].dataset.searchOpt;
        announceRefilter();
        searchInput.form.submit();
        return;
      }
      if (e.key === 'Escape'){
        if (searchSugg && !searchSugg.hidden){
          e.preventDefault();
          e.stopPropagation();
          closeSuggestions();
          return;
        }
        if (searchInput.value){
          e.preventDefault();
          e.stopPropagation();
          clearSearch();
        }
      }
    });
  }

  var searchClear = document.querySelector('[data-search-clear]');
  if (searchClear) searchClear.addEventListener('click', clearSearch);

  // A suggestion is a decision: fill the field and search on it.
  if (searchSugg) searchSugg.addEventListener('click', function(e){
    var opt = e.target.closest('.search__opt');
    if (!opt || !searchInput) return;
    searchInput.value = opt.dataset.searchOpt;
    announceRefilter();
    searchInput.form.submit();
  });

  // Opening the menu should land in the field — the magnifier is the only
  // reason to open it.
  if (searchMenu) searchMenu.addEventListener('toggle', function(){
    if (searchMenu.open && searchInput){ searchInput.focus(); searchInput.select(); }
    else closeSuggestions();
  });

  apply();

  // A brief polls while queued or running; a panel whose dive tab is closed
  // is display:none, so its poll is cancelled until the tab is opened again.
  document.addEventListener('htmx:beforeRequest', function(e){
    var t = e.target;
    if (t && t.classList && t.classList.contains('brief') && t.offsetParent === null) e.preventDefault();
  });

  // A swapped-in row is a fresh element without the filter class; swaps inside a row do not need this.
  document.addEventListener('htmx:afterSwap', function(e){
    var t = e.detail && e.detail.target;
    if (!t || !t.classList || !t.classList.contains('row')) return;
    apply();
  });

  return { apply: apply };
})();

(function(){
  // Delegated on document so these keep working on rows htmx swaps in after a
  // note save (per-element listeners bound at load wouldn't reach a fresh row).

  // why/note switcher: clicking the already-open tab collapses the shared box.
  // Panels show via CSS :checked; radios can't uncheck themselves, so this only
  // handles the collapse-on-re-click case. State is stashed on the tab element
  // between its own mousedown and click (same element, so it survives).
  document.addEventListener('mousedown', function(e){
    var tab = e.target.closest('.tg-tab');
    if (!tab) return;
    var input = document.getElementById(tab.getAttribute('for'));
    tab._open = !!(input && input.checked);
  });
  document.addEventListener('click', function(e){
    var tab = e.target.closest('.tg-tab');
    if (!tab || !tab._open) return;
    var input = document.getElementById(tab.getAttribute('for'));
    if (input){ e.preventDefault(); input.checked = false; }
  });

  document.addEventListener('click', function(e){
    var view = e.target.closest('.note-view');
    if (!view || e.target.closest('a, .note-edit-btn')) return;
    var toggle = view.parentNode.querySelector('.note-toggle');
    if (!toggle || toggle.checked) return;
    toggle.checked = true;
    toggle.dispatchEvent(new Event('change', {bubbles: true}));
  });

  document.addEventListener('change', function(e){
    var t = e.target;
    if (!t.classList || !t.classList.contains('note-toggle') || !t.checked) return;
    var panel = t.closest('.tg-panel-note');
    var input = panel && panel.querySelector('.note-input');
    if (!input) return;
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
  });

  // Apply persists via the form's hx-post and htmx swaps in the server-rendered
  // row (already in view mode with the saved note) — no optimistic update here.
  // Cancel restores the textarea to its server-rendered text (the last saved
  // note) in case the user typed and changed their mind without applying.
  document.addEventListener('click', function(e){
    var cancel = e.target.closest('.note-cancel');
    if (!cancel) return;
    var panel = cancel.closest('.tg-panel-note');
    if (!panel) return;
    var input = panel.querySelector('.note-input');
    if (input) input.value = input.defaultValue;
  });
})();

// The feed as the server renders it for the current address, for the callers
// that put parts of a fresh render into the live page.
function fetchFeed(){
  return fetch(window.location.href, { credentials: 'same-origin' })
    .then(function(res){ return res.ok ? res.text() : Promise.reject(); })
    .then(function(text){ return new DOMParser().parseFromString(text, 'text/html'); });
}

// One counter for every replacement of the list (bulk reload, row refill): a
// read that is no longer the latest must not touch the page.
var feedList = (function(){
  var latest = 0;
  return {
    take: function(){ return ++latest; },
    live: function(ticket){ return ticket === latest; }
  };
})();

(function(){
  // After a seen/hide mutation re-renders a row, if its new status falls outside
  // the active View filter (e.g. you hid an item while not viewing hidden), hold
  // it a beat so the change registers, then animate it out — rather than leaving
  // it lingering dimmed in a list it no longer belongs to. Unread always stays.
  function viewState(){
    function on(n){ var el = document.querySelector('input[name="' + n + '"]'); return !!(el && el.checked); }
    return { unread: on('unread'), seen: on('seen'), hidden: on('hidden'), bookmarked: on('bookmarked') };
  }
  function outOfView(row, vs){
    // A row stays only if its status unit is currently shown AND, when the
    // bookmark filter is on, it's still saved — so marking a status the active
    // chips exclude, or un-bookmarking within the library view, drops it.
    var statusShown = row.classList.contains('is-hidden') ? vs.hidden
      : row.classList.contains('is-seen') ? vs.seen
      : vs.unread;
    if (!statusShown) return true;
    if (vs.bookmarked){
      var bm = row.querySelector('.bookmark');
      if (!(bm && bm.classList.contains('is-saved'))) return true;
    }
    return false;
  }
  // The tiles cover every match, not the page, so they take the re-read page's numbers.
  function tweenAvg(doc){
    var el = document.getElementById('statAvg'), next = doc.getElementById('statAvg');
    if (!el || !next) return;
    var to = parseFloat(next.textContent), from = parseFloat(el.textContent);
    if (isNaN(to)) return;
    if (isNaN(from)) from = to;
    var reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reduced || from === to){ el.textContent = to.toFixed(1); return; }
    var start = performance.now(), dur = 350;
    requestAnimationFrame(function step(now){
      var t = Math.min(1, (now - start) / dur);
      el.textContent = (from + (to - from) * t).toFixed(1);
      if (t < 1) requestAnimationFrame(step);
    });
  }
  function setHigh(doc){
    var el = document.getElementById('statHigh'), next = doc.getElementById('statHigh');
    if (el && next) el.textContent = next.textContent;
  }
  function refresh(doc){ tweenAvg(doc); setHigh(doc); }
  function leadOf(unit){
    return unit.classList.contains('row') ? unit : unit.querySelector('.row');
  }
  function units(parent){
    return Array.prototype.filter.call(parent.children, function(el){
      return el.classList.contains('row') || el.classList.contains('story-group');
    });
  }
  function memberIds(unit){
    return Array.prototype.map.call(unit.querySelectorAll('.story-group__list li[data-id]'),
      function(li){ return li.getAttribute('data-id'); }).join(',');
  }
  function enter(node){
    if (window.htmx) htmx.process(node);
    return node;
  }
  // The page's units become the fresh ones, in the server's order. A unit that
  // is already there stays put with its open panels and typed notes; a group
  // whose members changed swaps everything but its lead row.
  function reconcile(body, fresh){
    var order = units(fresh);
    var keep = {};
    order.forEach(function(unit){ keep[leadOf(unit).dataset.id] = unit; });
    var live = {};
    units(body).forEach(function(unit){
      var id = leadOf(unit).dataset.id;
      var want = keep[id];
      if (!want || want.classList.contains('story-group') !== unit.classList.contains('story-group')){
        unit.remove();
        return;
      }
      live[id] = unit;
      if (want.classList.contains('story-group') && memberIds(want) !== memberIds(unit)){
        Array.prototype.slice.call(unit.children, 1).forEach(function(el){ el.remove(); });
        Array.prototype.slice.call(want.children, 1).forEach(function(el){
          unit.append(enter(document.importNode(el, true)));
        });
        unit.setAttribute('class', want.getAttribute('class'));
      }
    });
    var at = units(body)[0] || null;
    order.forEach(function(unit){
      var id = leadOf(unit).dataset.id;
      var node = live[id];
      if (node && node === at){
        var after = units(body);
        at = after[after.indexOf(node) + 1] || null;
        return;
      }
      if (!node) node = enter(document.importNode(unit, true));
      body.insertBefore(node, at || body.querySelector('[data-search-none]'));
    });
  }
  // The page is re-read so a group whose lead left comes back and rows from the
  // next page fill the gap. Only the latest list read may touch the page.
  function resync(){
    var mine = feedList.take();
    fetchFeed()
      .then(function(doc){
        if (!feedList.live(mine)) return;
        if (!doc.querySelector('.pane__body .row')){ window.location.reload(); return; }
        reconcile(document.querySelector('.pane__body'), doc.querySelector('.pane__body'));
        document.getElementById('pane').dataset.matching = doc.getElementById('pane').dataset.matching;
        feedPager.sync(doc);
        refresh(doc);
        feedSearch.apply();
      })
      .catch(function(){});
  }
  // A group's members still match and stay counted.
  function uncount(row){
    var pane = document.getElementById('pane');
    pane.dataset.matching = String(Math.max(0, (parseInt(pane.dataset.matching, 10) || 0) - 1));
    document.dispatchEvent(new CustomEvent('feed:rowleft', {detail: {id: row.dataset.id}}));
  }
  function remove(row){
    // An htmx swap or a list reload may have replaced the row while it waited.
    // A replaced story group keeps its rows, so the live list is what counts.
    if (!row.closest('.pane__body')) return;
    (row.closest('.story-group') || row).remove();
    uncount(row);
    resync();
  }
  function leave(row){
    if (row._leaving) return;
    row._leaving = true;
    var reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    setTimeout(function(){
      if (reduced){ remove(row); return; }
      row.style.maxHeight = row.scrollHeight + 'px';
      requestAnimationFrame(function(){ row.classList.add('row--leaving'); });
      setTimeout(function(){ remove(row); }, 400);
    }, 450);
  }
  // Scan after every swap: only the just-mutated row can now fall out of view
  // (the rest were server-rendered to match the filter), so this stays cheap.
  document.addEventListener('htmx:afterSwap', function(e){
    var t = e.detail && e.detail.target;
    if (!t || !t.classList || !t.classList.contains('row')) return;
    var vs = viewState();
    document.querySelectorAll('.pane__body .row').forEach(function(row){
      if (outOfView(row, vs)) leave(row);
    });
  });
})();

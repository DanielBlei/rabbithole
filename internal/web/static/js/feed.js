// The feed page: the filter bar, the search preview, the interim pager, and the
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

// How many items a cut-off render holds: the server's cap, less the rows that
// have since left the view.
function loadedLimit(pane){
  return parseInt(pane.dataset.limit, 10) - (parseInt(pane.dataset.left, 10) || 0);
}

// Mockup-era client-side pagination, kept only so this page is interactive to
// evaluate. Replaced by real server-side after/before/limit paging + htmx once
// backend work starts — see .claude/frontend-goals.md. Global (not in an IIFE)
// so the tag filter and the row-leave animation can re-render it.
var feedPager = (function(){
  // The sizes the count cycles through. Three is what a cycle can carry before
  // stepping to the one you want becomes a chore.
  var SIZES = [10, 25, 50];
  // Per browser, beside the clock and font prefs: how much lands at once is
  // about the reader, not about this feed, and the server renders the same
  // rows either way.
  var size = (function(){
    var saved = parseInt(localStorage.getItem('feed.rows'), 10);
    return SIZES.indexOf(saved) === -1 ? SIZES[0] : saved;
  })();
  var page = 1;

  var pane = document.getElementById('pane');
  var btnFirst = document.getElementById('btnFirst');
  var tops = [document.getElementById('btnPrev'), document.getElementById('btnNext')];
  var bottoms = [document.getElementById('btnPrevBottom'), document.getElementById('btnNextBottom')];
  var infos = [document.getElementById('pageInfo'), document.getElementById('pageInfoBottom')];

  // Read the DOM on every render rather than caching a row list: rows leave
  // (a mutation moved one out of the active view) and come back replaced by
  // htmx swaps, and a swapped-in row arrives without the display the pager
  // had set on the element it replaced.
  function unit(row){ return row.closest('.story-group') || row; }
  function allRows(){ return Array.prototype.slice.call(document.querySelectorAll('.pane__body .row')); }

  function render(){
    var rows = allRows();
    // The pager works over what the tag filter leaves in play, so paging and
    // filtering compose: 30 rows filtered down to 12 is two pages, not three
    // with gaps.
    var shown = rows.filter(function(row){ return !row.classList.contains('row--filtered'); });
    var total = shown.length;
    var totalPages = Math.max(1, Math.ceil(total / size));
    if (page > totalPages) page = totalPages;
    var start = (page - 1) * size;
    var end = Math.min(start + size, total);

    // A grouped row hides with its wrapper, so the related list and the gap
    // go with the representative.
    rows.forEach(function(row){ unit(row).style.display = 'none'; });
    shown.forEach(function(row, i){
      if (i >= start && i < end) unit(row).style.display = '';
    });

    // The server caps the render at listLimit, so say when there are matches
    // below the fold that no amount of paging will reach.
    var limit = loadedLimit(pane);
    var matching = parseInt(pane.dataset.matching, 10);
    var cap = rows.length >= limit && matching > rows.length ? ' · first ' + limit + ' of ' + matching : '';
    var next = SIZES[(SIZES.indexOf(size) + 1) % SIZES.length];
    // The range names the page you are on, which is the size only on page one
    // and only while the page is full: at 50 of 46 items it reads 1-46. So the
    // hint is what names the setting.
    var says = size + ' rows per page';
    infos.forEach(function(el){
      if (!el) return;
      var none = el.querySelector('[data-page-none]');
      var some = el.querySelector('[data-page-some]');
      if (none) none.hidden = total !== 0;
      if (!some) return;
      some.hidden = total === 0;
      if (total === 0) return;
      el.querySelector('[data-rows-btn]').textContent = (start + 1) + '–' + end;
      el.querySelector('[data-rows-btn]').setAttribute('aria-label', says + ', click for ' + next);
      el.querySelector('[data-rows-hint]').textContent = says + ' · click for ' + next;
      el.querySelector('[data-page-total]').textContent = total;
      el.querySelector('[data-page-cap]').textContent = cap;
    });
    if (btnFirst) btnFirst.disabled = page === 1;
    tops.concat(bottoms).forEach(function(btn, i){
      if (btn) btn.disabled = (i % 2 === 0) ? page === 1 : page === totalPages;
    });
  }

  function goTo(target){
    page = Math.max(1, target);
    render();
    var reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    pane.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
  }

  // Back to the first page without the scroll goTo does: for filtering that
  // happens while you type, being yanked to the top of the pane on every
  // keystroke is worse than not moving at all.
  function reset(){ page = 1; render(); }

  // The count is the control. Clicking the range it names steps the page size
  // and puts you back on page one, the way a filter change does — paging is
  // over a set that just changed shape, so where you were doesn't survive it.
  document.querySelectorAll('[data-rows-btn]').forEach(function(btn){
    btn.addEventListener('click', function(){
      size = SIZES[(SIZES.indexOf(size) + 1) % SIZES.length];
      localStorage.setItem('feed.rows', size);
      page = 1;
      render();
    });
  });

  if (btnFirst) btnFirst.addEventListener('click', function(){ goTo(1); });
  tops.concat(bottoms).forEach(function(btn, i){
    if (btn) btn.addEventListener('click', function(){ goTo(page + (i % 2 === 0 ? -1 : 1)); });
  });

  render();
  return { render: render, goTo: goTo, reset: reset };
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

  // Filtering every row out of view leaves an empty body: the server's
  // zero-state only covers a render that came back with nothing. When the
  // render was capped, say so rather than claiming nothing matches — the item
  // being looked for may be further down the window, which is what Enter is for.
  function sayNothing(shown, total, search){
    var el = document.querySelector('[data-search-none]');
    if (!el) return;
    el.hidden = shown !== 0 || total === 0;
    if (el.hidden) return;
    var pane = document.getElementById('pane');
    var limit = loadedLimit(pane);
    var matching = parseInt(pane.dataset.matching, 10);
    if (search && total >= limit && matching > total){
      el.textContent = 'no match in the ' + total + ' items loaded · ↵ searches all ' + matching;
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
    feedPager.reset();
    // Only when the panel is open: the bar's ✕ clears without opening it, and
    // pulling focus into a collapsed panel would be a jump to nowhere.
    if (searchMenu && searchMenu.open) searchInput.focus();
  }

  if (searchInput){
    // Typing only ever filters what's loaded. Emptying the field deliberately
    // doesn't go back to the server either: Enter and Escape are the two ways
    // to run a search, so mid-edit keystrokes can never trigger a navigation.
    searchInput.addEventListener('input', function(){
      apply();
      suggest();
      // The visible set changed under the pager, but without goTo's scroll:
      // being pulled to the top of the pane on every keystroke is worse than
      // staying put.
      feedPager.reset();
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

  // A row htmx swaps back in is a fresh element: it has neither the filter
  // class nor the display the pager gave its predecessor, so reapply both.
  // Only a swap that replaces a whole row needs it; swaps inside a row (the
  // brief panel and its polling) leave the list as it was.
  document.addEventListener('htmx:afterSwap', function(e){
    var t = e.detail && e.detail.target;
    if (!t || !t.classList || !t.classList.contains('row')) return;
    apply();
    feedPager.render();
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
  // Avg Score is the mean over the rows currently shown (data-score is present
  // only on scored rows, matching the server's score() gate). Recomputed from
  // the live DOM when a row leaves, so the tile tracks the visible set without
  // a reload. Tweened so the number eases to its new value as the row goes.
  function currentAvg(){
    var sum = 0, n = 0;
    document.querySelectorAll('.pane__body .row').forEach(function(row){
      var s = row.getAttribute('data-score');
      if (s !== null){ sum += parseFloat(s); n++; }
    });
    return n ? sum / n : 0;
  }
  function tweenAvg(){
    var el = document.getElementById('statAvg');
    if (!el) return;
    var to = currentAvg(), from = parseFloat(el.textContent);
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
  // High Signal tile: count of visible scored rows in the high tier, recomputed
  // from the live DOM whenever a row leaves so it tracks the shown set without a
  // reload. The tier bound comes off the tile, so Go stays its only definition.
  function setHigh(){
    var el = document.getElementById('statHigh');
    if (!el) return;
    var min = parseFloat(el.dataset.high);
    var n = 0;
    document.querySelectorAll('.pane__body .row').forEach(function(row){
      var s = row.getAttribute('data-score');
      if (s !== null && parseFloat(s) >= min) n++;
    });
    el.textContent = n;
  }
  function refresh(){ tweenAvg(); setHigh(); feedPager.render(); }
  // A group's controls act on its representative, so when that row leaves the
  // view its members are still in it. Ask the server to regroup the page and
  // put back the groups that now hold those members.
  function regroup(parent, before, ids){
    fetchFeed()
      .then(function(doc){
        var seen = [];
        ids.forEach(function(id){
          var sel = '.pane__body .row[data-id="' + id + '"]';
          if (document.querySelector(sel)) return;
          var row = doc.querySelector(sel);
          var unit = row && row.closest('.story-group');
          if (!unit || seen.indexOf(unit) !== -1) return;
          seen.push(unit);
          var node = document.importNode(unit, true);
          parent.insertBefore(node, before && before.parentNode === parent ? before : null);
          if (window.htmx) htmx.process(node);
        });
        if (seen.length) refresh();
      })
      .catch(function(){});
  }
  // The row no longer matches the filters, so the pane's counts drop by it. A
  // group's members still match and stay counted.
  function uncount(row){
    var pane = document.getElementById('pane');
    pane.dataset.matching = String(Math.max(0, (parseInt(pane.dataset.matching, 10) || 0) - 1));
    pane.dataset.left = String((parseInt(pane.dataset.left, 10) || 0) + 1);
    document.dispatchEvent(new CustomEvent('feed:rowleft', {detail: {id: row.dataset.id}}));
  }
  function remove(row){
    // An htmx swap or a list reload may have replaced the row while it waited.
    // A replaced story group keeps its rows, so the live list is what counts.
    if (!row.closest('.pane__body')) return;
    var group = row.closest('.story-group');
    var ids = group ? Array.prototype.map.call(
      group.querySelectorAll('.story-group__list li[data-id]'),
      function(li){ return li.getAttribute('data-id'); }) : [];
    var parent = group && group.parentNode, next = group && group.nextSibling;
    (group || row).remove();
    uncount(row);
    refresh();
    if (ids.length) regroup(parent, next, ids);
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

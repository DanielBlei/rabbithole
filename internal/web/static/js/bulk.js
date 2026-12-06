// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// The feed's select mode and its dock. The selection is a set of item ids that
// lasts as long as the page; "all" reaches the matches on every page.
(function(){
  var pane = document.getElementById('pane');
  var dock = pane && pane.querySelector('[data-bulk-dock]');
  if (!dock) return;
  var toggleBtn = pane.querySelector('[data-bulk-toggle]');
  var body = pane.querySelector('.pane__body');
  var noneEl = dock.querySelector('[data-bulk-none]');
  var countEl = dock.querySelector('[data-bulk-count]');
  var pageBtn = dock.querySelector('[data-bulk-page]');
  var pageN = dock.querySelector('[data-bulk-page-n]');
  var allBtn = dock.querySelector('[data-bulk-all]');
  var allN = dock.querySelector('[data-bulk-all-n]');
  var doneBtn = dock.querySelector('[data-bulk-done]');
  var statusEl = dock.querySelector('[data-bulk-status]');
  var actionBtns = Array.prototype.slice.call(dock.querySelectorAll('[data-bulk-action]'));
  var controlsEl = dock.querySelector('[data-bulk-controls]');
  var askEl = dock.querySelector('[data-bulk-ask]');
  var askText = askEl.querySelector('[data-bulk-q]');
  var askTextMinimal = askEl.querySelector('[data-bulk-q-minimal]');
  var beyondEl = askEl.querySelector('[data-bulk-beyond]');
  var losesEl = askEl.querySelector('[data-bulk-loses]');
  var cancelBtn = askEl.querySelector('[data-bulk-cancel]');
  var applyBtn = askEl.querySelector('[data-bulk-apply]');
  var SETTLE_MS = 400;   // apply is not taken this soon after the question appears

  var picking = false;
  var selected = new Set();
  var snapshot = null;   // how many ids "all" selected, while that is the selection
  var generation = 0;    // moves with the selection, so a late reply can tell it is stale
  var inFlight = false;
  var request = 0;       // names the action in flight, so a superseded one settles silently
  var clearWanted = false; // a clear asked for while an action was in flight
  var pending = false;   // "all" is waiting for its ids
  var stale = false;     // the filters moved on and the page is about to be replaced
  var asking = null;     // the action the dock is asking about: {action, from}
  var askedAt = 0;
  var flipped = false;   // the question has been up since select mode opened

  function rows(){
    return Array.prototype.slice.call(body.querySelectorAll('.row'));
  }

  function shownRows(){
    return rows().filter(function(row){
      return !row.classList.contains('row--filtered');
    });
  }

  // A row stands for itself and, when it leads a story, the items folded under it.
  function unitIds(row){
    var ids = [row.dataset.id];
    var group = row.closest('.story-group');
    if (group) group.querySelectorAll('.story-group__list li[data-id]').forEach(function(li){
      ids.push(li.getAttribute('data-id'));
    });
    return ids;
  }

  function setUnit(row, on){
    unitIds(row).forEach(function(id){
      if (on) selected.add(id);
      else selected.delete(id);
    });
  }

  // Inert rather than intercepted clicks: links and row controls leave the
  // pointer and the tab order, and the checkbox is what remains. The story's
  // disclosure stays live, only the links inside it pause.
  function pause(row){
    Array.prototype.forEach.call(row.children, function(child){
      if (child.hasAttribute('data-bulk-check') || child.hasAttribute('data-bulk-desc')) return;
      child.toggleAttribute('inert', picking);
    });
    var group = row.closest('.story-group');
    if (group) group.querySelectorAll('.story-group__list a').forEach(function(link){
      link.toggleAttribute('inert', picking);
    });
  }

  function say(el, text){
    if (el.textContent !== text) el.textContent = text;
  }

  // A quiet message is for screen readers only: the dock already shows it.
  function report(text, quiet){
    statusEl.classList.toggle('dock__msg--quiet', !!quiet);
    say(statusEl, text);
  }

  // The typed search previews over the loaded rows only; until it is submitted
  // the server's idea of "all" is a different set from the one on screen.
  function searchPending(){
    var input = document.querySelector('[data-search-query]');
    return !!input && input.value.trim() !== (input.dataset.searchSubmitted || '').trim();
  }

  function render(){
    pane.classList.toggle('is-picking', picking);
    dock.hidden = !picking;
    if (toggleBtn) toggleBtn.setAttribute('aria-pressed', String(picking));
    rows().forEach(function(row){
      var box = row.querySelector('[data-bulk-check]');
      if (box) box.checked = selected.has(row.dataset.id);
      pause(row);
    });
    var size = selected.size;
    noneEl.hidden = size > 0;
    countEl.hidden = size === 0;
    say(countEl, size ? size + ' selected' : '');
    var shown = shownRows();
    say(pageN, String(shown.length));
    pageBtn.disabled = inFlight || stale || !shown.length;
    pageBtn.setAttribute('aria-pressed', String(shown.length > 0 && shown.every(function(row){
      return selected.has(row.dataset.id);
    })));
    var matching = parseInt(pane.dataset.matching, 10) || 0;
    say(allN, String(snapshot === null ? matching : snapshot));
    allBtn.disabled = inFlight || stale || (snapshot === null && (!matching || searchPending()));
    allBtn.setAttribute('aria-pressed', String(snapshot !== null));
    actionBtns.forEach(function(btn){
      var action = btn.getAttribute('data-bulk-action');
      btn.disabled = inFlight || stale || pending || !size;
    });
    doneBtn.disabled = inFlight;
    renderFaces();
  }

  // The dock has two faces, the controls and the question; the one turned away
  // is inert.
  function renderFaces(){
    var up = !!asking;
    flipped = flipped || up;
    dock.classList.toggle('is-asking', up);
    dock.classList.toggle('is-back', flipped && !up);
    controlsEl.toggleAttribute('inert', up);
    askEl.toggleAttribute('inert', !up);
    cancelBtn.disabled = applyBtn.disabled = inFlight;
    if (!up || inFlight) return;
    var asks = asking.action + ' ' + selected.size + (selected.size === 1 ? ' item?' : ' items?');
    say(askText, asks);
    say(askTextMinimal, asks.charAt(0).toUpperCase() + asks.slice(1));
    beyondEl.hidden = !reachesBeyond();
    losesEl.hidden = !noteAtRisk();
    var spoken = [asks];
    if (!beyondEl.hidden) spoken.push('reaches beyond this page');
    if (!losesEl.hidden) spoken.push('an unsaved note may be lost');
    report(spoken.join(', '), true);
  }

  // Every change to what is selected passes through here. It closes an open
  // question, and focus that was on an answer goes back to the controls.
  function changed(){
    generation++;
    pending = false;
    var from = asking && askEl.contains(document.activeElement) ? asking.from : null;
    asking = null;
    report('');
    render();
    if (from) restoreFocus(from);
  }

  function clearSelection(){
    if (inFlight){ clearWanted = true; return; }
    selected.clear();
    snapshot = null;
    changed();
  }

  function setPicking(on){
    if (inFlight) return;
    var refocus = !on && dock.contains(document.activeElement);
    picking = on;
    flipped = false;
    clearSelection();
    if (refocus && toggleBtn) toggleBtn.focus({preventScroll: true});
    if (!on) document.dispatchEvent(new CustomEvent('feed:selectend'));
  }

  // A signed-out or unconfigured server answers with HX-Redirect, on statuses
  // that include 204, so the header is read ahead of the status. The promise
  // then stays open while the page leaves.
  function send(url, init){
    init.credentials = 'same-origin';
    init.headers = {'HX-Request': 'true', 'HX-Current-URL': window.location.href};
    return fetch(url, init).then(function(res){
      var to = res.headers.get('HX-Redirect');
      if (to){
        window.location.href = to;
        return new Promise(function(){});
      }
      if (!res.ok) throw new Error('status ' + res.status);
      return res;
    });
  }

  function togglePage(){
    var shown = shownRows();
    var full = shown.every(function(row){ return selected.has(row.dataset.id); });
    shown.forEach(function(row){ setUnit(row, !full); });
    snapshot = null;
    changed();
  }

  function toggleAll(){
    if (snapshot !== null){ clearSelection(); return; }
    if (searchPending()) return;
    changed();
    pending = true;
    render();
    var asked = generation;
    send('/items/matching' + window.location.search, {})
      .then(function(res){ return res.json(); })
      .then(function(reply){
        if (asked !== generation) return;
        selected = new Set(reply.ids);
        snapshot = reply.ids.length || null;
        changed();
      })
      .catch(function(){
        if (asked !== generation) return;
        pending = false;
        render();
        report('could not fetch the matching items');
      });
  }

  // Note text typed into a row whose editor has not loaded yet, by item id. A
  // draft stays until it lands in a row that is in the list, so a second reload
  // or a failed editor load does not lose it.
  var latent = new Map();

  function restore(row, draft){
    row.querySelector('.note-input').value = draft.text;
    var editor = row.querySelector('.note-toggle');
    if (editor) editor.checked = draft.editing;
    var tab = row.querySelector('.tg-radio-note');
    if (tab) tab.checked = draft.shown;
  }

  document.addEventListener('htmx:afterSwap', function(e){
    var row = e.target && e.target.closest && e.target.closest('.row');
    var draft = row && latent.get(row.dataset.id);
    if (!draft || !body.contains(row) || !row.querySelector('.note-input')) return;
    latent.delete(row.dataset.id);
    restore(row, draft);
  });

  // Swaps in the list as the server now renders it, along with the counts that
  // describe it. Note text typed but not applied is carried over by item id.
  function reloadList(){
    var mine = feedList.take();
    return fetchFeed().then(function(doc){
      if (!feedList.live(mine)) return;
      var nextPane = doc.getElementById('pane');
      var nextBody = nextPane && nextPane.querySelector('.pane__body');
      // No rows means the zero-state, which only a whole page renders.
      if (!nextBody || !nextBody.querySelector('.row')){
        window.location.reload();
        return;
      }
      rows().forEach(function(row){
        var note = row.querySelector('.note-input');
        if (!note || note.value === note.defaultValue) return;
        var editor = row.querySelector('.note-toggle');
        var tab = row.querySelector('.tg-radio-note');
        latent.set(row.dataset.id, {text: note.value, editing: !!(editor && editor.checked), shown: !!(tab && tab.checked)});
      });
      body.replaceChildren.apply(body, Array.prototype.map.call(nextBody.childNodes, function(node){
        return document.importNode(node, true);
      }));
      var present = new Set();
      var waiting = [];
      rows().forEach(function(row){
        var draft = latent.get(row.dataset.id);
        if (!draft) return;
        present.add(row.dataset.id);
        if (row.querySelector('.note-input')){
          latent.delete(row.dataset.id);
          restore(row, draft);
        } else waiting.push(row);
      });
      latent.forEach(function(draft, id){ if (!present.has(id)) latent.delete(id); });
      pane.dataset.matching = nextPane.dataset.matching;
      ['statTotal', 'statHigh', 'statAvg'].forEach(function(id){
        var cur = document.getElementById(id), next = doc.getElementById(id);
        if (cur && next) cur.textContent = next.textContent;
      });
      if (window.htmx) htmx.process(body);
      waiting.forEach(function(row){
        var tab = row.querySelector('.tg-radio-note');
        if (!tab) return;
        tab.checked = true;
        tab.dispatchEvent(new Event('change', {bubbles: true}));
      });
      feedSearch.apply();
      feedPager.sync(doc);
    });
  }

  // The pressed button is disabled while its request runs, which drops focus to
  // the page. It goes back to that button, or to the dock's next live one.
  function restoreFocus(pressed){
    var at = document.activeElement;
    if (at && at !== document.body && at !== pressed && !askEl.contains(at)) return;
    var next = [pressed, pageBtn, doneBtn].filter(function(btn){ return !btn.disabled; })[0];
    if (next) next.focus({preventScroll: true});
  }

  function apply(){
    if (!asking || inFlight || Date.now() - askedAt < SETTLE_MS) return;
    var action = asking.action;
    var pressed = dock.contains(document.activeElement) ? asking.from : null;
    var ids = Array.from(selected);
    var mine = ++request;
    var failed = false;
    var unlisted = false;
    inFlight = true;
    render();
    send('/items/bulk', {method: 'POST', body: new URLSearchParams({action: action, ids: ids.join(',')})})
      .then(function(){
        if (mine !== request) return;
        asking = null;
        selected.clear();
        snapshot = null;
        report('');
        render();
        return reloadList().catch(function(){ unlisted = true; });
      }, function(){
        failed = true;
      })
      .then(function(){
        if (mine !== request) return;
        inFlight = false;
        asking = null;
        var cleared = clearWanted;
        clearWanted = false;
        if (cleared) clearSelection();
        else render();
        if (failed) report(cleared ? 'action failed' : 'action failed, selection kept');
        else if (unlisted) report('applied, reload to update the list');
        if (pressed) restoreFocus(pressed);
      });
  }

  // Whether the selection holds items other than those on screen.
  function reachesBeyond(){
    var here = new Set();
    shownRows().forEach(function(row){
      unitIds(row).forEach(function(id){ here.add(id); });
    });
    return Array.from(selected).some(function(id){ return !here.has(id); });
  }

  // An unapplied note on a selected row goes with the row if the action drops it.
  function noteAtRisk(){
    return rows().some(function(row){
      var note = selected.has(row.dataset.id) && row.querySelector('.note-input');
      return !!note && note.value !== note.defaultValue;
    });
  }

  // No action runs on its own press: the dock turns to the question first.
  function ask(button){
    if (inFlight || stale || pending || !selected.size) return;
    asking = {action: button.getAttribute('data-bulk-action'), from: button};
    askedAt = Date.now();
    render();
    cancelBtn.focus({preventScroll: true});
  }

  // Closes the question unapplied. Only the dock is redrawn: during a click on
  // a row, writing the rows would undo the tick the browser is about to report.
  function dismiss(){
    if (!asking || inFlight) return;
    asking = null;
    report('');
    renderFaces();
  }

  function cancel(){
    if (!asking || inFlight) return;
    var from = asking.from;
    dismiss();
    from.focus({preventScroll: true});
  }

  if (toggleBtn) toggleBtn.addEventListener('click', function(){ setPicking(!picking); });

  dock.addEventListener('click', function(e){
    var btn = e.target.closest('button');
    if (!btn || btn.disabled) return;
    if (btn === doneBtn) setPicking(false);
    else if (btn === pageBtn) togglePage();
    else if (btn === allBtn) toggleAll();
    // The later clicks of a double click are not a decision of their own.
    else if (e.detail > 1) return;
    else if (btn === cancelBtn) cancel();
    else if (btn === applyBtn) apply();
    else if (btn.hasAttribute('data-bulk-action')) ask(btn);
  });
  // A click anywhere off the dock answers no, and still does what it was for.
  document.addEventListener('click', function(e){
    if (!dock.contains(e.target)) dismiss();
  }, true);
  // While the question is up, a press on the dock around its answers leaves
  // focus on them.
  dock.addEventListener('mousedown', function(e){
    if (asking && !e.target.closest('button')) e.preventDefault();
  });
  // Nor are the repeats of a held Enter.
  dock.addEventListener('keydown', function(e){
    if (e.key === 'Enter' && e.repeat && e.target.closest('button')) e.preventDefault();
  });

  document.addEventListener('change', function(e){
    var box = e.target.closest && e.target.closest('[data-bulk-check]');
    if (!box) return;
    // render puts the box back when the toggle is not taken.
    if (!picking || inFlight){ render(); return; }
    setUnit(box.closest('.row'), box.checked);
    snapshot = null;
    changed();
  });

  // The filters are about to load another page: nothing here may act on this one.
  function refiltered(){
    stale = true;
    clearSelection();
    render();
  }
  document.addEventListener('feed:refilter', refiltered);
  var filterForm = document.querySelector('.pane__filters');
  if (filterForm) filterForm.addEventListener('submit', refiltered);
  var searchInput = document.querySelector('[data-search-query]');
  if (searchInput) searchInput.addEventListener('input', clearSelection);
  document.addEventListener('click', function(e){
    if (e.target.closest('[data-search-clear]')) clearSelection();
  });
  // A row that left the view on its own action takes its place in the selection.
  document.addEventListener('feed:rowleft', function(e){
    var held = selected.delete(e.detail.id);
    if (held && snapshot !== null) snapshot = snapshot - 1 || null;
    // A pending "all" lookup stays wanted when the selection is as it was.
    if (!held && pending) return;
    changed();
  });

  function dialogOpen(){
    var welcome = document.getElementById('welcomeModal');
    if (welcome && !welcome.hidden) return true;
    return ['modal', 'modalTop'].some(function(id){
      var layer = document.getElementById(id);
      return !!(layer && layer.firstElementChild);
    });
  }
  // A menu the guided tour holds out does not close on Escape, so does not claim it.
  function railOpen(){
    var rail = document.getElementById('navRail');
    if (window.navrail && window.navrail.held()) return false;
    return !!rail && rail.classList.contains('open');
  }
  // modal.js and chrome.js close their dialog or side menu ahead of the listener
  // below, so whether the Escape belonged to one is noted on the way down.
  var overLayer = false;
  document.addEventListener('keydown', function(e){
    if (e.key === 'Escape') overLayer = dialogOpen() || railOpen();
  }, true);
  document.addEventListener('keydown', function(e){
    if (e.key !== 'Escape' || !picking || e.defaultPrevented || overLayer || dialogOpen()) return;
    e.preventDefault();
    if (asking) cancel();
    else setPicking(false);
  });

  // A page brought back from the browser's history cache keeps its old list and
  // counts: the selection is dropped and both are read again.
  window.addEventListener('pageshow', function(e){
    if (!e.persisted) return;
    request++;
    inFlight = false;
    clearWanted = false;
    stale = false;
    clearSelection();
    reloadList().then(render, function(){
      report('could not refresh the list, reload the page');
    });
  });

  new MutationObserver(render).observe(body, {childList: true, attributes: true, attributeFilter: ['class'], subtree: true});
  render();
})();

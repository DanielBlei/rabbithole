// Page chrome/main menu: the popmenu filters, the cursor switch and the
// left-edge side menu.

// The cursor switch at the head of the side menu. The prompt cursors are the
// chrome's one piece of constant motion, and constant motion in the corner of
// the eye is a reasonable thing to want gone — so off takes them away rather
// than only stilling them. The switch keeps a cursor of its own, so there is
// always something to press to bring them back.
// Stored like the other chrome prefs and applied pre-paint by fonts-preload.js.
(function(){
  var root = document.documentElement;
  function sync(){
    var off = root.getAttribute('data-blink') === 'off';
    document.querySelectorAll('[data-blink-toggle]').forEach(function(btn){
      btn.setAttribute('aria-label', off ? 'Show the cursors' : 'Hide the cursors');
      btn.setAttribute('aria-pressed', off ? 'true' : 'false');
    });
  }
  document.addEventListener('click', function(e){
    if (!e.target.closest('[data-blink-toggle]')) return;
    if (root.getAttribute('data-blink') === 'off'){
      root.removeAttribute('data-blink'); localStorage.removeItem('blink');
    } else {
      root.setAttribute('data-blink', 'off'); localStorage.setItem('blink', 'off');
    }
    sync();
  });
  sync();
})();

// Popmenus (<details class="popmenu">: the feed's Source/Tags/View/Sort, the
// Maze tag filter) close on a click outside or Escape. A <details> only
// toggles from its own summary, so without this an opened panel stays up
// until you click that summary again. Delegated on document, so menus htmx
// swaps in are covered too.
(function(){
  function closeAll(except){
    var closed = false;
    document.querySelectorAll('details.popmenu[open]').forEach(function(menu){
      if (menu === except) return;
      menu.open = false;
      closed = true;
    });
    return closed;
  }
  document.addEventListener('click', function(e){
    // The clicked menu stays open — chips inside it are the point, and its
    // own summary already toggles. Any other open menu closes, so two can't
    // overlap.
    closeAll(e.target.closest('details.popmenu'));
  });
  document.addEventListener('keydown', function(e){
    // Escape that closed a menu has done its job: modal.js skips a
    // defaultPrevented one, so it doesn't also dismiss the dialog the menu is in.
    if (e.key === 'Escape' && closeAll(null)) e.preventDefault();
  });
})();

// Side menu, in two modes.
//
// Kept open (the default): the column stays out and nothing dismisses it but
// the chevron inside it. Summoned: it is off-screen; hovering the left-edge hot
// zone slides it out and leaving puts it back, while the 3-line tab or the
// chevron keeps it out for good. The page holds still either way — the menu
// lies over it, never pushes it. The choice lives in localStorage and is
// applied pre-paint by fonts-preload.js.
//
// The page never moves for the menu, so below the width where the menu would
// lie on top of the content the CSS forces the summoned behaviour whatever the
// stored choice is — "kept open" here has to agree with that threshold, not
// only with the attribute.
(function(){
  var rail = document.getElementById('navRail');
  var hot = document.getElementById('navHot');
  if (!rail || !hot) return;
  var root = document.documentElement;
  var wide = window.matchMedia('(min-width:1680px)');

  function isDocked(){ return wide.matches && !root.hasAttribute('data-rail'); }

  // The tab is re-rendered out of band, so it is looked up each time.
  function setExpanded(on){
    var t = document.getElementById('navTab');
    if (t) t.setAttribute('aria-expanded', on ? 'true' : 'false');
  }

  var closeT = null, openT = null;
  function stopTimers(){
    clearTimeout(closeT); clearTimeout(openT);
    closeT = null; openT = null;
  }
  function open(){
    stopTimers();
    rail.classList.add('open');
    document.body.classList.add('nav-open');
    setExpanded(true);
  }
  function closeNow(){
    stopTimers();
    rail.classList.remove('open');
    document.body.classList.remove('nav-open');
    setExpanded(false);
  }
  // A guided tour holds the menu out while it points at it.
  var held = false;
  function closeSoon(){
    if (isDocked() || held) return;
    clearTimeout(closeT);
    closeT = setTimeout(closeNow, 240);
  }
  // The hot zone spans the empty gutter beside the content, so opening the
  // instant it is touched means the menu flies out at anything crossing the
  // left of the window on its way past. A short dwell asks for intent. The tab
  // and the open rail stay immediate.
  // Arms once and stays armed: the tab's hover comes in on mouseover, which
  // re-fires on every move inside it, and re-arming each time would mean the
  // dwell never elapsed and the menu never came out.
  function openSoon(){
    if (isDocked() || openT) return;
    openT = setTimeout(open, 110);
  }
  function cancelOpen(){ clearTimeout(openT); openT = null; }

  function setDocked(docked){
    if (docked){ root.removeAttribute('data-rail'); localStorage.removeItem('rail'); }
    else { root.setAttribute('data-rail', 'off'); localStorage.setItem('rail', 'off'); }
    // Docking makes the temporary reveal meaningless, and undocking must not
    // leave the column stranded on screen with the page already closed up.
    closeNow();
    if (held && !isDocked()) open();
    syncPin();
  }
  function syncPin(){
    var pin = rail.querySelector('[data-rail-toggle]');
    if (pin) pin.setAttribute('aria-label', isDocked() ? 'Hide the menu' : 'Keep the menu open');
  }

  hot.addEventListener('mouseenter', openSoon);
  hot.addEventListener('mouseleave', cancelOpen);
  // The tab stands above the hot zone — it has to, or the zone would cover it
  // and swallow its clicks — so hovering it no longer reaches the zone
  // underneath and has to summon the menu itself. Delegated, because ingest
  // responses re-render the tab out-of-band and a bound listener would go with
  // the old element. relatedTarget filters the moves between its own lines,
  // which are leaving the <span>, not the tab.
  // mouseover on document means every element the pointer crosses anywhere on
  // the page, so both handlers drop out on the coordinate first: the tab is
  // ~30px of the left edge and nothing past that can be it.
  var TAB_REACH = 48;
  document.addEventListener('mouseover', function(e){
    if (e.clientX > TAB_REACH) return;
    if (e.target.closest('#navTab')) openSoon();
  });
  document.addEventListener('mouseout', function(e){
    if (e.clientX > TAB_REACH) return;
    if (!e.target.closest('#navTab')) return;
    var to = e.relatedTarget;
    if (to && to.closest && to.closest('#navTab')) return;
    cancelOpen();
  });
  rail.addEventListener('mouseenter', function(){ if (!isDocked()) open(); });
  rail.addEventListener('mouseleave', closeSoon);
  rail.addEventListener('click', function(e){
    // Docked, picking a page is just navigation — there is nothing to put away.
    if (e.target.closest('.navrail__item') && !isDocked() && !held) closeNow();
  });
  document.addEventListener('click', function(e){
    if (e.target.closest('[data-rail-toggle]')){ setDocked(!isDocked()); return; }
    // The tab only exists while collapsed, and clicking it pins the menu back.
    // Below the docking width a tap has no hover to lean on, so it opens the menu.
    if (e.target.closest('#navTab')){
      if (wide.matches) setDocked(true); else open();
      return;
    }
    if (!isDocked() && !held && rail.classList.contains('open') && !rail.contains(e.target)) closeNow();
  });
  document.addEventListener('keydown', function(e){
    if (e.key === 'Escape' && !isDocked() && !held) closeNow();
  });
  // Crossing the width threshold changes which mode is in force, so the
  // temporary reveal must not survive the crossing.
  wide.addEventListener('change', function(){
    closeNow();
    if (held && !isDocked()) open();
    syncPin();
  });
  syncPin();

  // Whether the menu is part of the frame right now, for anything that has to
  // agree with it. static/js/feed.js asks before putting up the first-run hint,
  // which points at a tab that docking takes away.
  function hold(on){
    held = !!on;
    if (held) { if (!isDocked()) open(); }
    else if (!isDocked()) closeNow();
  }
  window.navrail = { docked: isDocked, hold: hold, held: function(){ return held; } };
})();

/* Issue #40 categorisation mockups — shared interactions.
 *
 * No dependencies, no network, no build step. Everything here is presentation:
 * the visibility control maps the three legal display states onto the two real
 * config booleans, and the row controls only toggle local classes. Nothing is
 * persisted beyond the current browser tab (sessionStorage, best-effort).
 */
(function () {
  'use strict';

  var ROOT = document.documentElement;
  var STATUS = document.getElementById('mock-status');
  var STORAGE_KEY = 'rabbithole.issue40.visibility';
  var STATES = ['hidden', 'keywords', 'both'];
  var LABELS = {
    hidden: 'Classification hidden.',
    keywords: 'Showing keywords only. Assumptions are hidden.',
    both: 'Showing keywords and inferred assumptions.'
  };

  function announce(message) {
    if (STATUS) {
      STATUS.textContent = '';
      // Re-setting the same string does not fire a second announcement in some
      // screen readers; the empty write above gives it a transition.
      window.setTimeout(function () { STATUS.textContent = message; }, 30);
    }
  }

  function remember(value) {
    try { window.sessionStorage.setItem(STORAGE_KEY, value); } catch (err) { /* private mode */ }
  }

  function recall() {
    try {
      var saved = window.sessionStorage.getItem(STORAGE_KEY);
      return STATES.indexOf(saved) >= 0 ? saved : '';
    } catch (err) {
      return '';
    }
  }

  function legal(value) {
    return STATES.indexOf(value) >= 0 ? value : 'both';
  }

  function setVisibility(value, notify) {
    value = legal(value);
    ROOT.setAttribute('data-visibility', value);

    // The two booleans the control actually emits. `both` cannot be reached
    // without `show_keywords`, which is the server-side rule this mockup is
    // illustrating.
    var showKeywords = value !== 'hidden';
    var showAssumptions = value === 'both';

    Array.prototype.forEach.call(document.querySelectorAll('[data-tags]'), function (block) {
      block.hidden = value === 'hidden';

      Array.prototype.forEach.call(
        block.querySelectorAll('[data-kind="assumption"], [data-assumption-group], [data-assumption-count]'),
        function (node) { node.hidden = !showAssumptions; }
      );

      Array.prototype.forEach.call(
        block.querySelectorAll('[data-fact-count]'),
        function (node) { node.hidden = value === 'hidden'; }
      );
    });

    Array.prototype.forEach.call(document.querySelectorAll('[data-visibility-off]'), function (node) {
      node.hidden = value !== 'hidden';
    });

    Array.prototype.forEach.call(document.querySelectorAll('input[data-visibility]'), function (input) {
      input.checked = input.value === value;
    });

    Array.prototype.forEach.call(document.querySelectorAll('[data-show-keywords]'), function (node) {
      node.textContent = String(showKeywords);
      node.setAttribute('data-off', String(!showKeywords));
    });
    Array.prototype.forEach.call(document.querySelectorAll('[data-show-assumptions]'), function (node) {
      node.textContent = String(showAssumptions);
      node.setAttribute('data-off', String(!showAssumptions));
    });

    var caption = document.querySelector('[data-visibility-caption]');
    if (caption) {
      caption.textContent = LABELS[value];
    }

    if (notify) {
      remember(value);
      announce(LABELS[value]);
    }
  }

  Array.prototype.forEach.call(document.querySelectorAll('input[data-visibility]'), function (input) {
    input.addEventListener('change', function () {
      if (input.checked) { setVisibility(input.value, true); }
    });
  });

  Array.prototype.forEach.call(document.querySelectorAll('[data-reset-visibility]'), function (button) {
    button.addEventListener('click', function () {
      setVisibility('both', true);
    });
  });

  // Restore the last choice made in this tab, so opening a variant after the
  // index keeps the comparison state. A fresh tab starts on `both`.
  setVisibility(recall() || ROOT.getAttribute('data-visibility') || 'both', false);

  // ── Row actions ──────────────────────────────────────────────────────────
  function rowOf(node) {
    return node.closest ? node.closest('.row') : null;
  }

  Array.prototype.forEach.call(document.querySelectorAll('[data-mock-toggle]'), function (button) {
    button.addEventListener('click', function () {
      var row = rowOf(button);
      if (!row) { return; }
      var action = button.getAttribute('data-mock-toggle');
      var pressed = button.getAttribute('aria-pressed') === 'true';
      button.setAttribute('aria-pressed', String(!pressed));

      if (action === 'seen') {
        row.classList.toggle('is-seen', !pressed);
        button.title = pressed ? 'Mark as seen' : 'Mark unseen';
        button.setAttribute('aria-label', pressed ? 'Mark as seen' : 'Mark unseen');
        announce(pressed ? 'Marked unseen.' : 'Marked as seen.');
      } else if (action === 'hide') {
        row.classList.toggle('is-hidden', !pressed);
        button.title = pressed ? 'Hide this item' : 'Unhide';
        button.setAttribute('aria-label', pressed ? 'Hide this item' : 'Unhide');
        announce(pressed ? 'Item unhidden.' : 'Item hidden.');
      } else if (action === 'bookmark') {
        button.classList.toggle('is-saved', !pressed);
        button.setAttribute('aria-label', pressed ? 'Bookmark to read later' : 'Remove bookmark');
        button.title = pressed ? 'Bookmark to read later' : 'Saved — click to remove';
        announce(pressed ? 'Bookmark removed.' : 'Saved for later.');
      }
    });
  });

  // Article links are deliberately inert: these are mockups, and a dead
  // external navigation would hide the specimen the reviewer is judging.
  Array.prototype.forEach.call(document.querySelectorAll('[data-mock-link]'), function (link) {
    link.addEventListener('click', function (event) {
      event.preventDefault();
      announce('Mockup only — article links are disabled.');
    });
  });
})();

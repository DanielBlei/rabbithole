// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// Runs the shipped tour-load.js against a minimal fake DOM: the held first
// click, a failed script request and a page restored from the bfcache.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const source = readFileSync(fileURLToPath(new URL('../static/js/tour-load.js', import.meta.url)), 'utf8');

function boot({ modal = false, saved = null } = {}) {
  const scripts = [];
  const clickListeners = new Set();
  const winListeners = {};
  const starter = { clicked: 0, click() { this.clicked++; } };
  const document = {
    getElementById: (id) => (id === 'welcomeModal' && modal ? {} : null),
    addEventListener: (type, fn) => { if (type === 'click') clickListeners.add(fn); },
    removeEventListener: (type, fn) => { if (type === 'click') clickListeners.delete(fn); },
    createElement: () => ({ removed: false, remove() { this.removed = true; } }),
    head: { appendChild: (s) => scripts.push(s) },
  };
  const env = {
    document,
    sessionStorage: { getItem: () => saved },
    window: { addEventListener: (type, fn) => { winListeners[type] = fn; } },
  };
  vm.runInNewContext(source, env);
  const click = () => {
    const ev = {
      target: { closest: () => starter },
      prevented: false,
      preventDefault() { this.prevented = true; },
      stopImmediatePropagation() {},
    };
    for (const fn of [...clickListeners]) fn(ev);
    return ev;
  };
  return { scripts, clickListeners, winListeners, starter, click, env };
}

test('first start click loads tour.js once and replays after load', () => {
  const t = boot();
  const ev = t.click();
  assert.ok(ev.prevented);
  assert.equal(t.scripts.length, 1);
  assert.equal(t.clickListeners.size, 0);
  t.scripts[0].onload();
  assert.equal(t.starter.clicked, 1);
});

test('a failed request restores the click listener and the next click retries', () => {
  const t = boot();
  t.click();
  t.scripts[0].onerror();
  assert.ok(t.scripts[0].removed);
  assert.equal(t.clickListeners.size, 1);
  t.click();
  assert.equal(t.scripts.length, 2);
});

test('a saved tour or the welcome popup loads at once', () => {
  assert.equal(boot({ saved: '{}' }).scripts.length, 1);
  assert.equal(boot({ modal: true }).scripts.length, 1);
});

test('a persisted pageshow rechecks the saved state, once', () => {
  const t = boot();
  assert.equal(t.scripts.length, 0);
  t.env.sessionStorage.getItem = () => '{}';
  t.winListeners.pageshow({ persisted: false });
  assert.equal(t.scripts.length, 0);
  t.winListeners.pageshow({ persisted: true });
  assert.equal(t.scripts.length, 1);
  t.winListeners.pageshow({ persisted: true });
  assert.equal(t.scripts.length, 1);
});

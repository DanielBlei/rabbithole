// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// These tests run the shipped bulk.js against a deliberately small DOM. They
// cover the behaviour the markup tests cannot see: select mode, story units,
// "all", the confirm view, the list reload, Escape, failures and redirects.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const read = (path) => readFileSync(fileURLToPath(new URL(path, import.meta.url)), 'utf8');
const bulkSource = read('../static/js/bulk.js');
const feedSource = read('../static/js/feed.js');
const chromeSource = read('../static/js/chrome.js');
const rowTemplate = read('../templates/partials/row.html');
const styles = read('../static/style.css');

// feed.js as a whole needs a far larger DOM, so a test runs the part it covers.
function slice(source, from, to) {
  const start = source.indexOf(from);
  const end = to ? source.indexOf(to) : source.length;
  assert.ok(start >= 0 && end > start, `no section starting ${from}`);
  return source.slice(start, end);
}
const filterSource = slice(feedSource, 'var rangeSubmit;', "// The score band's two thumbs");
const listSource = slice(feedSource, 'var feedList', '(function(){\n  // After a seen/hide mutation');
const leaveSource = slice(feedSource, '(function(){\n  // After a seen/hide mutation');

class FakeClassList {
  constructor(element) {
    this.element = element;
    this.names = new Set();
  }

  replace(value) {
    this.names = new Set(String(value).split(/\s+/).filter(Boolean));
    this.element.attributes.set('class', this.toString());
  }

  contains(name) {
    return this.names.has(name);
  }

  add(...names) {
    names.forEach((name) => this.names.add(name));
    this.element.attributes.set('class', this.toString());
  }

  remove(...names) {
    names.forEach((name) => this.names.delete(name));
    this.element.attributes.set('class', this.toString());
  }

  toggle(name, force) {
    const on = force === undefined ? !this.contains(name) : Boolean(force);
    if (on) this.add(name);
    else this.remove(name);
    return on;
  }

  toString() {
    return [...this.names].join(' ');
  }
}

class FakeEvent {
  constructor(type, init = {}) {
    Object.assign(this, init);
    this.type = type;
    this.bubbles = Boolean(init.bubbles);
    this.cancelable = Boolean(init.cancelable);
    this.defaultPrevented = false;
    this.target = null;
    this.currentTarget = null;
    this.stopped = false;
  }

  preventDefault() {
    if (this.cancelable) this.defaultPrevented = true;
  }

  stopPropagation() {
    this.stopped = true;
  }
}

class FakeCustomEvent extends FakeEvent {
  constructor(type, init = {}) {
    super(type, init);
    this.detail = init.detail;
  }
}

class EventTarget {
  constructor() {
    this.listeners = new Map();
    this.captures = new Map();
  }

  addEventListener(type, listener, capture = false) {
    const into = capture ? this.captures : this.listeners;
    if (!into.has(type)) into.set(type, []);
    into.get(type).push(listener);
  }

  dispatchEvent(event) {
    if (!event.target) event.target = this;
    const path = [];
    for (let node = this; node; node = node.parentNode) path.push(node);
    const run = (node, from) => {
      for (const listener of [...((node[from] && node[from].get(event.type)) || [])]) {
        listener.call(node, event);
      }
    };
    for (const node of [...path].reverse()) run(node, 'captures');
    for (const node of path) {
      run(node, 'listeners');
      if (!event.bubbles || event.stopped) break;
    }
    return !event.defaultPrevented;
  }
}

function camelDataset(name) {
  return name.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
}

class FakeElement extends EventTarget {
  constructor(document, tagName) {
    super();
    this.ownerDocument = document;
    this.tagName = tagName.toUpperCase();
    this.parentNode = null;
    this.children = [];
    this.attributes = new Map();
    this.classList = new FakeClassList(this);
    this.dataset = {};
    this.style = {};
    this.textContent = '';
    this.hidden = false;
    this.checked = false;
    this.disabled = false;
    this.value = '';
    this.defaultValue = '';
  }

  setAttribute(name, value = '') {
    name = String(name).toLowerCase();
    value = String(value);
    this.attributes.set(name, value);
    if (name === 'class') this.classList.replace(value);
    else if (name === 'id') this.id = value;
    else if (name === 'hidden') this.hidden = true;
    else if (name === 'value') this.value = this.defaultValue = value;
    else if (name.startsWith('data-')) this.dataset[camelDataset(name)] = value;
  }

  getAttribute(name) {
    const key = String(name).toLowerCase();
    return this.attributes.has(key) ? this.attributes.get(key) : null;
  }

  hasAttribute(name) {
    return this.attributes.has(String(name).toLowerCase());
  }

  toggleAttribute(name, force) {
    if (force) this.attributes.set(name, '');
    else this.attributes.delete(name);
  }

  append(...nodes) {
    for (const node of nodes) {
      node.parentNode = this;
      this.children.push(node);
    }
  }

  insertBefore(node, before) {
    if (node.parentNode) node.remove();
    node.parentNode = this;
    const at = before ? this.children.indexOf(before) : -1;
    if (at < 0) this.children.push(node);
    else this.children.splice(at, 0, node);
  }

  get nextSibling() {
    const siblings = this.parentNode && this.parentNode.children;
    return (siblings && siblings[siblings.indexOf(this) + 1]) || null;
  }

  get childNodes() {
    return this.children;
  }

  get firstElementChild() {
    return this.children[0] || null;
  }

  replaceChildren(...nodes) {
    for (const child of this.children) child.parentNode = null;
    this.children = [];
    this.append(...nodes);
  }

  contains(node) {
    for (; node; node = node.parentNode) if (node === this) return true;
    return false;
  }

  remove() {
    const siblings = this.parentNode.children;
    siblings.splice(siblings.indexOf(this), 1);
    this.parentNode = null;
  }

  focus() {
    this.ownerDocument.activeElement = this;
  }

  click() {
    if (!this.disabled) this.dispatchEvent(new FakeEvent('click', { bubbles: true, cancelable: true }));
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }

  querySelectorAll(selector) {
    const found = [];
    const visit = (node) => {
      for (const child of node.children) {
        if (matchesSelector(child, selector)) found.push(child);
        visit(child);
      }
    };
    visit(this);
    return found;
  }

  closest(selector) {
    let node = this;
    while (node) {
      if (node instanceof FakeElement && matchesSelector(node, selector)) return node;
      node = node.parentNode;
    }
    return null;
  }
}

function classHas(element, name) {
  return element.classList.contains(name);
}

function matchesPart(element, part) {
  let rest = part;
  const tag = rest.match(/^[a-zA-Z][\w-]*/);
  if (tag) {
    if (element.tagName !== tag[0].toUpperCase()) return false;
    rest = rest.slice(tag[0].length);
  }
  while (rest) {
    if (rest[0] === '#') {
      const m = rest.match(/^#([\w-]+)/);
      if (!m || element.id !== m[1]) return false;
      rest = rest.slice(m[0].length);
      continue;
    }
    if (rest[0] === '.') {
      const m = rest.match(/^\.([\w-]+)/);
      if (!m || !classHas(element, m[1])) return false;
      rest = rest.slice(m[0].length);
      continue;
    }
    if (rest[0] === '[') {
      const end = rest.indexOf(']');
      if (end < 0) return false;
      const m = rest.slice(1, end).match(/^([^\s=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\]]*)))?$/);
      if (!m) return false;
      const wanted = m[2] ?? m[3] ?? m[4];
      if (!element.attributes.has(m[1])) return false;
      if (wanted !== undefined && element.attributes.get(m[1]) !== wanted) return false;
      rest = rest.slice(end + 1);
      continue;
    }
    return false;
  }
  return true;
}

function matchesSelector(element, selector) {
  return selector.split(',').some((group) => {
    const parts = group.trim().split(/\s+/).filter(Boolean);
    if (!parts.length || !matchesPart(element, parts[parts.length - 1])) return false;
    let at = parts.length - 2;
    let node = element.parentNode;
    while (at >= 0) {
      while (node && !(node instanceof FakeElement && matchesPart(node, parts[at]))) node = node.parentNode;
      if (!node) return false;
      at--;
      node = node.parentNode;
    }
    return true;
  });
}

class FakeDocument extends EventTarget {
  constructor() {
    super();
    this.parentNode = null;
    this.body = new FakeElement(this, 'body');
    this.body.parentNode = this;
    this.activeElement = this.body;
    this.observers = [];
  }

  createElement(tagName) {
    return new FakeElement(this, tagName);
  }

  importNode(node) {
    const copy = this.createElement(node.tagName);
    for (const [name, value] of node.attributes) copy.setAttribute(name, value);
    copy.textContent = node.textContent;
    copy.value = node.value;
    copy.defaultValue = node.defaultValue;
    copy.append(...node.children.map((child) => this.importNode(child)));
    return copy;
  }

  getElementById(id) {
    return this.querySelector(`#${id}`);
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }

  querySelectorAll(selector) {
    const found = [];
    const visit = (node) => {
      if (matchesSelector(node, selector)) found.push(node);
      for (const child of node.children) visit(child);
    };
    visit(this.body);
    return found;
  }

  flushMutations() {
    for (const observer of this.observers) observer([]);
  }
}

function element(document, tag, attributes = {}, children = []) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  node.append(...children);
  return node;
}

function makeRow(document, spec) {
  const el = (tag, attributes, children) => element(document, tag, attributes, children);
  const row = el('div', { class: 'row', 'data-id': spec.id }, [
    el('input', { type: 'checkbox', class: 'row__check', 'data-bulk-check': '', value: spec.id }),
    el('div', { class: 'line1' }),
    el('div', { class: 'toggles' }, [
      el('input', { type: 'radio', class: 'tg-radio-note' }),
      ...(spec.lazy ? [] : [
        el('input', { type: 'checkbox', class: 'note-toggle' }),
        el('textarea', { class: 'note-input', value: spec.note || '' }),
      ]),
    ]),
    el('button', { type: 'button', class: 'bookmark' }),
  ]);
  if (!spec.members) return row;
  return el('div', { class: 'story-group' }, [
    row,
    el('details', { class: 'story-group__more' }, [
      el('ul', { class: 'story-group__list' },
        spec.members.map((id) => el('li', { 'data-id': id }, [el('a', { href: `/${id}` })]))),
    ]),
  ]);
}

function buildDOM(rowSpecs = [{ id: 'a' }], { matching = rowSpecs.length, submitted = '' } = {}) {
  const document = new FakeDocument();
  const el = (tag, attributes, children) => element(document, tag, attributes, children);
  const search = el('input', { 'data-search-query': '', 'data-search-submitted': submitted, value: submitted });
  const clear = el('button', { 'data-search-clear': '' });
  const form = el('form', { class: 'pane__filters' }, [search, clear]);
  const toggle = el('button', { 'data-bulk-toggle': '', 'aria-pressed': 'false' });
  const rows = {};
  const body = el('div', { class: 'pane__body' }, rowSpecs.map((spec) => {
    const unit = makeRow(document, spec);
    rows[spec.id] = spec.members ? unit.children[0] : unit;
    return unit;
  }));
  const none = el('span', { 'data-bulk-none': '' });
  const count = el('span', { 'data-bulk-count': '', hidden: '' });
  const pageN = el('span', { 'data-bulk-page-n': '' });
  const allN = el('span', { 'data-bulk-all-n': '' });
  const page = el('button', { 'data-bulk-page': '' }, [pageN]);
  const all = el('button', { 'data-bulk-all': '' }, [allN]);
  const actions = {};
  for (const name of ['bookmark', 'seen', 'hide', 'unhide']) {
    actions[name] = el('button', { 'data-bulk-action': name });
  }
  const status = el('span', { 'data-bulk-status': '', role: 'status' });
  const done = el('button', { 'data-bulk-done': '' });
  const controls = el('div', { 'data-bulk-controls': '' }, [none, count, page, all, ...Object.values(actions), done]);
  const question = el('span', { 'data-bulk-q': '' });
  const questionMinimal = el('span', { 'data-bulk-q-minimal': '' });
  const beyond = el('span', { 'data-bulk-beyond': '', hidden: '' });
  const loses = el('span', { 'data-bulk-loses': '', hidden: '' });
  const cancel = el('button', { 'data-bulk-cancel': '' });
  const apply = el('button', { 'data-bulk-apply': '' });
  const ask = el('div', { 'data-bulk-ask': '', inert: '' }, [question, questionMinimal, beyond, loses, cancel, apply]);
  const dock = el('div', { 'data-bulk-dock': '', hidden: '' }, [status, controls, ask]);
  const pane = el('section', { class: 'pane', id: 'pane', 'data-matching': String(matching) },
    [form, toggle, body, dock]);
  const stats = ['statTotal', 'statHigh', 'statAvg'].map((id) => el('div', { id }));
  const modal = el('div', { id: 'modal' });
  const rail = el('nav', { id: 'navRail' });
  document.body.append(...stats, pane, modal, rail);
  return { document, pane, form, search, clear, toggle, body, rows, none, count, page, pageN, all, allN,
    actions, status, done, dock, controls, ask, question, questionMinimal, beyond, loses, cancel, apply,
    stats, modal, rail };
}

function responseHeaders(headers) {
  const lower = Object.fromEntries(Object.entries(headers).map(([name, value]) => [name.toLowerCase(), value]));
  return { get: (name) => lower[String(name).toLowerCase()] || null };
}

function fetchQueue() {
  const calls = [];
  const pending = [];
  function fetch(url, init) {
    calls.push({ url, init });
    return new Promise((resolve, reject) => pending.push({ resolve, reject }));
  }
  function respond(index, json = {}, { status = 200, headers = {} } = {}) {
    pending[index].resolve({
      ok: status >= 200 && status < 300,
      status,
      headers: responseHeaders(headers),
      json: async () => json,
    });
  }
  function fail(index) {
    pending[index].reject(new Error('offline'));
  }
  return { fetch, calls, respond, fail };
}

// loadBulk runs the script with stand-ins for what feed.js defines. `next` is
// the DOM the server would render on the reload after an action.
function loadBulk(dom, { before } = {}) {
  const queue = fetchQueue();
  const seen = { feed: 0, search: 0, pager: 0, processed: 0, reloads: 0, ended: 0, timers: new Map() };
  const state = { next: dom, now: 0 };
  let timer = 0;
  const window = Object.assign(new EventTarget(), {
    location: { href: 'http://app.test/feed?q=1', search: '?q=1', reload: () => { seen.reloads++; } },
    htmx: { process: () => { seen.processed++; } },
  });
  dom.document.addEventListener('feed:selectend', () => { seen.ended++; });
  if (before) before(dom);
  const context = {
    document: dom.document,
    window,
    htmx: window.htmx,
    fetch: queue.fetch,
    fetchFeed: async () => { seen.feed++; return state.next.document; },
    feedSearch: { apply: () => { seen.search++; } },
    feedPager: { sync: () => { seen.pager++; } },
    CustomEvent: FakeCustomEvent,
    Event: FakeEvent,
    Date: { now: () => state.now },
    URLSearchParams,
    MutationObserver: class {
      constructor(callback) { this.callback = callback; }
      observe() { dom.document.observers.push(this.callback); }
    },
    setTimeout: (fn) => { seen.timers.set(++timer, fn); return timer; },
    clearTimeout: (id) => { seen.timers.delete(id); },
  };
  vm.createContext(context);
  vm.runInContext(listSource, context, { filename: 'feed.js' });
  vm.runInContext(bulkSource, context, { filename: 'bulk.js' });
  const expire = () => { for (const [id, fn] of [...seen.timers]) { seen.timers.delete(id); fn(); } };
  const wait = (ms = 500) => { state.now += ms; };
  // Presses an action and, once the question has settled, answers apply.
  const run = (action) => { dom.actions[action].click(); wait(); dom.apply.click(); };
  return { window, queue, seen, state, expire, wait, run, context };
}

function tick() {
  return new Promise((resolve) => setImmediate(resolve));
}

function fire(target, type) {
  target.dispatchEvent(new FakeEvent(type, { bubbles: true, cancelable: true }));
}

function click(node, init = {}) {
  node.dispatchEvent(new FakeEvent('click', { bubbles: true, cancelable: true, ...init }));
}

function check(row, checked = true) {
  const box = row.querySelector('[data-bulk-check]');
  box.checked = checked;
  fire(box, 'change');
}

function escape(dom, { prevented = false } = {}) {
  const event = new FakeEvent('keydown', { bubbles: true, cancelable: true, key: 'Escape' });
  if (prevented) event.preventDefault();
  dom.document.dispatchEvent(event);
  return event;
}

const boxOf = (row) => row.querySelector('[data-bulk-check]');
const pressed = (node) => node.getAttribute('aria-pressed');
const asking = (dom) => dom.dock.classList.contains('is-asking');

// started returns a loaded page already in select mode.
function started(specs, options) {
  const dom = buildDOM(specs, options);
  const app = loadBulk(dom);
  dom.toggle.click();
  return { dom, ...app };
}

test('select mode pauses everything on a row but its checkbox, and the story links', () => {
  const dom = buildDOM([{ id: 'a', members: ['m'] }]);
  const { seen } = loadBulk(dom);
  const link = dom.body.querySelector('.story-group__list a');
  const rest = dom.rows.a.children.slice(1);

  assert.equal(dom.dock.hidden, true);
  assert.equal(link.hasAttribute('inert'), false);

  dom.toggle.click();
  assert.equal(dom.dock.hidden, false);
  assert.equal(pressed(dom.toggle), 'true');
  assert.equal(dom.pane.classList.contains('is-picking'), true);
  assert.equal(boxOf(dom.rows.a).hasAttribute('inert'), false);
  assert.ok(rest.every((child) => child.hasAttribute('inert')));
  assert.equal(link.hasAttribute('inert'), true);
  assert.equal(dom.body.querySelector('details').hasAttribute('inert'), false);
  assert.equal(dom.none.hidden, false);
  assert.ok(Object.values(dom.actions).every((button) => button.disabled));

  dom.done.focus();
  dom.done.click();
  assert.equal(dom.dock.hidden, true);
  assert.equal(pressed(dom.toggle), 'false');
  assert.ok(rest.every((child) => !child.hasAttribute('inert')));
  assert.equal(dom.document.activeElement, dom.toggle);
  assert.equal(seen.ended, 1);
});

test('a tick outside select mode does not take', () => {
  const dom = buildDOM();
  loadBulk(dom);
  check(dom.rows.a);
  assert.equal(boxOf(dom.rows.a).checked, false);
});

test('a story lead selects its folded items, and page toggles the units shown', () => {
  const { dom } = started([{ id: 'a', members: ['m', 'n'] }, { id: 'b' }, { id: 'c' }]);
  dom.rows.c.classList.add('row--filtered');
  dom.document.flushMutations();
  assert.equal(dom.pageN.textContent, '2');

  check(dom.rows.a);
  assert.equal(dom.count.textContent, '3 selected');
  assert.equal(dom.none.hidden, true);
  assert.equal(pressed(dom.page), 'false');

  dom.page.click();
  assert.equal(dom.count.textContent, '4 selected');
  assert.equal(pressed(dom.page), 'true');
  assert.equal(boxOf(dom.rows.c).checked, false);

  dom.page.click();
  assert.equal(dom.count.hidden, true);
  assert.equal(dom.none.hidden, false);
});

test('the selection survives the search preview and is cleared by filtering and searching', async (t) => {
  const cases = {
    'filter change': (dom) => fire(dom.document, 'feed:refilter'),
    'filter submit': (dom) => fire(dom.form, 'submit'),
    'search typing': (dom) => fire(dom.search, 'input'),
    'search clear': (dom) => dom.clear.click(),
  };
  for (const [name, act] of Object.entries(cases)) {
    await t.test(name, () => {
      const { dom } = started([{ id: 'a' }, { id: 'b' }]);
      check(dom.rows.a);
      dom.rows.a.classList.add('row--filtered');
      dom.document.flushMutations();
      assert.equal(dom.count.textContent, '1 selected');
      act(dom);
      assert.equal(dom.count.hidden, true);
      assert.equal(boxOf(dom.rows.a).checked, false);
    });
  }
});

test('all selects every match, shows the snapshot, and clears on a second click', async () => {
  const { dom, queue } = started([{ id: 'a' }], { matching: 240 });
  assert.equal(dom.allN.textContent, '240');

  dom.all.click();
  assert.equal(queue.calls[0].url, '/items/matching?q=1');
  assert.equal(queue.calls[0].init.headers['HX-Request'], 'true');
  assert.equal(queue.calls[0].init.headers['HX-Current-URL'], 'http://app.test/feed?q=1');
  queue.respond(0, { ids: ['a', 'x', 'y'] });
  await tick();
  assert.equal(dom.count.textContent, '3 selected');
  assert.equal(dom.allN.textContent, '3');
  assert.equal(pressed(dom.all), 'true');
  assert.equal(boxOf(dom.rows.a).checked, true);

  dom.all.click();
  assert.equal(dom.count.hidden, true);
  assert.equal(dom.allN.textContent, '240');
  assert.equal(queue.calls.length, 1);
});

test('a reply to all that the selection has moved past is dropped', async () => {
  const { dom, queue } = started([{ id: 'a' }, { id: 'b' }]);
  dom.all.click();
  check(dom.rows.b);
  queue.respond(0, { ids: ['a', 'b'] });
  await tick();
  assert.equal(dom.count.textContent, '1 selected');
  assert.equal(pressed(dom.all), 'false');
});

test('all waits for a typed search to be submitted', () => {
  const { dom } = started([{ id: 'a' }], { submitted: 'go' });
  assert.equal(dom.all.disabled, false);
  dom.search.value = 'rust';
  fire(dom.search, 'input');
  assert.equal(dom.all.disabled, true);
});

test('a failed lookup is announced in the dock', async () => {
  const { dom, queue } = started([{ id: 'a' }]);
  dom.all.click();
  queue.fail(0);
  await tick();
  assert.equal(dom.status.textContent, 'could not fetch the matching items');
});

test('an action posts once, holds toggles, and reloads the list in place', async () => {
  const { dom, queue, seen, state, run } = started([{ id: 'a', note: 'saved' }, { id: 'b' }]);
  state.next = buildDOM([{ id: 'a', note: 'saved' }, { id: 'c' }], { matching: 7 });
  state.next.stats.forEach((tile, i) => { tile.textContent = `n${i}`; });
  dom.rows.a.querySelector('.note-input').value = 'half typed';
  dom.rows.a.querySelector('.note-toggle').checked = true;
  dom.rows.a.querySelector('.tg-radio-note').checked = true;

  dom.page.click();
  run('seen');
  dom.apply.click();
  dom.cancel.click();
  dom.actions.seen.click();
  assert.equal(queue.calls.length, 1);
  assert.equal(asking(dom), true, 'the question stays while the action runs');
  assert.ok(dom.apply.disabled && dom.cancel.disabled);
  assert.equal(queue.calls[0].url, '/items/bulk');
  assert.equal(queue.calls[0].init.method, 'POST');
  assert.equal(queue.calls[0].init.credentials, 'same-origin');
  assert.equal(queue.calls[0].init.headers['HX-Request'], 'true');
  assert.deepEqual([...queue.calls[0].init.body], [['action', 'seen'], ['ids', 'a,b']]);

  check(dom.rows.a, false);
  assert.equal(boxOf(dom.rows.a).checked, true, 'toggles wait for the action');
  escape(dom);
  assert.equal(dom.dock.hidden, false);

  queue.respond(0, { changed: 2 });
  await tick();
  assert.equal(seen.feed, 1);
  assert.deepEqual(dom.body.querySelectorAll('.row').map((row) => row.dataset.id), ['a', 'c']);
  const [first] = dom.body.querySelectorAll('.row');
  assert.equal(first.querySelector('.note-input').value, 'half typed');
  assert.equal(first.querySelector('.note-toggle').checked, true);
  assert.equal(first.querySelector('.tg-radio-note').checked, true);
  assert.equal(first.querySelector('.line1').hasAttribute('inert'), true);
  assert.equal(dom.pane.dataset.matching, '7');
  assert.equal(dom.allN.textContent, '7');
  assert.deepEqual(dom.stats.map((tile) => tile.textContent), ['n0', 'n1', 'n2']);
  assert.deepEqual([seen.processed, seen.search, seen.pager, seen.reloads], [1, 1, 1, 0]);
  assert.equal(dom.count.hidden, true);
  assert.equal(dom.dock.hidden, false);
  assert.equal(dom.done.disabled, false);
  assert.equal(asking(dom), false);
});

test('an emptied list reloads the page for its zero-state', async () => {
  const { dom, queue, seen, state, run } = started([{ id: 'a' }]);
  state.next = buildDOM([]);
  check(dom.rows.a);
  run('hide');
  queue.respond(0);
  await tick();
  assert.equal(seen.reloads, 1);
});

test('rows arriving later take the selection and the pause', () => {
  const { dom } = started([{ id: 'a' }]);
  check(dom.rows.a);
  const fresh = makeRow(dom.document, { id: 'a' });
  dom.body.replaceChildren(fresh);
  dom.document.flushMutations();
  assert.equal(boxOf(fresh).checked, true);
  assert.equal(fresh.querySelector('.bookmark').hasAttribute('inert'), true);
});

test('every action asks first, and apply posts it once', async (t) => {
  for (const action of ['bookmark', 'seen', 'hide', 'unhide']) {
    await t.test(action, () => {
      const { dom, queue, wait } = started([{ id: 'a' }]);
      check(dom.rows.a);
      assert.equal(dom.ask.hasAttribute('inert'), true);
      dom.actions[action].focus();
      dom.actions[action].click();
      assert.equal(queue.calls.length, 0);
      assert.equal(asking(dom), true);
      assert.equal(dom.controls.hasAttribute('inert'), true);
      assert.equal(dom.ask.hasAttribute('inert'), false);
      assert.equal(dom.question.textContent, `${action} 1 item?`);
      assert.equal(dom.questionMinimal.textContent, `${action[0].toUpperCase()}${action.slice(1)} 1 item?`);
      assert.equal(dom.status.textContent, `${action} 1 item?`, 'the question is announced');
      assert.equal(dom.status.classList.contains('dock__msg--quiet'), true);
      assert.ok(dom.beyond.hidden && dom.loses.hidden);
      assert.equal(dom.document.activeElement, dom.cancel);

      wait();
      dom.apply.click();
      dom.apply.click();
      assert.equal(queue.calls.length, 1);
      assert.deepEqual([...queue.calls[0].init.body], [['action', action], ['ids', 'a']]);
    });
  }
});

test('the question does not time out', () => {
  const { dom, queue, seen, expire, wait } = started([{ id: 'a' }]);
  check(dom.rows.a);
  dom.actions.hide.click();
  wait(60000);
  expire();
  assert.equal(seen.timers.size, 0);
  assert.equal(asking(dom), true);
  assert.equal(queue.calls.length, 0);
});

test('cancel and Escape post nothing and return to the action pressed', async (t) => {
  const answers = { cancel: (dom) => dom.cancel.click(), Escape: (dom) => escape(dom) };
  for (const [name, answer] of Object.entries(answers)) {
    await t.test(name, () => {
      const { dom, queue, wait } = started([{ id: 'a' }]);
      check(dom.rows.a);
      dom.actions.hide.click();
      wait();
      answer(dom);
      assert.equal(asking(dom), false);
      assert.equal(dom.dock.hidden, false, 'select mode stays');
      assert.equal(dom.controls.hasAttribute('inert'), false);
      assert.equal(dom.ask.hasAttribute('inert'), true);
      assert.equal(dom.count.textContent, '1 selected');
      assert.equal(dom.status.textContent, '');
      assert.equal(dom.document.activeElement, dom.actions.hide);
      dom.apply.click();
      assert.equal(queue.calls.length, 0);
    });
  }
});

test('a click off the dock cancels and still does what it was for', async (t) => {
  const asked = () => {
    const app = started([{ id: 'a' }, { id: 'b' }]);
    check(app.dom.rows.a);
    app.dom.actions.hide.click();
    app.wait();
    return app;
  };

  await t.test('elsewhere in the feed keeps the selection', () => {
    const { dom, queue } = asked();
    dom.question.dispatchEvent(new FakeEvent('click', { bubbles: true, cancelable: true }));
    assert.equal(asking(dom), true, 'the dock itself is not elsewhere');
    click(dom.body);
    assert.equal(asking(dom), false);
    assert.equal(dom.count.textContent, '1 selected');
    assert.equal(dom.status.textContent, '');
    assert.equal(queue.calls.length, 0);
  });

  await t.test('on another item ticks it', () => {
    const { dom, queue } = asked();
    const box = boxOf(dom.rows.b);
    // The browser flips the box, dispatches the click, then reports the change.
    box.checked = true;
    click(box);
    assert.equal(asking(dom), false);
    assert.equal(box.checked, true);
    fire(box, 'change');
    assert.equal(dom.count.textContent, '2 selected');
    assert.equal(queue.calls.length, 0);
  });

  await t.test('not while the action runs', () => {
    const { dom } = asked();
    dom.apply.click();
    click(dom.body);
    assert.equal(asking(dom), true);
  });
});

test('anything that changes the selection closes the question unapplied', async (t) => {
  const cases = {
    'a row tick': ({ dom }) => check(dom.rows.b),
    'a filter change': ({ dom }) => fire(dom.document, 'feed:refilter'),
    'a filter submit': ({ dom }) => fire(dom.form, 'submit'),
    'search typing': ({ dom }) => fire(dom.search, 'input'),
    // A press moves focus to what is pressed.
    'search clear': ({ dom }) => { dom.clear.focus(); dom.clear.click(); },
    'a selected row leaving': ({ dom }) => dom.document.dispatchEvent(new FakeEvent('feed:rowleft', { detail: { id: 'a' } })),
    'another row leaving': ({ dom }) => dom.document.dispatchEvent(new FakeEvent('feed:rowleft', { detail: { id: 'b' } })),
    'leaving select mode': ({ dom }) => { dom.toggle.click(); dom.toggle.click(); },
    'a history restore': ({ window }) => window.dispatchEvent(new FakeEvent('pageshow', { persisted: true })),
  };
  for (const [name, act] of Object.entries(cases)) {
    await t.test(name, async () => {
      const app = started([{ id: 'a' }, { id: 'b' }]);
      check(app.dom.rows.a);
      app.dom.actions.hide.click();
      app.wait();
      act(app);
      await tick();
      assert.equal(asking(app.dom), false);
      assert.equal(app.dom.ask.hasAttribute('inert'), true);
      assert.equal(app.dom.status.textContent, '');
      assert.equal(app.dom.ask.contains(app.dom.document.activeElement), false);
      app.dom.apply.click();
      assert.equal(app.queue.calls.length, 0);
    });
  }
});

test('the question says when the selection reaches beyond the page', () => {
  const { dom } = started([{ id: 'a' }, { id: 'b' }]);
  check(dom.rows.a);
  check(dom.rows.b);
  dom.actions.hide.click();
  assert.equal(dom.question.textContent, 'hide 2 items?');
  assert.equal(dom.beyond.hidden, true);
  // A selected row goes out of view under the open question.
  dom.rows.b.classList.add('row--filtered');
  dom.document.flushMutations();
  assert.equal(dom.beyond.hidden, false);
  assert.equal(dom.status.textContent, 'hide 2 items?, reaches beyond this page');
});

test('Escape leaves select mode only when nothing else claims it', async (t) => {
  await t.test('unclaimed', () => {
    const { dom, seen } = started([{ id: 'a' }]);
    const event = escape(dom);
    assert.equal(event.defaultPrevented, true);
    assert.equal(dom.dock.hidden, true);
    assert.equal(seen.ended, 1);
    assert.equal(escape(dom).defaultPrevented, false);
  });

  await t.test('already handled', () => {
    const { dom } = started([{ id: 'a' }]);
    escape(dom, { prevented: true });
    assert.equal(dom.dock.hidden, false);
  });

  await t.test('a side menu that closes on the same key', () => {
    const dom = buildDOM();
    // Registered ahead of bulk.js, as chrome.js is.
    loadBulk(dom, { before: () => dom.document.addEventListener('keydown', () => dom.rail.classList.remove('open')) });
    dom.toggle.click();
    dom.rail.classList.add('open');
    escape(dom);
    assert.equal(dom.dock.hidden, false);
    escape(dom);
    assert.equal(dom.dock.hidden, true);
  });

  await t.test('a dialog that closes on the same key', () => {
    const dom = buildDOM();
    // Registered ahead of bulk.js, as modal.js is.
    loadBulk(dom, { before: () => dom.document.addEventListener('keydown', () => dom.modal.replaceChildren()) });
    dom.toggle.click();
    dom.modal.append(dom.document.createElement('div'));
    escape(dom);
    assert.equal(dom.dock.hidden, false);
    escape(dom);
    assert.equal(dom.dock.hidden, true);
  });
});

test('a failed action keeps the selection and says so', async (t) => {
  const failures = {
    'error status': (queue) => queue.respond(0, {}, { status: 500 }),
    offline: (queue) => queue.fail(0),
  };
  for (const [name, act] of Object.entries(failures)) {
    await t.test(name, async () => {
      const { dom, queue, seen, run } = started([{ id: 'a' }]);
      check(dom.rows.a);
      run('bookmark');
      act(queue);
      await tick();
      assert.equal(dom.status.textContent, 'action failed, selection kept');
      assert.equal(dom.count.textContent, '1 selected');
      assert.equal(dom.actions.bookmark.disabled, false);
      assert.equal(asking(dom), false);
      assert.equal(seen.feed, 0);
    });
  }
});

test('focus returns to the dock after an action', async (t) => {
  const press = async (status) => {
    const app = started([{ id: 'a' }]);
    check(app.dom.rows.a);
    app.dom.actions.seen.focus();
    app.run('seen');
    // A browser drops focus from the button it disables.
    app.dom.document.activeElement = app.dom.document.body;
    app.queue.respond(0, {}, { status });
    await tick();
    return app.dom;
  };

  await t.test('to the next live button once the selection is spent', async () => {
    const dom = await press(200);
    assert.equal(dom.document.activeElement, dom.page);
  });

  await t.test('to the pressed button when it failed', async () => {
    const dom = await press(500);
    assert.equal(dom.document.activeElement, dom.actions.seen);
  });
});

test('a page restored from history drops the selection and rereads the list', async () => {
  const { dom, window, seen, state } = started([{ id: 'a' }]);
  state.next = buildDOM([{ id: 'b' }], { matching: 4 });
  check(dom.rows.a);

  window.dispatchEvent(new FakeEvent('pageshow', { persisted: false }));
  assert.equal(dom.count.textContent, '1 selected');

  window.dispatchEvent(new FakeEvent('pageshow', { persisted: true }));
  await tick();
  assert.equal(dom.count.hidden, true);
  assert.equal(seen.feed, 1);
  assert.equal(dom.allN.textContent, '4');
});

test('HX-Redirect is followed whatever the status', async (t) => {
  for (const status of [204, 401]) {
    await t.test(String(status), async () => {
      const { dom, queue, window, seen, run } = started([{ id: 'a' }]);
      check(dom.rows.a);
      run('seen');
      queue.respond(0, {}, { status, headers: { 'HX-Redirect': '/login' } });
      await tick();
      assert.equal(window.location.href, '/login');
      assert.equal(dom.status.textContent, 'seen 1 item?');
      assert.equal(dom.apply.disabled, true);
      assert.equal(seen.feed, 0);
    });
  }
});

test('the gesture that asked cannot also apply', () => {
  const { dom, queue, wait } = started([{ id: 'a' }]);
  check(dom.rows.a);
  click(dom.actions.hide, { detail: 1 });
  click(dom.actions.hide, { detail: 2 });
  wait(100);
  click(dom.apply, { detail: 1 });
  wait();
  click(dom.apply, { detail: 2 });
  click(dom.cancel, { detail: 2 });
  assert.equal(queue.calls.length, 0);
  assert.equal(asking(dom), true);

  for (const button of [dom.actions.hide, dom.cancel, dom.apply]) {
    const held = new FakeEvent('keydown', { bubbles: true, cancelable: true, key: 'Enter', repeat: true });
    button.dispatchEvent(held);
    assert.equal(held.defaultPrevented, true);
  }

  const press = new FakeEvent('mousedown', { bubbles: true, cancelable: true });
  dom.question.dispatchEvent(press);
  assert.equal(press.defaultPrevented, true, 'focus stays on the answers');

  click(dom.apply, { detail: 1 });
  assert.equal(queue.calls.length, 1);
});

// withLeaving runs feed.js's row-leaves-view code beside bulk.js.
function withLeaving(app, dom) {
  Object.assign(app.context, { feedPager: { sync: () => {} }, requestAnimationFrame: () => {}, performance: { now: () => 0 } });
  app.window.matchMedia = () => ({ matches: true });
  vm.runInContext(leaveSource, app.context, { filename: 'feed.js' });
  return (row) => {
    row.classList.add('is-hidden');
    dom.document.dispatchEvent(new FakeEvent('htmx:afterSwap', { detail: { target: row } }));
    app.expire();
  };
}

test('a row leaving on its own action drops out of the counts and the selection', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }], { matching: 240 });
  const app = loadBulk(dom);
  const leave = withLeaving(app, dom);
  dom.document.body.append(element(dom.document, 'input', { name: 'unread' }));
  dom.document.querySelector('input[name="unread"]').checked = true;
  dom.toggle.click();
  dom.all.click();
  app.queue.respond(0, { ids: ['a', 'b', 'x'] });
  await tick();

  leave(dom.rows.a);
  assert.equal(dom.rows.a.parentNode, null);
  assert.equal(dom.pane.dataset.matching, '239');
  assert.equal(dom.count.textContent, '2 selected');
  assert.equal(dom.allN.textContent, '2');
  dom.all.click();
  assert.equal(dom.allN.textContent, '239');
});

test('a row leaving takes the next page\'s first row into the gap and refreshes the pager', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }], { matching: 240 });
  const app = loadBulk(dom);
  const synced = [];
  app.context.feedPager = { sync: (doc) => { synced.push(doc); } };
  const leave = withLeaving(app, dom);
  app.context.feedPager = { sync: (doc) => { synced.push(doc); } };
  app.state.next = buildDOM([{ id: 'b' }, { id: 'c' }], { matching: 239 });
  dom.document.body.append(element(dom.document, 'input', { name: 'unread' }));
  dom.document.querySelector('input[name="unread"]').checked = true;
  leave(dom.rows.a);
  await tick();
  assert.deepEqual(dom.body.querySelectorAll('.row').map((row) => row.dataset.id), ['b', 'c']);
  assert.equal(synced.length, 1);
});

// holdFeed makes every list read wait until the test answers it.
function holdFeed(app) {
  const reads = [];
  app.context.fetchFeed = () => new Promise((resolve) => reads.push(resolve));
  return reads;
}

test('a refill read that a newer read has overtaken is dropped', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }, { id: 'c' }], { matching: 40 });
  const app = loadBulk(dom);
  const synced = [];
  app.context.feedPager = { sync: (doc) => { synced.push(doc); } };
  const leave = withLeaving(app, dom);
  app.context.feedPager = { sync: (doc) => { synced.push(doc); } };
  const reads = holdFeed(app);
  dom.document.body.append(element(dom.document, 'input', { name: 'unread' }));
  dom.document.querySelector('input[name="unread"]').checked = true;
  const [a, b] = [dom.rows.a, dom.rows.b];

  leave(a);
  leave(b);
  assert.equal(reads.length, 2);
  reads[1](buildDOM([{ id: 'c' }, { id: 'd' }, { id: 'e' }], { matching: 38 }).document);
  await tick();
  reads[0](buildDOM([{ id: 'b' }, { id: 'c' }, { id: 'd' }], { matching: 39 }).document);
  await tick();
  assert.deepEqual(dom.body.querySelectorAll('.row').map((row) => row.dataset.id), ['c', 'd', 'e']);
  assert.equal(dom.pane.dataset.matching, '38');
  assert.equal(synced.length, 1);
});

test('a bulk reload outdates a refill read in flight', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }], { matching: 9 });
  const app = loadBulk(dom);
  const leave = withLeaving(app, dom);
  const reads = holdFeed(app);
  dom.document.body.append(element(dom.document, 'input', { name: 'unread' }));
  dom.document.querySelector('input[name="unread"]').checked = true;
  leave(dom.rows.a);
  const refill = reads[0];
  vm.runInContext('feedList.take()', app.context);
  refill(buildDOM([{ id: 'b' }, { id: 'z' }], { matching: 9 }).document);
  await tick();
  assert.deepEqual(dom.body.querySelectorAll('.row').map((row) => row.dataset.id), ['b']);
});

test('a refill makes the page the server\'s units in the server\'s order', async () => {
  const dom = buildDOM([{ id: 'a', members: ['m1'] }, { id: 'b' }, { id: 'c' }, { id: 'old' }], { matching: 40 });
  const app = loadBulk(dom);
  const leave = withLeaving(app, dom);
  dom.document.body.append(element(dom.document, 'input', { name: 'unread' }));
  dom.document.querySelector('input[name="unread"]').checked = true;
  const typed = dom.rows.a.querySelector('.note-input');
  typed.value = 'draft';
  const keptC = dom.rows.c;
  const keptA = dom.rows.a.parentNode;
  app.state.next = buildDOM([
    { id: 'y' }, { id: 'a', members: ['m1', 'm2'] }, { id: 'c' }, { id: 'd' },
  ], { matching: 39 });

  leave(dom.rows.b);
  await tick();
  const units = dom.body.children;
  assert.deepEqual(units.map((unit) => (unit.dataset.id || unit.querySelector('.row').dataset.id)), ['y', 'a', 'c', 'd']);
  assert.equal(dom.body.querySelectorAll('.row').length, 4, 'never more than the server sent');
  assert.equal(units[1], keptA, 'a surviving group keeps its node');
  assert.equal(units[1].querySelector('.note-input').value, 'draft');
  assert.deepEqual(units[1].querySelectorAll('.story-group__list li').map((li) => li.getAttribute('data-id')), ['m1', 'm2']);
  assert.equal(units[2], keptC);
  assert.equal(app.seen.search, 1, 'the typed search is applied to the new rows');
  assert.equal(dom.pane.dataset.matching, '39');
});

test('a refill drops units the server no longer sends and turns a lone row into a group', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }, { id: 'c' }], { matching: 3 });
  const app = loadBulk(dom);
  const leave = withLeaving(app, dom);
  dom.document.body.append(element(dom.document, 'input', { name: 'unread' }));
  dom.document.querySelector('input[name="unread"]').checked = true;
  app.state.next = buildDOM([{ id: 'c', members: ['b'] }], { matching: 2 });
  leave(dom.rows.a);
  await tick();
  assert.deepEqual(dom.body.children.map((unit) => unit.classList.contains('story-group')), [true]);
  assert.deepEqual(dom.body.querySelectorAll('.row').map((row) => row.dataset.id), ['c']);
});

test('rows the search preview hides stay hidden and out of Page', () => {
  assert.match(styles, /\.pane__body \.row--filtered,\.pane__body \.story-group:has\(> \.row--filtered\)\{display:none;\}/);
  const { dom } = started([{ id: 'a' }, { id: 'b', members: ['m'] }]);
  dom.rows.b.classList.add('row--filtered');
  dom.document.flushMutations();
  dom.page.click();
  assert.equal(dom.count.textContent, '1 selected');
  assert.equal(boxOf(dom.rows.b).checked, false);
  assert.equal(dom.pageN.textContent, '1');
});

test('a draft for a row whose note editor has not loaded survives a second reload and lands when it loads', async () => {
  const { dom, queue, state, run } = started([{ id: 'a', note: 'saved' }, { id: 'b' }]);
  dom.rows.a.querySelector('.note-input').value = 'half typed';
  dom.rows.a.querySelector('.note-toggle').checked = true;
  state.next = buildDOM([{ id: 'a', lazy: true }, { id: 'b' }]);
  check(dom.rows.b);
  run('seen');
  queue.respond(0, { changed: 1 });
  await tick();
  const firstLoad = dom.body.querySelectorAll('.row')[0];
  assert.equal(firstLoad.querySelector('.note-input'), null);

  state.next = buildDOM([{ id: 'a', lazy: true }, { id: 'b' }]);
  check(dom.body.querySelectorAll('.row')[1]);
  run('seen');
  queue.respond(1, { changed: 1 });
  await tick();
  const second = dom.body.querySelectorAll('.row')[0];
  assert.notEqual(second, firstLoad);

  // The editor arrives in the row now in the list, not the one replaced.
  const toggles = second.querySelector('.toggles');
  toggles.append(element(dom.document, 'input', { type: 'checkbox', class: 'note-toggle' }));
  toggles.append(element(dom.document, 'textarea', { class: 'note-input', value: 'saved' }));
  fire(toggles, 'htmx:afterSwap');
  assert.equal(second.querySelector('.note-input').value, 'half typed');
  assert.equal(second.querySelector('.note-toggle').checked, true);
});

test('the question warns of an unsaved note on a selected row only', () => {
  const { dom } = started([{ id: 'a', note: 'saved' }, { id: 'b' }]);
  dom.rows.a.querySelector('.note-input').value = 'half typed';
  check(dom.rows.b);
  dom.actions.bookmark.click();
  assert.equal(dom.loses.hidden, true);
  check(dom.rows.a);
  dom.actions.hide.click();
  assert.equal(dom.loses.hidden, false);
  assert.equal(dom.status.textContent, 'hide 2 items?, an unsaved note may be lost');
});

test('actions wait while all is being fetched', async (t) => {
  const waiting = () => {
    const app = started([{ id: 'a' }, { id: 'b' }]);
    check(app.dom.rows.a);
    app.dom.all.click();
    assert.ok(Object.values(app.dom.actions).every((button) => button.disabled));
    return app;
  };
  const ends = {
    reply: async ({ queue }) => { queue.respond(0, { ids: ['a', 'b'] }); await tick(); },
    failure: async ({ queue }) => { queue.fail(0); await tick(); },
    'a changed selection': async ({ dom }) => check(dom.rows.b),
    'leaving select mode': async ({ dom }) => { dom.done.click(); dom.toggle.click(); check(dom.rows.a); },
  };
  for (const [name, end] of Object.entries(ends)) {
    await t.test(`until ${name}`, async () => {
      const app = waiting();
      await end(app);
      assert.equal(app.dom.actions.hide.disabled, false);
    });
  }
});

test('only a filter change that submits makes the dock stale', async (t) => {
  const filtering = () => {
    const app = started([{ id: 'a' }]);
    const submitted = [];
    app.context.window.scoreRange = null;
    vm.runInContext(filterSource, app.context, { filename: 'feed.js' });
    check(app.dom.rows.a);
    // The date fields a preset window empties.
    app.dom.document.body.append(...['filterFrom', 'filterTo'].map((id) => element(app.dom.document, 'input', { id })));
    const change = (kind, init = {}) => {
      const input = element(app.dom.document, 'input', kind ? { 'data-filter': kind } : {});
      Object.assign(input, { type: 'checkbox', checked: true, ...init });
      input.form = { submit: () => submitted.push(kind), querySelector: () => null };
      const panel = element(app.dom.document, 'div', { class: 'popmenu__panel' }, [input]);
      app.dom.form.append(panel);
      fire(input, 'change');
      return input;
    };
    return { ...app, change, submitted };
  };

  await t.test('the custom date fold keeps the selection', () => {
    const { dom, change, submitted } = filtering();
    change(null, { type: 'radio' });
    assert.equal(submitted.length, 0);
    assert.equal(dom.count.textContent, '1 selected');
    assert.equal(dom.page.disabled, false);
  });

  await t.test('a lit All chip keeps the selection', () => {
    const { dom, change, submitted } = filtering();
    const chip = change('all', { checked: false });
    assert.equal(chip.checked, true);
    assert.equal(submitted.length, 0);
    assert.equal(dom.count.textContent, '1 selected');
  });

  const submits = {
    window: { type: 'radio' },
    all: {},
    bookmark: {},
    submit: { type: 'date' },
    score: { type: 'range' },
  };
  for (const [name, init] of Object.entries(submits)) {
    await t.test(`${name} goes stale until the page is restored`, async () => {
      const { dom, change, submitted, expire, window, state } = filtering();
      change(name === 'score' ? 'submit' : name, init);
      assert.equal(submitted.length, name === 'score' ? 0 : 1, 'the score band submits late');
      assert.equal(dom.count.hidden, true);
      check(dom.rows.a);
      assert.ok([dom.page, dom.all, ...Object.values(dom.actions)].every((button) => button.disabled));
      assert.equal(dom.done.disabled, false);
      expire();
      assert.equal(submitted.length, 1);
      state.next = buildDOM([{ id: 'a' }]);
      window.dispatchEvent(new FakeEvent('pageshow', { persisted: true }));
      await tick();
      assert.equal(dom.page.disabled, false);
    });
  }
});

test('a clear asked for during an action applies once it settles', async (t) => {
  const asks = {
    'filter change': (dom) => fire(dom.document, 'feed:refilter'),
    'search typing': (dom) => fire(dom.search, 'input'),
  };
  for (const [name, ask] of Object.entries(asks)) {
    await t.test(name, async () => {
      const { dom, queue, run } = started([{ id: 'a' }]);
      check(dom.rows.a);
      run('seen');
      ask(dom);
      assert.equal(dom.count.textContent, '1 selected');
      queue.fail(0);
      await tick();
      assert.equal(dom.count.hidden, true);
      assert.equal(dom.status.textContent, 'action failed');
    });
  }
});

test('a request outlived by a history restore settles silently', async () => {
  const { dom, queue, window, state, seen, run } = started([{ id: 'a' }]);
  state.next = buildDOM([{ id: 'a' }]);
  check(dom.rows.a);
  run('seen');
  window.dispatchEvent(new FakeEvent('pageshow', { persisted: true }));
  await tick();
  check(dom.body.querySelector('.row'));
  run('hide');
  queue.respond(0);
  await tick();
  assert.equal(dom.count.textContent, '1 selected');
  assert.equal(dom.done.disabled, true, 'the newer action is still in flight');
  assert.equal(seen.feed, 1);
});

test('Escape leaves select mode while the tour holds the side menu out', () => {
  const { dom, window } = started([{ id: 'a' }]);
  assert.match(chromeSource, /held: function\(\)\{ return held; \}/);
  window.navrail = { held: () => true };
  dom.rail.classList.add('open');
  escape(dom);
  assert.equal(dom.dock.hidden, true);
});

test('the dock message has a line of its own and forced colours outline a ticked row', () => {
  assert.match(styles, /\.dock\{[^}]*flex-direction:column/);
  assert.match(styles, /\.dock__msg\{width:0;min-width:100%;white-space:normal/);
  assert.match(styles, /\.dock__row\{[^}]*overflow-x:auto/);
  assert.match(styles, /\.dock__faces > \*\{grid-area:1\/1;\}/);
  assert.match(styles, /\.dock\.is-asking \.dock__row\{visibility:hidden;\}/);
  assert.match(styles, /\.dock\.is-asking \.dock__ask,\.dock\.is-back \.dock__row\{animation:none;\}/);
  const forced = slice(styles, '@media (forced-colors: active){\n  .pane.is-picking', '/* Leave animation');
  assert.match(forced, /\.row__check:checked\)\{outline:2px solid Highlight/);
});

test('the tick keeps a description that select mode does not make inert', () => {
  const dom = buildDOM();
  const description = element(dom.document, 'span', { id: 'pick-desc-a', 'data-bulk-desc': '', hidden: '' });
  dom.rows.a.append(description);
  loadBulk(dom);
  dom.toggle.click();
  assert.equal(description.hasAttribute('inert'), false);
  assert.match(rowTemplate, /aria-describedby="pick-desc-\{\{\.ID\}\}"/);
  assert.match(rowTemplate, /<span id="pick-desc-\{\{\.ID\}\}" data-bulk-desc hidden>/);
});

test('an unrelated row leaving keeps a pending "all" lookup', async () => {
  const { dom, queue } = started([{ id: 'a' }, { id: 'b' }]);
  dom.all.click();
  dom.document.dispatchEvent(new FakeEvent('feed:rowleft', { detail: { id: 'b' } }));
  queue.respond(0, { ids: ['a'] });
  await tick();
  assert.equal(dom.count.textContent, '1 selected');
});

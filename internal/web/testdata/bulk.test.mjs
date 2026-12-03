// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// These tests run the shipped bulk.js against a deliberately small DOM. They
// cover the lifecycle the markup tests cannot see: selection, visible-row
// rules, POST deduplication, row swaps, failures and auth redirects.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const bulkSource = readFileSync(fileURLToPath(new URL('../static/js/bulk.js', import.meta.url)), 'utf8');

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
  }

  addEventListener(type, listener) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(listener);
  }

  dispatchEvent(event) {
    let node = this;
    if (!event.target) event.target = this;
    while (node) {
      const listeners = node.listeners && node.listeners.get(event.type);
      if (listeners) {
        for (const listener of [...listeners]) {
          event.currentTarget = node;
          listener.call(node, event);
          if (event.stopped) break;
        }
      }
      if (!event.bubbles || event.stopped) break;
      node = node.parentNode || null;
    }
    event.currentTarget = null;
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
    this.indeterminate = false;
    this.disabled = false;
    this.value = '';
  }

  setAttribute(name, value = '') {
    name = String(name).toLowerCase();
    value = String(value);
    this.attributes.set(name, value);
    if (name === 'class') this.classList.replace(value);
    else if (name === 'id') this.id = value;
    else if (name === 'hidden') this.hidden = true;
    else if (name === 'value') this.value = value;
    else if (name.startsWith('data-')) this.dataset[camelDataset(name)] = value;
  }

  getAttribute(name) {
    const key = String(name).toLowerCase();
    return this.attributes.has(key) ? this.attributes.get(key) : null;
  }

  append(...nodes) {
    for (const node of nodes) {
      node.parentNode = this;
      this.children.push(node);
    }
  }

  get firstElementChild() {
    return this.children.find((child) => child instanceof FakeElement) || null;
  }

  remove() {
    if (!this.parentNode) return;
    const at = this.parentNode.children.indexOf(this);
    if (at >= 0) this.parentNode.children.splice(at, 1);
    this.parentNode = null;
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

  get innerHTML() {
    return this.children.map(serialize).join('');
  }

  set innerHTML(html) {
    this.children = [];
    const root = this.ownerDocument.parseFragment(html);
    if (root) this.children = [root];
    for (const child of this.children) child.parentNode = this;
  }

  get outerHTML() {
    return serialize(this);
  }

  set outerHTML(html) {
    const next = this.ownerDocument.parseFragment(html);
    if (!next || !this.parentNode) return;
    const at = this.parentNode.children.indexOf(this);
    if (at < 0) return;
    next.parentNode = this.parentNode;
    this.parentNode.children.splice(at, 1, next);
    this.parentNode = null;
  }
}

function parseAttributes(element, text) {
  const re = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g;
  let match;
  while ((match = re.exec(text)) !== null) {
    element.setAttribute(match[1], match[2] ?? match[3] ?? match[4] ?? '');
  }
}

function classHas(element, name) {
  return element.classList.contains(name);
}

function serialize(element) {
  const tag = element.tagName.toLowerCase();
  const attrs = [...element.attributes].map(([name, value]) => value === '' ? ` ${name}` : ` ${name}="${value}"`).join('');
  const body = element.children.map(serialize).join('');
  return `<${tag}${attrs}>${body}</${tag}>`;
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
    this.observers = [];
  }

  createElement(tagName) {
    return new FakeElement(this, tagName);
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }

  querySelectorAll(selector) {
    const found = [];
    const visit = (node) => {
      if (node instanceof FakeElement && matchesSelector(node, selector)) found.push(node);
      for (const child of node.children) visit(child);
    };
    visit(this.body);
    return found;
  }

  parseFragment(html) {
    const match = String(html).trim().match(/^<([a-zA-Z][\w-]*)([^>]*)>/);
    if (!match) return null;
    const root = this.createElement(match[1]);
    parseAttributes(root, match[2]);
    for (const tag of String(html).matchAll(/<(button|input)\b([^>]*)>/g)) {
      const child = this.createElement(tag[1]);
      parseAttributes(child, tag[2]);
      if (classHas(child, 'bookmark') || child.dataset.bulkCheck !== undefined) root.append(child);
    }
    return root;
  }

  flushMutations() {
    for (const observer of this.observers) observer.callback([]);
  }
}

class FakeMutationObserver {
  constructor(callback) {
    this.callback = callback;
  }

  observe(target) {
    this.target = target;
    this.target.ownerDocument.observers.push(this);
  }
}

class FakeWindow {
  constructor(document) {
    this.document = document;
    this.location = { href: 'http://app.test/feed' };
    this.htmx = {
      processed: 0,
      process() {
        this.processed++;
      },
    };
  }

  getComputedStyle(element) {
    return { display: element.hidden || element.style.display === 'none' ? 'none' : 'block' };
  }
}

function element(document, tag, attributes = {}, children = []) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  node.append(...children);
  return node;
}

function addRow(document, paneBody, spec) {
  const classes = ['row', ...(spec.classes || [])];
  const row = element(document, 'div', { class: classes.join(' '), 'data-id': spec.id });
  row.append(
    element(document, 'input', {
      type: 'checkbox',
      class: 'row__check',
      'data-bulk-check': '',
      value: spec.id,
    }),
    element(document, 'button', {
      type: 'button',
      class: spec.bookmarked ? 'bookmark is-saved' : 'bookmark',
    }),
  );
  paneBody.append(row);
  return row;
}

function buildDOM(rowSpecs = [{ id: 'a' }]) {
  const document = new FakeDocument();
  const form = element(document, 'form', { class: 'pane__filters' });
  const search = element(document, 'input', { 'data-search-query': '' });
  const clear = element(document, 'button', { 'data-search-clear': '' });
  const selectBar = element(document, 'div', { 'data-bulk-selectbar': '' });
  const selectAll = element(document, 'input', { type: 'checkbox', 'data-bulk-select-all': '' });
  const visible = element(document, 'span', { 'data-bulk-visible': '' });
  selectBar.append(selectAll, visible);

  const bulkBar = element(document, 'div', { 'data-bulk-bar': '', role: 'toolbar', hidden: '' });
  const count = element(document, 'span', { 'data-bulk-count': '' });
  const status = element(document, 'span', { 'data-bulk-status': '', role: 'status' });
  bulkBar.append(count, status);
  const actions = {};
  for (const action of ['bookmark', 'seen', 'hide', 'unhide']) {
    actions[action] = element(document, 'button', { type: 'button', 'data-bulk-action': action });
    bulkBar.append(actions[action]);
  }

  const paneBody = element(document, 'div', { class: 'pane__body' });
  const rows = {};
  for (const spec of rowSpecs) rows[spec.id] = addRow(document, paneBody, spec);
  const pager = element(document, 'button', { id: 'btnNext' });

  document.body.append(form, search, clear, selectBar, bulkBar, paneBody, pager);
  return { document, form, search, clear, selectBar, selectAll, visible, bulkBar, count, status, actions, paneBody, rows, pager };
}

function loadBulk(dom, fetchImpl) {
  const window = new FakeWindow(dom.document);
  const context = {
    document: dom.document,
    window,
    htmx: window.htmx,
    MutationObserver: FakeMutationObserver,
    CustomEvent: FakeCustomEvent,
    fetch: fetchImpl,
    console,
  };
  vm.createContext(context);
  vm.runInContext(bulkSource, context, { filename: 'bulk.js' });
  return window;
}

function fetchQueue() {
  const calls = [];
  const pending = [];
  function fetch(url, init) {
    calls.push({ url, init });
    return new Promise((resolve, reject) => pending.push({ url, init, resolve, reject }));
  }
  function respond(index, html = '', headers = {}) {
    pending[index].resolve({
      ok: true,
      status: 200,
      headers: responseHeaders(headers),
      text: async () => html,
    });
  }
  function respondStatus(index, status, headers = {}) {
    pending[index].resolve({
      ok: false,
      status,
      headers: responseHeaders(headers),
      text: async () => '',
    });
  }
  function fail(index, error = new Error('offline')) {
    pending[index].reject(error);
  }
  return { fetch, calls, pending, respond, respondStatus, fail };
}

function responseHeaders(headers) {
  const lower = Object.fromEntries(Object.entries(headers).map(([name, value]) => [name.toLowerCase(), value]));
  return { get: (name) => lower[String(name).toLowerCase()] || null };
}

function tick() {
  return new Promise((resolve) => setImmediate(resolve));
}

function toggle(dom, row, checked) {
  const checkbox = row.querySelector('[data-bulk-check]');
  checkbox.checked = checked;
  checkbox.dispatchEvent(new FakeEvent('change', { bubbles: true }));
}

function click(dom, action) {
  dom.actions[action].dispatchEvent(new FakeEvent('click', { bubbles: true }));
}

function escape(dom) {
  dom.document.dispatchEvent(new FakeEvent('keydown', { bubbles: true, cancelable: true, key: 'Escape' }));
}

function rowHTML(id, classes = '') {
  return `<div class="row ${classes}" data-id="${id}"><input type="checkbox" data-bulk-check value="${id}"><button type="button" class="bookmark"></button></div>`;
}

test('select-all follows the visible rows and shows a partial state', () => {
  const dom = buildDOM([
    { id: 'a' },
    { id: 'b' },
    { id: 'c', classes: ['row--filtered'] },
  ]);
  loadBulk(dom, fetchQueue().fetch);

  assert.equal(dom.visible.textContent, '(2 visible)');
  dom.selectAll.checked = true;
  dom.selectAll.dispatchEvent(new FakeEvent('change', { bubbles: true }));

  assert.equal(dom.count.textContent, '2 selected');
  assert.equal(dom.bulkBar.hidden, false);
  assert.equal(dom.rows.a.querySelector('[data-bulk-check]').checked, true);
  assert.equal(dom.rows.b.querySelector('[data-bulk-check]').checked, true);
  assert.equal(dom.rows.c.querySelector('[data-bulk-check]').checked, false);
  assert.equal(dom.selectAll.checked, true);

  toggle(dom, dom.rows.a, false);
  assert.equal(dom.count.textContent, '1 selected');
  assert.equal(dom.selectAll.checked, false);
  assert.equal(dom.selectAll.indeterminate, true);
});

test('bulk actions post only transitions that change the row', async (t) => {
  const cases = [
    { name: 'bookmark unbookmarked', action: 'bookmark', spec: { id: 'a' }, url: '/items/a/bookmark' },
    { name: 'skip bookmarked', action: 'bookmark', spec: { id: 'a', bookmarked: true } },
    { name: 'mark unseen row seen', action: 'seen', spec: { id: 'a' }, url: '/items/a/seen' },
    { name: 'skip already seen', action: 'seen', spec: { id: 'a', classes: ['is-seen'] } },
    { name: 'hide unhidden row', action: 'hide', spec: { id: 'a' }, url: '/items/a/hide' },
    { name: 'skip already hidden', action: 'hide', spec: { id: 'a', classes: ['is-hidden'] } },
    { name: 'unhide hidden row through the hide toggle', action: 'unhide', spec: { id: 'a', classes: ['is-hidden'] }, url: '/items/a/hide' },
    { name: 'skip unhiding a visible row', action: 'unhide', spec: { id: 'a' } },
  ];

  for (const c of cases) {
    await t.test(c.name, async () => {
      const dom = buildDOM([c.spec]);
      const queue = fetchQueue();
      const window = loadBulk(dom, queue.fetch);
      toggle(dom, dom.rows.a, true);
      click(dom, c.action);

      if (!c.url) {
        assert.equal(queue.calls.length, 0);
        assert.equal(dom.count.textContent, '');
        assert.equal(dom.bulkBar.hidden, true);
        return;
      }
      assert.equal(queue.calls.length, 1);
      assert.equal(queue.calls[0].url, c.url);
      assert.equal(queue.calls[0].init.method, 'POST');
      assert.equal(queue.calls[0].init.credentials, 'same-origin');
      assert.equal(queue.calls[0].init.headers['HX-Request'], 'true');
      assert.equal(queue.calls[0].init.headers['HX-Current-URL'], window.location.href);
      queue.respond(0);
      await tick();
      assert.equal(dom.count.textContent, '');
      assert.equal(dom.status.textContent, '');
    });
  }
});

test('one POST per selected row, swaps keep selection until the run settles', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }]);
  const queue = fetchQueue();
  const window = loadBulk(dom, queue.fetch);
  toggle(dom, dom.rows.a, true);
  toggle(dom, dom.rows.b, true);

  click(dom, 'bookmark');
  click(dom, 'bookmark');
  assert.equal(queue.calls.length, 2, 'the second click while in flight posts nothing');
  assert.deepEqual(queue.calls.map((call) => call.url).sort(), ['/items/a/bookmark', '/items/b/bookmark']);
  assert.equal(dom.actions.bookmark.disabled, true);
  assert.equal(dom.count.textContent, '2 selected');

  queue.respond(0, rowHTML('a', 'is-seen'));
  await tick();
  assert.equal(dom.count.textContent, '2 selected', 'the first row swap does not clear the run');
  assert.equal(dom.rows.b.querySelector('[data-bulk-check]').checked, true);

  queue.respond(1, rowHTML('b', 'is-seen'));
  await tick();
  assert.equal(window.htmx.processed, 2);
  assert.equal(dom.count.textContent, '');
  assert.equal(dom.bulkBar.hidden, true);
  assert.equal(dom.actions.bookmark.disabled, false);
});

test('a partial failure stays announced after selection clears and Escape dismisses it', async () => {
  const dom = buildDOM([{ id: 'a' }, { id: 'b' }]);
  const queue = fetchQueue();
  loadBulk(dom, queue.fetch);
  toggle(dom, dom.rows.a, true);
  toggle(dom, dom.rows.b, true);
  click(dom, 'seen');

  queue.fail(0);
  queue.respond(1);
  await tick();

  assert.equal(dom.count.textContent, '');
  assert.equal(dom.status.textContent, '1 failed — refresh and try again');
  assert.equal(dom.bulkBar.hidden, false, 'the notice needs the bar to remain visible');
  assert.equal(dom.rows.a.querySelector('[data-bulk-check]').checked, false);

  escape(dom);
  assert.equal(dom.status.textContent, '');
  assert.equal(dom.bulkBar.hidden, true);
});

test('HX-Redirect is followed with the request page as the login return target', async () => {
  const dom = buildDOM([{ id: 'a' }]);
  const queue = fetchQueue();
  const window = loadBulk(dom, queue.fetch);
  toggle(dom, dom.rows.a, true);
  click(dom, 'seen');

  assert.equal(queue.calls[0].init.headers['HX-Current-URL'], 'http://app.test/feed');
  queue.respondStatus(0, 401, { 'HX-Redirect': '/login?next=%2Ffeed' });
  await tick();

  assert.equal(window.location.href, '/login?next=%2Ffeed');
  assert.equal(dom.status.textContent, '');
  assert.equal(dom.bulkBar.hidden, true);
});

test('a non-bulk row swap clears a stale selection', () => {
  const dom = buildDOM([{ id: 'a' }]);
  loadBulk(dom, fetchQueue().fetch);
  toggle(dom, dom.rows.a, true);

  dom.document.dispatchEvent(new FakeCustomEvent('htmx:afterSwap', {
    bubbles: true,
    detail: { target: dom.rows.a },
  }));

  assert.equal(dom.count.textContent, '');
  assert.equal(dom.bulkBar.hidden, true);
  assert.equal(dom.rows.a.querySelector('[data-bulk-check]').checked, false);
});

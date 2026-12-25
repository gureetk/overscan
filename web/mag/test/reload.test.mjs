// SPDX-License-Identifier: AGPL-3.0-or-later

import assert from 'node:assert/strict';
import { beforeEach, mock, test } from 'node:test';
import { load } from './load.mjs';

const { Reloader } = await load('reload');

const second = 1000;
const minute = 60 * second;

// The box's session storage, which outlives a page, and how often the page
// was loaded again.
let kept;
let loads;
const storage = () => ({ getItem: (k) => kept[k] ?? null, setItem: (k, v) => (kept[k] = v) });

/** page starts the page: with a load, what was due on the one before goes. */
function page(from = storage) {
  mock.timers.reset();
  mock.timers.enable({ apis: ['setTimeout'] });
  const r = new Reloader(from, () => loads++);
  r.started();
  return r;
}

beforeEach(() => {
  kept = {};
  loads = 0;
});

test('the page is loaded again a few seconds after an error, once', () => {
  const r = page();
  assert.equal(r.failed(), true);
  assert.equal(r.failed(), true);
  mock.timers.tick(4 * second);
  assert.equal(loads, 0);
  mock.timers.tick(minute);
  assert.equal(loads, 1);
});

test('a page that always fails is not loaded for ever', () => {
  const loaded = [];
  for (let i = 0; i < 5; i++) {
    loaded.push(page().failed());
    mock.timers.tick(minute);
  }
  assert.deepEqual(loaded, [true, true, true, false, false]);
  assert.equal(loads, 3);
});

test('a page that has given up stays so, however long its scripts go on failing', () => {
  let r;
  for (let i = 0; i < 4; i++) {
    r = page();
    r.failed();
    mock.timers.tick(10 * second);
  }
  assert.equal(loads, 3);
  for (let i = 0; i < 60; i++) {
    mock.timers.tick(minute);
    assert.equal(r.failed(), false);
  }
  assert.equal(loads, 3);
});

test('an error after the page has run for a while counts as the first', () => {
  for (let i = 0; i < 5; i++) {
    const r = page();
    mock.timers.tick(20 * minute);
    assert.equal(r.failed(), true);
  }
});

test('without session storage the error stays', () => {
  const none = [
    () => null,
    () => {
      throw new Error('denied');
    },
    () => ({ getItem: () => null, setItem() {} }),
  ];
  for (const from of none) {
    assert.equal(page(from).failed(), false);
    mock.timers.tick(minute);
  }
  assert.equal(loads, 0);
});

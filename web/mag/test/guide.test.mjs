// SPDX-License-Identifier: AGPL-3.0-or-later

import assert from 'node:assert/strict';
import { beforeEach, mock, test } from 'node:test';
import { load } from './load.mjs';

const { GuideCache, now } = await load('guide', 'time');

const hour = 3600;
const start = Date.UTC(2027, 0, 6, 20) / 1000;

// The server that the page asks: its guide of every channel, whether it
// answers, and what it was asked.
let programmes = [];
let down = false;
let asked = [];
let cache;

const client = {
  call(method, path, body, done) {
    asked.push(path);
    if (down) {
      done({ status: 0, code: 'network' }, null);
      return;
    }
    const q = new URLSearchParams(path.split('?')[1] || '');
    const from = Number(q.get('from')) || Math.floor(now());
    const whole = path.startsWith('channels/');
    const to = Number(q.get('to')) || from + (whole ? 24 : 3) * hour;
    const list = programmes.filter((p) => p.stop > from && p.start < to);
    if (whole) {
      done(null, { from, to, programmes: list });
    } else {
      done(null, { from, to, channels: list.length ? Object.fromEntries(q.get('ids').split(',').map((id) => [id, list])) : {} });
    }
  },
};

/** guide makes the server's guide: from title to hours after the start, each until the next one, with ids of its own. */
let ids = 0;
function guide(...list) {
  programmes = list.slice(0, -1).map(([title, at], i) => ({ id: ++ids, title, start: start + at * hour, stop: start + list[i + 1][1] * hour }));
}

/** later moves the clock on by some minutes. */
function later(minutes) {
  mock.timers.tick(minutes * 60 * 1000);
}

/** row writes what the page knows of channel 1 over some hours after the start. */
function row(from, to) {
  return cache
    .between(1, start + from * hour, start + to * hour)
    .map((p) => p.title)
    .join(', ');
}

const nothing = () => {};

beforeEach(() => {
  mock.timers.reset();
  mock.timers.enable({ apis: ['Date'], now: start * 1000 });
  programmes = [];
  down = false;
  asked = [];
  cache = new GuideCache(client);
});

test('an answer holds for half an hour', () => {
  guide(['News', 0], ['Film', 1], ['', 3]);
  cache.wantNow([1], nothing);
  later(29);
  cache.wantNow([1], nothing);
  assert.equal(asked.length, 1);

  guide(['News', 0], ['Football', 1], ['', 3]);
  later(2);
  // Until the server answers, what it said before shows.
  down = true;
  cache.wantNow([1], nothing);
  assert.equal(asked.length, 2);
  assert.equal(row(0, 3), 'News, Film');
  down = false;
  cache.wantNow([1], nothing);
  assert.equal(row(0, 3), 'News, Football');
});

test('a channel without a guide is asked about again sooner', () => {
  cache.wantNow([1], nothing);
  cache.wantDetails(1, nothing);
  assert.equal(cache.knows(1, start, start + 1), true);
  guide(['News', 0], ['', 1]);
  later(4);
  cache.wantNow([1], nothing);
  cache.wantDetails(1, nothing);
  assert.equal(asked.length, 2);
  later(2);
  cache.wantNow([1], nothing);
  assert.equal(cache.at(1, now()).title, 'News');
  cache.wantDetails(1, nothing);
  assert.equal(cache.detailsOf(1).length, 1);
});

test('an empty answer holds for less, whatever has been', () => {
  guide(['News', 0], ['', 1]);
  cache.wantNow([1], nothing);
  later(65);
  cache.wantNow([1], nothing);
  assert.equal(row(0, 3), 'News');
  guide(['Film', 1], ['', 3]);
  later(6);
  cache.wantNow([1], nothing);
  assert.equal(row(0, 3), 'News, Film');
});

test('descriptions are asked for again after a while, and when the guide was read again', () => {
  let drawn = 0;
  const draw = () => drawn++;
  guide(['News', 0], ['Film', 1], ['', 3]);
  cache.wantDetails(1, draw);
  cache.wantDetails(1, draw);
  assert.deepEqual([asked.length, drawn], [1, 1]);
  // Rows come again, from the same guide: its descriptions stay.
  later(29);
  cache.want([1], start + 24 * hour, start + 25 * hour, nothing);
  assert.equal(cache.detailsOf(1).length, 2);
  later(2);
  // They show until new ones come, and a server that fails is not asked in a loop.
  down = true;
  cache.wantDetails(1, () => cache.wantDetails(1, draw));
  assert.equal(cache.detailsOf(1).length, 2);
  down = false;
  cache.wantDetails(1, draw);
  assert.equal(drawn, 2);

  guide(['News', 0], ['Film', 1], ['', 3]);
  later(31);
  cache.wantNow([1], nothing);
  assert.equal(cache.detailsOf(1), null);
  cache.wantDetails(1, draw);
  later(61);
  assert.equal(cache.detailsOf(1), null);
  cache.wantDetails(1, draw);
  assert.equal(cache.detailsOf(1)[0].id, cache.at(1, now()).id);
});

test('a newer answer takes the place of an older one', () => {
  guide(['News', 0], ['Film', 1], ['Late News', 3], ['Quiz', 3.5], ['', 5]);
  cache.want([1], start, start + 5 * hour, nothing);
  assert.equal(row(0, 5), 'News, Film, Late News, Quiz');
  // The server has read the guide again: the film begins later, and runs on
  // past the window that is asked for.
  guide(['News', 0], ['Football', 0.5], ['Film', 1.5], ['Quiz', 3.5], ['', 5]);
  later(10);
  cache.want([1], start - hour, start + 2 * hour, nothing);
  assert.equal(row(-1, 5), 'News, Football, Film, Quiz');
  for (const p of cache.between(1, start, start + 5 * hour)) {
    assert.equal(cache.at(1, p.start), p);
    assert.equal(cache.at(1, p.stop - 1), p);
  }
});

test('an answer next to an older one does not make that newer', () => {
  guide(['News', 0], ['Film', 2], ['Late News', 4], ['', 6]);
  cache.want([1], start, start + 2 * hour, nothing);
  later(20);
  cache.want([1], start + 2 * hour, start + 4 * hour, nothing);
  cache.want([1], start, start + 4 * hour, nothing);
  assert.equal(asked.length, 2);
  later(15);
  cache.want([1], start, start + 2 * hour, nothing);
  assert.equal(asked.length, 3);
});

test('what has been stays for a day, and no longer', () => {
  const day = [];
  for (let h = 0; h <= 24 * 10; h++) {
    day.push(['P' + h, h]);
  }
  guide(...day);
  for (let h = 0; h < 24 * 9; h++) {
    cache.wantNow([1], nothing);
    cache.wantDetails(1, nothing);
    later(60);
  }
  // A channel watched two hours behind live shows what was on then.
  assert.equal(cache.at(1, now() - 2 * hour).title, 'P' + (24 * 9 - 2));
  assert.equal(cache.between(1, 0, now() - 26 * hour).length, 0);
});

test('a new lineup empties the guide', () => {
  guide(['News', 0], ['', 1]);
  cache.wantNow([1], nothing);
  cache.wantDetails(1, nothing);
  cache.forget();
  assert.equal(cache.at(1, now()), null);
  assert.equal(cache.detailsOf(1), null);
  cache.wantNow([1], nothing);
  assert.equal(cache.at(1, now()).title, 'News');
});

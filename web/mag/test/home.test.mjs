// SPDX-License-Identifier: AGPL-3.0-or-later

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { all } from './dom.mjs';
import { load } from './load.mjs';

const { HomeScreen } = await load('screens/home');

/** home builds Home, With a Picture, with some favourites; the red key takes one off. */
function home(...favourites) {
  let list = favourites.map((name, i) => ({ id: i + 1, number: i + 1, name }));
  const ctx = {
    settings: { current: { home: 'picture', picture: 'hills' } },
    server: { label: 'Overscan' },
    profiles: { several: () => false, name: () => '' },
    recordings: { on: false, underWay: () => [], toCome: () => [], load() {} },
    guide: { at: () => null, after: () => null, wantNow() {} },
    lineup: { channels: [], stations: [], lastWatched: () => null, favouriteChannels: () => list },
    toggleFavourite(c) {
      list = list.filter((x) => x !== c);
      screen.render();
    },
  };
  const screen = new HomeScreen(document.createElement('div'), ctx);
  screen.enter();
  return screen;
}

/** focus names what has the focus. */
function focus(screen) {
  return all(screen.el, 'focus').map((e) => {
    const [kind] = e.className.split(' ');
    return kind + ' ' + all(screen.el, kind).indexOf(e);
  });
}

function press(screen, ...keys) {
  for (const key of keys) {
    screen.key({ key });
  }
}

test('the focus goes back to the buttons with the last favourite', () => {
  const screen = home('Alpha', 'Bravo');
  press(screen, 'down', 'right');
  assert.deepEqual(focus(screen), ['fav-card 1']);
  press(screen, 'red');
  assert.deepEqual(focus(screen), ['fav-card 0']);
  press(screen, 'red');
  assert.deepEqual(focus(screen), ['small-tile 0']);
  press(screen, 'right');
  assert.deepEqual(focus(screen), ['small-tile 1']);
  press(screen, 'down');
  assert.deepEqual(focus(screen), ['small-tile 1']);
});

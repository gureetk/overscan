// SPDX-License-Identifier: AGPL-3.0-or-later

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { all } from './dom.mjs';
import { load } from './load.mjs';

const { SearchScreen } = await load('screens/search');

/** search opens the screen, with a server that has nothing to be found. */
function search() {
  const screen = new SearchScreen(document.createElement('div'), {
    client: { call() {} },
    guide: { at: () => null, wantNow() {} },
    lineup: { channel: () => null },
  });
  screen.enter();
  return screen;
}

function press(screen, ...keys) {
  for (const key of keys) {
    screen.key({ key });
  }
}

/** keys are the keyboard's keys, and focus the one in focus. */
const keys = (screen) => all(screen.el, 'kb-key').map((e) => e.textContent);
const focus = (screen) => all(screen.el, 'focus').map((e) => e.textContent);
const typed = (screen) => all(screen.el, 'query')[0].textContent;

test('the yellow key changes the alphabet', () => {
  const screen = search();
  assert.deepEqual(keys(screen).slice(0, 3), ['A', 'B', 'C']);
  press(screen, 'yellow');
  assert.deepEqual(keys(screen).slice(0, 3), ['А', 'Б', 'В']); // Cyrillic
  press(screen, 'right', 'ok', 'yellow');
  assert.deepEqual(keys(screen).slice(0, 3), ['Α', 'Β', 'Γ']); // Greek
  press(screen, 'down', 'ok', 'yellow');
  assert.deepEqual(keys(screen).slice(0, 3), ['A', 'B', 'C']);
  assert.equal(typed(screen), 'бθ');
  screen.leave();
});

test('the arrows reach every key of each alphabet', () => {
  for (const [presses, last] of [
    [0, '9'],
    [1, 'Џ'],
    [2, '.'],
  ]) {
    const screen = search();
    press(screen, ...Array(presses).fill('yellow'));
    const all = keys(screen);
    assert.equal((all.length - 3) % 7, 1);
    // Down the first column, then along the last row and round to its start.
    press(screen, ...Array((all.length - 4) / 7).fill('down'));
    const row = focus(screen);
    for (let i = 0; i < 4; i++) {
      press(screen, i < 3 ? 'right' : 'left');
      row.push(...focus(screen));
    }
    assert.deepEqual(row, [last, 'Space', 'Delete', 'Clear', 'Delete']);
    press(screen, 'left', 'left', 'left');
    assert.deepEqual(focus(screen), ['Clear']);
    // Back up from it, into the row above.
    press(screen, 'up');
    assert.deepEqual(focus(screen), [all[all.length - 3 - 7 + 4]]);
    // Along the first row, which ends at its edge without results.
    const top = search();
    press(top, ...Array(presses).fill('yellow'), ...Array(9).fill('right'));
    assert.deepEqual(focus(top), [all[6]]);
    screen.leave();
    top.leave();
  }
});

test('every letter is typed as it is on its key', () => {
  for (const presses of [0, 1, 2]) {
    const screen = search();
    press(screen, ...Array(presses).fill('yellow'));
    const board = keys(screen).slice(0, -3);
    board.forEach((_, i) => {
      if (i % 7 === 0 && i > 0) {
        press(screen, 'left', 'left', 'left', 'left', 'left', 'left', 'down');
      } else if (i > 0) {
        press(screen, 'right');
      }
      press(screen, 'ok');
    });
    assert.equal(typed(screen).toUpperCase(), board.join(''));
    screen.leave();
  }
});

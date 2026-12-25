// SPDX-License-Identifier: AGPL-3.0-or-later

// Loading the page again after an error in its scripts, which leaves it with
// nothing on the screen that works. A page that fails each time is not
// loaded for ever: the count of loads is kept in the box's session storage,
// and starts again once the page has run for a while.

const key = 'overscan.reloads';

/** The most loads in a row. */
const most = 3;

/** How long the error shows before the page is loaded again, in milliseconds. */
const wait = 5 * 1000;

/** How long the page runs before the loads are counted from the start, in milliseconds. */
const calm = 10 * 60 * 1000;

export class Reloader {
  private broken = false;
  private due = false;
  private storage: () => Storage | null;
  private load: () => void;

  /** storage returns the session storage; it may throw or return null where there is none. load loads the page. */
  constructor(storage: () => Storage | null, load: () => void) {
    this.storage = storage;
    this.load = load;
  }

  /** started says that the page has started. An error ends what counts as running, also one that is not followed by a load. */
  started(): void {
    const self = this;
    setTimeout(function () {
      if (!self.broken) {
        self.count(0);
      }
    }, calm);
  }

  /** failed loads the page again soon, unless it has been a few times, and returns whether it does. */
  failed(): boolean {
    this.broken = true;
    if (this.due) {
      return true;
    }
    const before = this.count();
    // Where no count can be kept, nothing would end the loads.
    if (before >= most || this.count(before + 1) !== before + 1) {
      return false;
    }
    this.due = true;
    setTimeout(this.load, wait);
    return true;
  }

  /** count returns how often the page has been loaded again, after setting it to n if given; the most if it cannot tell. */
  private count(n?: number): number {
    try {
      const s = this.storage();
      if (!s) {
        return most;
      }
      if (n !== undefined) {
        s.setItem(key, String(n));
      }
      return Number(s.getItem(key)) || 0;
    } catch (e) {
      return most;
    }
  }
}

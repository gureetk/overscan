// SPDX-License-Identifier: AGPL-3.0-or-later

// What is on: the page asks the server for the programmes of the channels
// it shows, a few hours at a time, and keeps them (docs/api/device.md). The
// server reads its guides again as the page runs, and a guide may change,
// so the page asks again for what it was told a while ago, and shows that
// until the new answer comes.

import type { ChannelGuide, Client, Guide, Programme } from './api';
import { now, serverTime } from './time';

/** The most channels one guide call may name. */
const maxIds = 100;
/** How long an answer holds before the page asks again, in seconds. */
const life = 30 * 60;
/** The same for an answer without programmes, whose guide may not have been read yet. */
const emptyLife = 5 * 60;
/** How long a programme that has been is kept, for a channel watched behind live, in seconds. */
const pastLife = 24 * 3600;

/** Known is what the server has answered about a channel. */
interface Known {
  /** By start. */
  programmes: Programme[];
  /** The window the server has answered for, in Unix seconds. */
  from: number;
  to: number;
  /** When it gave the oldest of the answers that make up the window. */
  at: number;
  /** Whether one of them had no programmes. */
  empty: boolean;
}

/** holds says whether what the server answered is still to be believed. */
function holds(k: Known): boolean {
  // Setting the clock by the server can leave the time ahead of now.
  return Math.abs(now() - k.at) < (k.empty ? emptyLife : life);
}

export class GuideCache {
  private client: Client;
  private data: { [id: string]: Known } = {};
  private details: { [id: string]: Known } = {};
  private asking: { [key: string]: boolean } = {};

  constructor(client: Client) {
    this.client = client;
  }

  /** at returns the programme on channel id at time t, if the guide has one. */
  at(id: number, t: number): Programme | null {
    const e = this.data[id];
    if (!e) {
      return null;
    }
    for (let i = 0; i < e.programmes.length; i++) {
      const p = e.programmes[i]!;
      if (p.start <= t && t < p.stop) {
        return p;
      }
    }
    return null;
  }

  /** after returns the first programme on channel id that starts at t or later. */
  after(id: number, t: number): Programme | null {
    const e = this.data[id];
    if (!e) {
      return null;
    }
    for (let i = 0; i < e.programmes.length; i++) {
      if (e.programmes[i]!.start >= t) {
        return e.programmes[i]!;
      }
    }
    return null;
  }

  /** between returns channel id's programmes that end after from and start before to. */
  between(id: number, from: number, to: number): Programme[] {
    const e = this.data[id];
    if (!e) {
      return [];
    }
    return e.programmes.filter(function (p) {
      return p.stop > from && p.start < to;
    });
  }

  /** knows says whether the guide has asked about channel id over [from, to). */
  knows(id: number, from: number, to: number): boolean {
    const e = this.data[id];
    return !!e && e.from <= from && e.to >= to;
  }

  /** current says whether what the guide knows of channel id over [from, to) still holds. */
  private current(id: number, from: number, to: number): boolean {
    return this.knows(id, from, to) && holds(this.data[id]!);
  }

  /**
   * wantNow makes sure the guide knows what is on now and for the next hour
   * on the channels, asking the server for those it does not or was told of
   * a while ago, and calls done when it has, whether or not the server
   * answered.
   */
  wantNow(ids: number[], done: () => void): void {
    const t = now();
    const self = this;
    this.ask(
      ids.filter(function (id) {
        return !self.current(id, t, t + 3600);
      }),
      0,
      0,
      done,
    );
  }

  /** want makes sure the guide knows the channels over [from, to), then calls done. */
  want(ids: number[], from: number, to: number, done: () => void): void {
    const self = this;
    this.ask(
      ids.filter(function (id) {
        return !self.current(id, from, to);
      }),
      from,
      to,
      done,
    );
  }

  /** detailsOf returns channel id's programmes with descriptions, if the page has them. */
  detailsOf(id: number): Programme[] | null {
    const d = this.details[id];
    // Those of a while ago show until the new ones have come.
    return d && Math.abs(now() - d.at) < 2 * life ? d.programmes : null;
  }

  /**
   * wantDetails asks for channel id's programmes with descriptions, unless
   * the page has them from a short while ago, and calls done once new ones
   * have come.
   */
  wantDetails(id: number, done: () => void): void {
    const self = this;
    const key = 'd' + id;
    const d = this.details[id];
    if ((d && holds(d)) || this.asking[key]) {
      return;
    }
    this.asking[key] = true;
    this.client.call<ChannelGuide>('GET', 'channels/' + id + '/guide', null, function (err, g) {
      delete self.asking[key];
      if (err || !g) {
        return;
      }
      const list = g.programmes || [];
      self.details[id] = { programmes: list, from: g.from, to: g.to, at: now(), empty: !list.length };
      self.merge(id, list, g.from, g.to);
      done();
    });
  }

  /**
   * outdate drops channel id's programmes with descriptions if the server
   * has read the guide again since: a newer answer has others.
   */
  private outdate(id: number, programmes: Programme[]): void {
    const d = this.details[id];
    if (!d) {
      return;
    }
    const has: { [pid: string]: boolean } = {};
    for (let i = 0; i < d.programmes.length; i++) {
      has[d.programmes[i]!.id] = true;
    }
    for (let i = 0; i < programmes.length; i++) {
      const p = programmes[i]!;
      if (!has[p.id] && p.stop > d.from && p.start < d.to) {
        delete this.details[id];
        return;
      }
    }
  }

  /** forget drops what the page knows, for a new lineup. */
  forget(): void {
    this.data = {};
    this.details = {};
  }

  private ask(ids: number[], from: number, to: number, done: () => void): void {
    const self = this;
    const batches: number[][] = [];
    for (let i = 0; i < ids.length; i += maxIds) {
      batches.push(ids.slice(i, i + maxIds));
    }
    let left = 0;
    const finished = function () {
      if (--left <= 0) {
        done();
      }
    };
    for (let b = 0; b < batches.length; b++) {
      const key = batches[b]!.join(',') + '@' + from + '-' + to;
      if (this.asking[key]) {
        continue;
      }
      this.asking[key] = true;
      left++;
      const batch = batches[b]!;
      let query = 'guide?ids=' + batch.join(',');
      if (from) {
        query += '&from=' + Math.floor(from) + '&to=' + Math.ceil(to);
      }
      this.client.call<Guide>('GET', query, null, function (err, g) {
        delete self.asking[key];
        if (!err && g) {
          if (!from) {
            serverTime(g.from); // the server's now, which the box's clock may not agree with
          }
          for (let i = 0; i < batch.length; i++) {
            const id = batch[i]!;
            const list = (g.channels && g.channels[id]) || [];
            self.outdate(id, list);
            self.merge(id, list, g.from, g.to);
          }
        }
        finished();
      });
    }
    if (left === 0) {
      done();
    }
  }

  /**
   * merge takes the server's answer for channel id over [from, to). It
   * replaces what the page had there: programmes get new ids each time the
   * server reads a guide, and may have moved. An answer next to one that
   * still holds adds to it. Of others, only what has been is kept, and what
   * was on.
   */
  private merge(id: number, programmes: Programme[], from: number, to: number): void {
    const t = now();
    const e = this.data[id];
    const joins = !!e && holds(e) && to >= e.from && from <= e.to;
    // The first and the last programme can reach past the window.
    let first = from;
    let last = to;
    for (let i = 0; i < programmes.length; i++) {
      first = Math.min(first, programmes[i]!.start);
      last = Math.max(last, programmes[i]!.stop);
    }
    const all = programmes.concat(
      (e ? e.programmes : []).filter(function (p) {
        if (p.stop <= first) {
          return joins || (p.start <= t && p.stop > t - pastLife);
        }
        return joins && p.start >= last;
      }),
    );
    all.sort(function (a, b) {
      return a.start - b.start;
    });
    this.data[id] = {
      programmes: all,
      from: joins ? Math.min(from, e!.from) : from,
      to: joins ? Math.max(to, e!.to) : to,
      at: joins ? Math.min(t, e!.at) : t,
      empty: !programmes.length || (joins && e!.empty),
    };
  }
}

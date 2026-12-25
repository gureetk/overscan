// SPDX-License-Identifier: AGPL-3.0-or-later
//
// As much of a browser's document as the page's screens need to be built
// and drawn in Node.js.

class Element {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.className = '';
    this.textContent = '';
    this.html = '';
    this.style = {};
    this.children = [];
    this.attributes = {};
  }
  get innerHTML() {
    return this.html;
  }
  /** Markup is kept as text; it takes the place of the children, as in a browser. */
  set innerHTML(html) {
    this.html = html;
    this.children = [];
  }
  appendChild(child) {
    this.children.push(child);
    return child;
  }
  getAttribute(name) {
    return this.attributes[name] ?? null;
  }
  setAttribute(name, value) {
    this.attributes[name] = value;
  }
}

globalThis.document = { createElement: (tag) => new Element(tag) };

/** all returns the elements within e that show and have a class, in order. */
export function all(e, name) {
  const out = [];
  for (const c of e.children) {
    if (c.style.display === 'none') {
      continue;
    }
    if (c.className.split(' ').includes(name)) {
      out.push(c);
    }
    out.push(...all(c, name));
  }
  return out;
}

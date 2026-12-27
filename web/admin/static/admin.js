// SPDX-License-Identifier: AGPL-3.0-or-later
// Small helps for the admin's pages, which work without them: filtering
// a playlist's categories and a source's, ticking every channel or every
// category shown, marking the channel open in the panel, keeping the side
// where it was scrolled to, copying an address, closing menus and keeping
// them on the screen, keeping what is open while a page asks for itself
// again, choosing on a phone what a page shows, putting what the TV guide
// says of a programme by it, and minding what plays in the page.
// Listeners sit on the document, so they keep working when htmx replaces
// part of a page.
"use strict";

document.documentElement.classList.add("js");

// Inputs that only work with this script are hidden until it runs.
function reveal(root) {
  for (const el of root.querySelectorAll("[data-js-only]")) {
    el.hidden = false;
  }
}
reveal(document);
document.addEventListener("htmx:afterSettle", () => reveal(document));

// A filter field hides the items of its list whose names lack its text.
document.addEventListener("input", (e) => {
  const input = e.target.closest("input[data-filter]");
  if (!input) {
    return;
  }
  const list = document.querySelector(input.dataset.filter);
  if (!list) {
    return;
  }
  const text = input.value.trim().toLowerCase();
  for (const item of list.querySelectorAll("[data-name]")) {
    item.hidden = text !== "" && !item.dataset.name.toLowerCase().includes(text);
  }
});

// A button that ticks, or unticks, the boxes of its list's items that a
// filter leaves shown, such as a source's categories.
document.addEventListener("click", (e) => {
  const button = e.target.closest("button[data-tick-shown], button[data-untick-shown]");
  if (!button) {
    return;
  }
  const on = button.hasAttribute("data-tick-shown");
  const list = document.querySelector(on ? button.dataset.tickShown : button.dataset.untickShown);
  if (!list) {
    return;
  }
  for (const item of list.querySelectorAll("[data-name]")) {
    if (!item.hidden) {
      for (const box of item.querySelectorAll('input[type="checkbox"]')) {
        box.checked = on;
      }
    }
  }
});

// A button that copies its text, and says so. A page that came over plain
// HTTP has no clipboard of its own, so a field that is selected stands in.
document.addEventListener("click", async (e) => {
  const button = e.target.closest("button[data-copy]");
  if (!button) {
    return;
  }
  const text = button.dataset.copy;
  let done = false;
  try {
    await navigator.clipboard.writeText(text);
    done = true;
  } catch {
    const field = document.createElement("textarea");
    field.value = text;
    field.className = "sr";
    button.after(field);
    field.select();
    done = document.execCommand("copy");
    field.remove();
    button.focus();
  }
  const label = button.querySelector("span");
  if (label) {
    label.textContent = done ? "Copied" : "Not copied";
    setTimeout(() => {
      label.textContent = "Copy";
    }, 2000);
  }
});

// A choice of pages goes to the one chosen, as the side's links do.
document.addEventListener("change", (e) => {
  const select = e.target.closest("select[data-go]");
  if (select && select.value) {
    location.assign(select.value);
  }
});

// The boxes of the titles, and on a phone those of the channels, show once a
// button asks for them.
document.addEventListener("click", (e) => {
  const button = e.target.closest("button[data-select-rows]");
  if (!button) {
    return;
  }
  const on = button.getAttribute("aria-pressed") !== "true";
  button.setAttribute("aria-pressed", on);
  button.dataset.words ??= button.textContent;
  button.textContent = on ? "Done" : button.dataset.words;
  document.querySelector("#lineup-results, #library-results")?.classList.toggle("picking", on);
  if (!on) {
    document.querySelector("#bulk")?.reset();
  }
});

// Enter in a field that has a button of its own clicks that button rather
// than the form's.
document.addEventListener("keydown", (e) => {
  const field = e.key === "Enter" ? e.target.closest("input[data-enter]") : null;
  if (field) {
    e.preventDefault();
    document.querySelector(field.dataset.enter)?.click();
  }
});

// A list at the side that scrolls by itself stays where it was when htmx
// brings the page again, and shows the item that is open.
const scrolled = {};
function keepScroll(first) {
  for (const el of document.querySelectorAll("[data-keep-scroll]")) {
    const key = el.dataset.keepScroll;
    if (key in scrolled) {
      el.scrollTop = scrolled[key];
    } else if (first) {
      const open = el.querySelector('[aria-current="page"]');
      if (open && open.offsetTop > el.clientHeight - 80) {
        el.scrollTop = open.offsetTop - el.clientHeight / 2;
      }
    }
  }
}
document.addEventListener("htmx:beforeSwap", () => {
  for (const el of document.querySelectorAll("[data-keep-scroll]")) {
    scrolled[el.dataset.keepScroll] = el.scrollTop;
  }
});
document.addEventListener("htmx:afterSwap", () => keepScroll(false));
keepScroll(true);

// A part of a page that asks for itself again waits while a field in it has
// the focus, and what is open in it stays open.
document.addEventListener("htmx:beforeRequest", (e) => {
  const at = document.activeElement;
  const part = e.detail.elt;
  if (!part.hasAttribute("data-poll")) {
    return;
  }
  // The TV guide waits while anything in it has the focus or is open.
  const busy = part.id === "tv-guide" ? part.contains(at) || part.querySelector(".programme") : part.contains(at) && at.matches("select, input");
  if (busy) {
    e.preventDefault();
  }
});
let keptOpen = [];
document.addEventListener("htmx:beforeSwap", () => {
  keptOpen = [...document.querySelectorAll("details[data-keep-open][open]")].map((d) => d.id);
});
document.addEventListener("htmx:afterSwap", () => {
  for (const id of keptOpen) {
    document.getElementById(id)?.setAttribute("open", "");
  }
});

// The box at the head of the channels ticks or unticks them all, and shows
// whether some are ticked.
function channelBoxes() {
  return document.querySelectorAll('input[form="bulk"][name="ids"]');
}
document.addEventListener("change", (e) => {
  const all = e.target.closest("input[data-tick-all]");
  if (all) {
    for (const box of channelBoxes()) {
      box.checked = all.checked;
    }
    return;
  }
  if (e.target.matches('input[form="bulk"][name="ids"]')) {
    const head = document.querySelector("input[data-tick-all]");
    if (head) {
      const boxes = [...channelBoxes()];
      const ticked = boxes.filter((b) => b.checked).length;
      head.checked = ticked === boxes.length;
      head.indeterminate = ticked > 0 && ticked < boxes.length;
    }
  }
  // A select that acts as soon as it changes: it submits its form, through
  // the button whose action it names if it names one. A click on that
  // button, hidden or not, is what htmx reads the action from.
  const auto = e.target.closest("select[data-autosubmit]");
  if (auto && auto.form) {
    const action = auto.dataset.autosubmit;
    const button = action ? auto.form.querySelector(`button[name="action"][value="${action}"]`) : null;
    if (button) {
      button.click();
    } else {
      auto.form.requestSubmit();
    }
  }
});
document.addEventListener("reset", (e) => {
  if (e.target.id === "bulk") {
    const head = document.querySelector("input[data-tick-all]");
    if (head) {
      head.checked = false;
      head.indeterminate = false;
    }
  }
});

// Opening a channel, a device or a title in the panel marks its row, or its
// poster, and a list that asks for itself again keeps the mark, as posters
// keep their boxes.
const openable = "tr, .posters > li";
const opened = "tr.open, .posters > li.open";
document.addEventListener("htmx:afterSwap", () => {
  if (document.querySelector("aside.drawer") && !document.querySelector(opened)) {
    for (const link of document.querySelectorAll("a.entry-link")) {
      if (link.href === location.href) {
        link.closest(openable)?.classList.add("open");
      }
    }
  }
  if (document.querySelector('button[data-select-rows][aria-pressed="true"]')) {
    document.querySelector("#lineup-results, #library-results")?.classList.add("picking");
  }
});
document.addEventListener("click", (e) => {
  const link = e.target.closest("a.entry-link");
  if (link) {
    for (const row of document.querySelectorAll(opened)) {
      row.classList.remove("open");
    }
    link.closest(openable)?.classList.add("open");
  }
  // A click outside an open menu closes it.
  for (const menu of document.querySelectorAll("details.popover[open]")) {
    if (!menu.contains(e.target)) {
      menu.open = false;
    }
  }
});

// Escape closes the open menus, and gives the focus back to their buttons.
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") {
    return;
  }
  for (const menu of document.querySelectorAll("details.popover[open]")) {
    menu.open = false;
    menu.querySelector("summary")?.focus();
  }
});

// An open menu stays on the screen, and no panel around it cuts it off: it
// is placed in the window, lined up with its button as the styles line it
// up, moved in from the window's edges, and put above the button when there
// is more room there. It keeps that side while it is open, so that what
// grows in it, such as a search's results, does not make it jump. It
// follows its button as the page scrolls, and closes once the button is out
// of sight. Without this script, a menu opens where the styles put it.
const menuEdge = 8;
const menuGap = 6;
const placedStyles = ["position", "top", "left", "right", "bottom", "maxHeight", "overflowY"];

function unplace(menu) {
  for (const p of placedStyles) {
    menu.style[p] = "";
  }
}

function forget(menu) {
  unplace(menu);
  delete menu.dataset.side;
}

// Whether a box is out of sight: off the window, or scrolled out of a panel.
function outOfSight(el) {
  const r = el.getBoundingClientRect();
  if (r.width === 0 && r.height === 0) {
    return true;
  }
  const vw = document.documentElement.clientWidth;
  const vh = document.documentElement.clientHeight;
  if (r.bottom <= 0 || r.top >= vh || r.right <= 0 || r.left >= vw) {
    return true;
  }
  for (let a = el.parentElement; a && a !== document.body; a = a.parentElement) {
    const cs = getComputedStyle(a);
    if (cs.overflowX === "visible" && cs.overflowY === "visible") {
      continue;
    }
    const p = a.getBoundingClientRect();
    if (r.bottom <= p.top || r.top >= p.bottom || r.right <= p.left || r.left >= p.right) {
      return true;
    }
  }
  return false;
}

function placeMenu(details, opening) {
  const summary = details.querySelector(":scope > summary");
  const menu = details.querySelector(":scope > .menu");
  if (!summary || !menu) {
    return;
  }
  unplace(menu);
  if (outOfSight(summary)) {
    details.open = false;
    return;
  }
  const s = summary.getBoundingClientRect();
  // Where the styles put it: under the button or over it, and lined up
  // with its left edge or its right.
  const styled = menu.getBoundingClientRect();
  const alignRight = Math.abs(styled.right - s.right) < Math.abs(styled.left - s.left);
  const up = styled.bottom <= s.top + 1;
  menu.style.position = "fixed";
  menu.style.top = "0px";
  menu.style.left = "0px";
  menu.style.right = "auto";
  menu.style.bottom = "auto";
  // At 0, 0 the menu shows where the window's corner is for it.
  const m = menu.getBoundingClientRect();
  const vw = document.documentElement.clientWidth;
  const vh = document.documentElement.clientHeight;
  let x = alignRight ? s.right - m.width : s.left;
  x = Math.max(menuEdge, Math.min(x, vw - menuEdge - m.width));
  const below = vh - menuEdge - (s.bottom + menuGap);
  const above = s.top - menuGap - menuEdge;
  let goUp = menu.dataset.side === "up";
  if (opening || !menu.dataset.side) {
    goUp = up ? m.height <= above || above > below : m.height > below && above > below;
    menu.dataset.side = goUp ? "up" : "down";
  }
  const room = goUp ? above : below;
  let height = m.height;
  if (height > room) {
    height = Math.max(room, 0);
    menu.style.maxHeight = `${height}px`;
    menu.style.overflowY = "auto";
  }
  const y = goUp ? s.top - menuGap - height : s.bottom + menuGap;
  menu.style.left = `${Math.round(x - m.left)}px`;
  menu.style.top = `${Math.round(y - m.top)}px`;
}

function placeOpenMenus() {
  for (const details of document.querySelectorAll("details.popover[open]")) {
    placeMenu(details);
  }
}

let placing = false;
function placeSoon() {
  if (placing) {
    return;
  }
  placing = true;
  requestAnimationFrame(() => {
    placing = false;
    placeOpenMenus();
  });
}

// A details element's toggle does not bubble, so it is caught on its way down.
document.addEventListener("toggle", (e) => {
  const details = e.target;
  if (!(details instanceof HTMLDetailsElement) || !details.classList.contains("popover")) {
    return;
  }
  if (details.open) {
    placeMenu(details, true);
  } else {
    const menu = details.querySelector(":scope > .menu");
    if (menu) {
      forget(menu);
    }
  }
}, true);
window.addEventListener("resize", placeSoon);
document.addEventListener("scroll", placeSoon, { capture: true, passive: true });
document.addEventListener("htmx:afterSettle", placeSoon);
placeOpenMenus();

// What the TV guide says of a programme stands by it: under it, or over it
// where the window ends, and within the guide's sides. It takes the focus as
// it opens; Escape closes it and gives the focus back. On a phone the styles
// keep it at the bottom.
function placeProgramme() {
  const card = document.querySelector(".programme");
  const by = card && document.querySelector(card.dataset.by);
  if (!by) {
    return;
  }
  card.removeAttribute("style");
  if (matchMedia("(max-width: 58rem)").matches) {
    return;
  }
  const guide = card.closest(".tv-guide");
  card.style.position = "absolute";
  card.style.right = "auto";
  card.style.bottom = "auto";
  const g = guide.getBoundingClientRect();
  const b = by.getBoundingClientRect();
  const width = card.offsetWidth;
  const height = card.offsetHeight;
  const left = Math.max(0, Math.min(b.left - g.left, g.width - width));
  const below = document.documentElement.clientHeight - b.bottom;
  const over = below < height + menuEdge && b.top > below;
  card.style.left = `${Math.round(left)}px`;
  card.style.top = `${Math.round((over ? b.top - height - menuGap : b.bottom + menuGap) - g.top)}px`;
}
// The bar that says what a change did goes when it is closed (D197).
document.addEventListener("click", (e) => e.target.closest("[data-close-did]")?.closest(".did").remove());

document.addEventListener("click", (e) => {
  const show = e.target.closest(".tv-rows .show");
  const closing = e.target.closest(".programme [data-close]");
  if (show || closing) {
    for (const el of document.querySelectorAll(".tv-rows .picked")) {
      el.classList.remove("picked");
    }
  }
  show?.classList.add("picked");
});
document.addEventListener("htmx:afterSwap", (e) => {
  placeProgramme();
  if (e.detail.target?.id === "programme") {
    document.querySelector(".programme")?.focus({ preventScroll: true });
  }
});
document.addEventListener("keydown", (e) => {
  const close = e.key === "Escape" && document.querySelector(".programme [data-close]");
  if (close) {
    const show = document.querySelector(close.closest(".programme").dataset.by);
    close.click();
    show?.focus();
  }
});
window.addEventListener("resize", placeProgramme);
// The one that a link opens, such as the search's, may be far down.
const pickedShow = document.querySelector(".tv-rows .picked");
if (pickedShow && outOfSight(pickedShow)) {
  pickedShow.scrollIntoView({ block: "center" });
}
placeProgramme();

// The search opens over the page from the bar's field or by the / key. What
// it found is gone through with the arrows, and Enter opens the one that is
// picked: at first the best answer.
const searchBox = document.getElementById("search");

function openSearch() {
  if (!searchBox || searchBox.open) {
    return;
  }
  for (const menu of document.querySelectorAll("details.popover[open]")) {
    menu.open = false;
  }
  searchBox.showModal();
  searchBox.querySelector("input").select();
}

function pickHit(hit) {
  const input = searchBox.querySelector("input");
  for (const other of searchBox.querySelectorAll('.hit[aria-selected="true"]')) {
    other.removeAttribute("aria-selected");
  }
  input.setAttribute("aria-expanded", String(Boolean(hit)));
  if (!hit) {
    input.removeAttribute("aria-activedescendant");
    return;
  }
  hit.setAttribute("aria-selected", "true");
  input.setAttribute("aria-activedescendant", hit.id);
  hit.scrollIntoView({ block: "nearest" });
}

document.addEventListener("keydown", (e) => {
  if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey || e.target.closest("input, select, textarea, [contenteditable]")) {
    return;
  }
  e.preventDefault();
  openSearch();
});
document.addEventListener("click", (e) => {
  if (e.target.closest("[data-search]") && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
    e.preventDefault();
    openSearch();
  } else if (searchBox?.open && (e.target === searchBox || e.target.closest("[data-search-close], .hit"))) {
    // The backdrop is the box itself, its content is within it.
    searchBox.close();
  }
});
searchBox?.addEventListener("keydown", (e) => {
  if (e.isComposing || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) {
    return;
  }
  const hits = [...searchBox.querySelectorAll(".hit")];
  if (hits.length === 0) {
    return;
  }
  e.preventDefault();
  const at = hits.findIndex((hit) => hit.getAttribute("aria-selected") === "true");
  pickHit(hits[(at + (e.key === "ArrowDown" ? 1 : hits.length - 1)) % hits.length]);
});
searchBox?.addEventListener("submit", (e) => {
  // Before the answer to what was typed last, the page of the search shows it.
  const hit = searchBox.querySelector('.hit[aria-selected="true"]');
  if (hit && searchBox.dataset.query === searchBox.querySelector("input").value) {
    e.preventDefault();
    hit.click();
  }
});
document.addEventListener("htmx:afterSwap", (e) => {
  if (e.detail.target?.id === "search-hits") {
    searchBox.dataset.query = new URLSearchParams(e.detail.pathInfo.finalRequestPath.split("?")[1]).get("q");
    pickHit(searchBox.querySelector(".hit"));
  }
});

// What plays in the page (D201). The browser says what it plays by itself;
// the server hears when the player leaves the page, so that the source's
// stream is given back at once; and what has stopped can play again.
const pausedFor = 25000; // for longer, what the server made ahead may be gone
const slowStart = 12000; // a browser that shows nothing by then may never say so
let watching = null;

function canPlay() {
  const video = document.createElement("video");
  const can = [];
  if (video.canPlayType("application/vnd.apple.mpegurl")) {
    can.push("hls");
  }
  if (video.canPlayType('video/x-matroska; codecs="avc1.64001f, mp4a.40.2"')) {
    can.push("matroska");
  }
  return can.join(" ") || "neither";
}
document.addEventListener("htmx:configRequest", (e) => {
  if ("can" in e.detail.parameters) {
    e.detail.parameters.can = canPlay();
    if (watching) {
      e.detail.parameters.stop = watching.dataset.watch;
    }
  }
});

function stopWatching(key) {
  fetch("/admin/watch/stop", {
    method: "POST",
    keepalive: true,
    headers: { ...JSON.parse(document.body.getAttribute("hx-headers")), "HX-Request": "true" },
    body: new URLSearchParams({ stop: key }),
  }).catch(() => {});
}
// A player that has left the page goes on asking for more until it is told
// to stop.
function letGo(player) {
  const video = player?.querySelector("video");
  video?.removeAttribute("src");
  video?.load();
}
document.addEventListener("htmx:beforeSwap", (e) => {
  if (e.detail.pathInfo?.requestPath.startsWith("/admin/watch/")) {
    letGo(watching);
    watching = null; // the request has stopped it already
  }
});
document.addEventListener("htmx:afterSettle", () => {
  const now = document.querySelector(".watch");
  if (watching && watching !== now && !watching.isConnected) {
    stopWatching(watching.dataset.watch);
    letGo(watching);
  }
  if (now && now !== watching) {
    const video = now.querySelector("video");
    video.focus({ preventScroll: true });
    setTimeout(() => {
      if (video.isConnected && video.readyState === 0) {
        sayOver(video);
      }
    }, slowStart);
  }
  watching = now;
});
document.addEventListener("htmx:afterRequest", (e) => {
  // It started after the page had gone on to something else.
  const started = e.detail.target?.isConnected === false && /data-watch="([^"]+)"/.exec(e.detail.xhr.responseText);
  if (started) {
    stopWatching(started[1]);
  }
});
window.addEventListener("pagehide", () => {
  if (watching) {
    stopWatching(watching.dataset.watch);
  }
});

// Where a title is: from where it was asked for, and on from there.
function watchedTo(video) {
  const from = video.closest(".watch").querySelector("[name=from]");
  return Number(from.dataset.from) + video.currentTime;
}
function clockOf(seconds) {
  const n = Math.floor(seconds);
  const two = (v) => String(v).padStart(2, "0");
  const minutes = Math.floor(n / 60);
  return minutes < 60 ? `${minutes}:${two(n % 60)}` : `${Math.floor(minutes / 60)}:${two(minutes % 60)}:${two(n % 60)}`;
}
function playAgain(video) {
  const form = video.closest(".watch").querySelector(".watch-again");
  form.elements.from.value = watchedTo(video);
  form.requestSubmit();
}
// A media element's events do not bubble, so they are caught on their way
// down.
function onVideo(type, does) {
  document.addEventListener(type, (e) => {
    if (e.target.matches?.(".watch video")) {
      does(e.target);
    }
  }, true);
}
onVideo("timeupdate", (video) => {
  const from = video.closest(".watch").querySelector("[name=from]");
  if (from.matches(":active, [data-moving]")) {
    return;
  }
  from.value = watchedTo(video);
  const said = video.closest(".watch").querySelector("output");
  if (said) {
    said.textContent = clockOf(watchedTo(video));
  }
});
function sayOver(video) {
  const over = video.closest(".watch").querySelector(".watch-over");
  if (video.currentTime === 0) {
    over.querySelector("span").textContent = "It did not come, or this browser cannot play it.";
  }
  over.hidden = false;
  video.dataset.over = "";
  video.pause();
}
onVideo("error", sayOver);
onVideo("playing", (video) => {
  video.closest(".watch").querySelector(".watch-over").hidden = true;
});
// A browser goes on asking for the playlist of a stream that has ended, and
// says nothing of it, so the page asks too while nothing comes.
async function lookAfter(video) {
  const at = video.currentTime;
  for (;;) {
    await new Promise((done) => setTimeout(done, 4000));
    if (!video.isConnected || video.paused || video.currentTime !== at) {
      break;
    }
    const answer = await fetch(video.currentSrc, { cache: "no-store" }).catch(() => null);
    if (!answer?.ok && video.isConnected) {
      sayOver(video);
      break;
    }
  }
  delete video.dataset.waits;
}
onVideo("waiting", (video) => {
  if (!("waits" in video.dataset) && video.currentSrc.endsWith(".m3u8")) {
    video.dataset.waits = "";
    lookAfter(video);
  }
});
onVideo("pause", (video) => {
  video.dataset.paused = Date.now();
});
onVideo("play", (video) => {
  // A title's own file goes on from where it is.
  const long = video.dataset.paused && Date.now() - video.dataset.paused > pausedFor && video.currentSrc.endsWith(".m3u8");
  if (long || "over" in video.dataset) {
    playAgain(video);
  }
  delete video.dataset.paused;
});
document.addEventListener("input", (e) => {
  if (e.target.matches(".watch-moves input")) {
    e.target.dataset.moving = "";
    e.target.closest(".watch-moves").querySelector("output").textContent = clockOf(e.target.value);
  }
});
document.addEventListener("change", (e) => {
  if (e.target.matches(".watch-moves input")) {
    e.target.form.requestSubmit();
  }
});

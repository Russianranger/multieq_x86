'use strict';
// Game Mode: the window is used with a controller. The program that shows it
// reads the controller (internal/pad) and passes on what happens. The keys that
// a controller layout for EverQuest sends work as well, and so do the mouse and
// the touchscreen.
//
// One control is highlighted. The directions go to the next one, A chooses it
// and B goes back. Text is typed with Steam's on-screen keyboard.
(() => {
const {name, state, view, setView, go, post, popup, para, el, fail, helpMenu, chooseWorld, serverAction, areas, browser} = window.MultiEQ;
const $ = id => document.getElementById(id);
const body = document.body;
const header = document.querySelector('.launcher-header');

// ---- what can be highlighted ----------------------------------------------
const controls = 'button,a[href],input,select,textarea,summary,li[tabindex],tr[tabindex],pre[tabindex]';
const isText = n => n.matches('textarea,input:not([type=checkbox])');
const usable = n => n.isConnected && !n.disabled && n.checkVisibility({visibilityProperty: true}) && !n.closest('#pad-hints');
// The part that is marked: a tick box is small, its text belongs to it.
const mark = n => n.closest('label.check') || n;

// The open dialogs, the top one last: only that one can be used.
let layers = [];
const top = () => layers.at(-1);
const inReach = n => top() ? top().contains(n) : !n.closest('dialog');
const targets = () => [...(top() || body).querySelectorAll(controls)].filter(n => inReach(n) && usable(n));

let on = null;     // the control that is highlighted
let place = null;  // where it was, to find its successor when it is drawn again
let wish = null;   // it cannot be used for now; the highlight goes back to it
let typing = null; // the field that text goes into

function setOn(n, focused) {
  if (on && on !== n) mark(on).classList.remove('pad-on');
  const d = n && n.closest('dialog');
  if (on && d && on.closest('dialog') !== d) cameFrom.set(d, before(on));
  on = n;
  if (!n) return;
  mark(n).classList.add('pad-on');
  const box = n.closest('[id]:not(' + controls + ')') || body;
  place = {id: n.id, box, index: [...box.querySelectorAll(controls)].filter(usable).indexOf(n), at: mark(n).getBoundingClientRect()};
  if (!focused) {
    // A field that has the focus takes keys. It gets it when it is chosen.
    if (!isText(n) && !n.matches('select')) n.focus({preventScroll: true});
    else if (document.activeElement && document.activeElement !== n) document.activeElement.blur();
  }
  reveal(n);
  hints();
}
// What was highlighted before a dialog opened. One dialog may follow another.
const cameFrom = new WeakMap();
function before(n) {
  while (n && n.closest('dialog') && !n.closest('dialog').open) n = cameFrom.get(n.closest('dialog'));
  return n;
}

function reveal(n) {
  if (typing) return;
  // The first controls of a page: its heading should be seen, too.
  if (!n.closest('dialog,.launcher-header') && n.getBoundingClientRect().bottom + scrollY < innerHeight * 0.75) scrollTo(0, 0);
  mark(n).scrollIntoView({block: 'nearest', inline: 'nearest'});
}

// begin is what a page or a dialog starts with.
function begin() {
  const d = top();
  const first = list => list.map(s => (d || body).querySelector(s)).find(n => n && usable(n) && inReach(n));
  if (d) {
    return (d.id === 'confirm' && $('confirm-ok').classList.contains('danger') ? d.querySelector('button.secondary') : null)
      || first(['.candidates button[aria-current=true]', '.candidates button:not(:disabled)', '.field input', '.guide-topics button.active', '.buttons button:not(:disabled)']) || targets()[0];
  }
  if (view() === 'player') return first(['#home-cta', '#home-secondary', '#home button']) || targets()[0];
  if (body.dataset.scene === 'play') return first(['#play-candidates button:not(:disabled)', '#play-primary', '#play-secondary', '.primary-nav button.active']) || targets()[0];
  return first(['.secondary-nav:not([hidden]) button.active']) || targets()[0];
}

// dialogs takes in which are open, and reports the one that opened or closed.
function dialogs() {
  const open = [...document.querySelectorAll('dialog[open]')];
  const opened = open.filter(d => !layers.includes(d)).at(-1), closed = layers.filter(d => !d.open).at(-1);
  layers = [...layers.filter(d => d.open), ...open.filter(d => !layers.includes(d))];
  if (opened || closed) showHints();
  return {opened, closed};
}

// check runs after every change of the page: what was highlighted may be gone.
function check() {
  const {opened, closed} = dialogs();
  if (opened && !(typing && opened.contains(typing))) { setOn(begin() || null); return; }
  if (closed && !opened) {
    const back = cameFrom.get(closed);
    if (back && usable(back) && inReach(back)) { setOn(back); return; }
  }
  if (typing && !usable(typing)) stopTyping();
  if (on && usable(on) && inReach(on)) {
    if (wish && wish !== on && usable(wish) && inReach(wish)) { const back = wish; wish = null; setOn(back); return; }
    if (!mark(on).classList.contains('pad-on')) mark(on).classList.add('pad-on');
    hints();
    return;
  }
  const lost = on;
  if (lost && lost.isConnected && inReach(lost) && lost.disabled && !wish) wish = lost;
  let next = null;
  if (place && place.box.isConnected && inReach(place.box) && place.box.id !== 'browser-list') {
    next = place.id && $(place.id);
    if (!next || !usable(next)) {
      const list = [...place.box.querySelectorAll(controls)].filter(n => usable(n) && inReach(n));
      next = lost && lost.disabled ? nearest(place.at, list) : list[Math.min(place.index, list.length - 1)];
    }
  }
  setOn(next || begin() || null);
  hints();
}
function nearest(at, list) {
  let best = null, least = Infinity;
  for (const n of list) {
    const b = mark(n).getBoundingClientRect();
    const d = gap(at.left, at.right, b.left, b.right) + 2 * gap(at.top, at.bottom, b.top, b.bottom);
    if (d < least) { least = d; best = n; }
  }
  return best;
}
new MutationObserver(check).observe(body, {subtree: true, childList: true, attributes: true, attributeFilter: ['disabled', 'hidden', 'open', 'class', 'data-view', 'data-scene']});

// The dialog of the player view goes on with something else.
new MutationObserver(() => {
  if (top() !== $('home-dialog')) return;
  showHints();
  if (!typing) setOn(begin());
}).observe($('home-dialog-options'), {childList: true});

// Another folder is shown: start at the one that was left, or use this one
// when it is the game's.
let folder = '';
new MutationObserver(() => {
  const list = [...$('browser-list').querySelectorAll('li[tabindex]')], was = folder;
  folder = browser.path;
  if (!top() || top().id !== 'browser' || typing) return;
  setOn(browser.listing.game && browser.mode === 'folder' ? $('browser-choose') : list.find(n => n.title === was) || list[0] || $('browser-up'));
}).observe($('browser-list'), {childList: true});

// ---- moving --------------------------------------------------------------------
// gap is how far two stretches are apart; 0 when they overlap.
const gap = (a1, a2, b1, b2) => Math.max(0, b1 - a2, a1 - b2);
const groups = '.launcher-header,nav,.browser-list,.card,.readiness-hero,.rule-category,.runtime-toolbar,.profile-selector,#home,#notice,#activity';

// boxes measures controls as far as they can be seen from the one at from: a
// list that scrolls shows only a part of itself, unless from is in it.
function boxes(from) {
  const clips = new Map();
  const clip = p => {
    if (!p || p === body || p.contains(from)) return null;
    if (clips.has(p)) return clips.get(p);
    let c = clip(p.parentElement);
    if (p.tagName !== 'DIALOG' && getComputedStyle(p).overflowY !== 'visible') {
      const r = p.getBoundingClientRect();
      c = c ? {left: Math.max(c.left, r.left), right: Math.min(c.right, r.right), top: Math.max(c.top, r.top), bottom: Math.min(c.bottom, r.bottom)} : r;
    }
    clips.set(p, c);
    return c;
  };
  return n => {
    const r = mark(n).getBoundingClientRect(), c = clip(n.parentElement);
    const b = {left: r.left, right: r.right, top: r.top, bottom: r.bottom};
    if (c) { b.left = Math.max(b.left, c.left); b.right = Math.min(b.right, c.right); b.top = Math.max(b.top, c.top); b.bottom = Math.min(b.bottom, c.bottom); }
    // The header stays in sight, but it belongs above the page.
    if (header.contains(n)) { b.top -= scrollY; b.bottom -= scrollY; }
    return b.right - b.left > 3 && b.bottom - b.top > 3 ? b : null;
  };
}

function next(dir) {
  const measure = boxes(on), a = measure(on);
  if (!a) return null;
  const vertical = dir === 'up' || dir === 'down';
  const group = on.closest(groups);
  let best = null, least = Infinity;
  for (const n of targets()) {
    const b = n !== on && measure(n);
    if (!b) continue;
    const tabs = vertical && n.closest('nav');
    if (tabs && !tabs.contains(on)) { const r = tabs.getBoundingClientRect(); b.left = r.left; b.right = r.right; } // entered at the open one
    const ahead = {up: a.top - b.bottom, down: b.top - a.bottom, left: a.left - b.right, right: b.left - a.right}[dir];
    const small = vertical ? Math.min(a.bottom - a.top, b.bottom - b.top) : Math.min(a.right - a.left, b.right - b.left);
    if (ahead < -0.4 * small) continue; // beside this one, or behind it
    const aside = vertical ? gap(a.left, a.right, b.left, b.right) : gap(a.top, a.bottom, b.top, b.bottom);
    if (!vertical && aside > 40) continue;
    // Up and down stay in a card for as long as it goes on, and miss no row.
    const same = group && n.closest(groups) === group;
    let score = Math.max(0, ahead) + (vertical ? Math.min(2 * aside, same ? 120 : 300) + 0.05 * Math.abs(a.left - b.left) : 3 * aside + 0.1 * Math.abs(a.top - b.top));
    if (vertical && group && !same) score += 5000;
    if (score < least) { least = score; best = n; }
  }
  const nav = best && best.closest('nav');
  if (nav && vertical && !nav.contains(on)) best = [...nav.querySelectorAll('.active')].find(usable) || best;
  return best;
}

function move(dir) {
  wish = null;
  if (!on || !usable(on)) { check(); return; }
  const n = next(dir);
  if (dir === 'left' || dir === 'right') { if (n) setOn(n); return; }
  const way = dir === 'up' ? -1 : 1;
  if (n) {
    // What lies between is there to be read.
    const b = mark(n).getBoundingClientRect();
    const far = way > 0 ? b.top - innerHeight : -b.bottom;
    if (far < innerHeight * 0.5 || header.contains(n) || !scroll(way * innerHeight * 0.55)) setOn(n);
    return;
  }
  scroll(way * innerHeight * 0.4);
}

// scroll moves what the highlight is in, or else the page. It reports whether
// that moved.
function scroll(by) {
  for (let p = on; ; p = p.parentElement) {
    if (!p || p === body) p = document.scrollingElement;
    if (p === document.scrollingElement && top()) return false;
    const room = by > 0 ? p.scrollHeight - p.clientHeight - p.scrollTop > 1 : p.scrollTop > 1;
    if (room && (p === document.scrollingElement || /auto|scroll/.test(getComputedStyle(p).overflowY))) { p.scrollBy(0, by); return true; }
    if (p === document.scrollingElement) return false;
  }
}
let speed = 0, scrolling = 0;
function scrollAt(v) {
  speed = v;
  if (scrolling || !v) return;
  let last = performance.now();
  const step = now => {
    if (!speed || away()) { scrolling = 0; return; }
    scroll(speed * Math.abs(speed) * 1.7 * Math.min(50, now - last));
    last = now;
    scrolling = requestAnimationFrame(step);
  };
  scrolling = requestAnimationFrame(step);
}

// ---- choosing --------------------------------------------------------------------
function choose() {
  const n = on;
  if (!n || !usable(n)) { check(); return; }
  if (n.matches('select')) pick(n);
  else if (isText(n)) n.focus(); // see focusin
  else if (n.closest('.browser-list')) n.dispatchEvent(new MouseEvent('dblclick', {bubbles: true}));
  else n.click();
}

// A list to choose from in place of the system's, which opens a window of its
// own that a controller cannot use.
const picker = el('dialog', {id: 'pad-pick', 'aria-labelledby': 'pad-pick-title'}, el('h3', {id: 'pad-pick-title'}), el('div', {class: 'candidates'}));
body.append(picker);
function pick(sel) {
  const label = sel.labels && sel.labels[0];
  $('pad-pick-title').textContent = (label ? label.firstChild.textContent : sel.getAttribute('aria-label')) || 'Choose';
  picker.lastChild.replaceChildren(...[...sel.options].map(o => el('button', {type: 'button', class: 'secondary', disabled: o.disabled, 'aria-current': o.selected ? 'true' : null, text: o.text, onclick: () => {
    picker.close();
    const now = sel.isConnected ? sel : $(sel.id); // it may have been drawn again
    if (!now || now.value === o.value) return;
    now.value = o.value;
    for (const type of ['input', 'change']) now.dispatchEvent(new Event(type, {bubbles: true}));
  }})));
  setOn(sel);
  picker.showModal();
}
document.addEventListener('mousedown', e => {
  const sel = e.target.closest && e.target.closest('select');
  if (sel && !sel.disabled) { e.preventDefault(); pick(sel); }
}, true);

// Addresses are for a browser, on another device or in Desktop Mode.
document.addEventListener('click', e => {
  const a = e.target.closest && e.target.closest('a[href]');
  if (!a || a.origin === location.origin) return;
  e.preventDefault();
  popup('Open this in a browser', [para('MultiEQ shows no other pages here. The address is:'), el('p', {class: 'example', text: a.href})]);
}, true);

// ---- typing --------------------------------------------------------------------------
const keyboard = open => {
  const r = open ? typing.getBoundingClientRect() : {};
  const px = v => Math.round((v || 0) * devicePixelRatio);
  post('/api/gamemode/keyboard', {window: name, open, x: px(r.x), y: px(r.y), width: px(r.width), height: px(r.height), lines: open && typing.matches('textarea')}).catch(() => {});
};
document.addEventListener('focusin', e => {
  const n = e.target;
  if (!n.matches(controls)) return;
  if (isText(n)) {
    if (n !== typing) {
      typing = n;
      body.dataset.typing = '';
      if (n.select && !n.matches('textarea')) n.select();
      n.scrollIntoView({block: 'start'}); // the keyboard covers what is below
      keyboard(true);
    }
  } else if (typing) endTyping();
  if (n !== on) setOn(n, true);
  hints();
});
document.addEventListener('focusout', e => { if (e.target === typing && document.hasFocus()) endTyping(); });
function endTyping() {
  if (!typing) return;
  typing = null;
  delete body.dataset.typing;
  keyboard(false);
  hints();
}
function stopTyping() {
  const n = typing;
  endTyping();
  n.blur();
  if (usable(n) && inReach(n)) setOn(n);
}
// Enter goes on: to the next empty field of a form, to the button beside the
// field, or it does what it does in this field.
function enter(e) {
  const n = typing;
  if (n.matches('textarea')) return;
  const form = n.closest('dialog,form') || n.parentElement;
  const fields = [...form.querySelectorAll('input')].filter(f => isText(f) && usable(f));
  const empty = fields.slice(fields.indexOf(n) + 1).find(f => !f.value);
  if (n.closest('.field,form') && empty) { e.preventDefault(); e.stopImmediatePropagation(); empty.focus(); return; }
  setTimeout(() => {
    if (typing === n) stopTyping();
    const bar = n.closest('.path-bar');
    const beside = bar && inReach(bar) && [...bar.querySelectorAll('button')].filter(usable).at(-1);
    if (beside && on === n) setOn(beside);
  });
}

// ---- going back -----------------------------------------------------------------------
function back() {
  if (typing) { stopTyping(); return; }
  const d = top();
  if (d) { if (d.id !== 'pad-closing') d.close(); return; }
  const n = $('notice');
  if (!n.hidden && (n.classList.contains('error') || n.classList.contains('warn'))) { n.hidden = true; return; }
  for (const toggle of ['world-toggle', 'controls-toggle']) {
    if ($(toggle).getAttribute('aria-expanded') === 'true' && usable($(toggle))) { $(toggle).click(); setOn($(toggle)); return; }
  }
  if (view() === 'advanced') { setView('player', true); setOn(begin()); return; }
  leave();
}

function leave() {
  const st = state();
  if (st && st.snapshot.client.running > 0) {
    popup('EverQuest is still open', [para('Camp out and leave the game first. MultiEQ saves and closes your world then.'), para('To go back to the game, press the STEAM button and choose its window.')]);
    return;
  }
  const up = st && st.snapshot.server.state !== 'stopped';
  popup('Close MultiEQ?', [para(up ? 'Your world is saved and stopped first.' : st && st.activity.busy ? 'What MultiEQ is doing now is stopped first.' : 'Your world is saved and stopped.')],
    [['Close MultiEQ', close, true], ['Stay', null]]);
}
const closing = el('dialog', {id: 'pad-closing'}, el('h3', {text: 'Closing MultiEQ'}), el('p'));
closing.addEventListener('cancel', e => e.preventDefault());
body.append(closing);
// close has the world save while the window can still say so. The part of
// MultiEQ that runs the world would do it by itself, too.
async function close() {
  closing.lastChild.textContent = 'One moment…';
  closing.showModal();
  const quiet = () => !state() || !state().activity.busy;
  const wait = async ok => {
    for (const end = Date.now() + 5 * 60000; !ok() && Date.now() < end;) {
      const a = state() && state().activity;
      if (a && a.busy) closing.lastChild.textContent = a.status || a.title || 'One moment…';
      await new Promise(done => setTimeout(done, 200));
    }
  };
  try {
    if (!quiet()) { await post('/api/cancel').catch(() => {}); await wait(quiet); }
    if (state() && state().snapshot.server.state !== 'stopped') {
      closing.lastChild.textContent = 'Saving your world…';
      await post('/api/server/stop', {});
      await new Promise(done => setTimeout(done, 400));
      await wait(quiet);
    }
    await post('/api/gamemode/leave', {window: name});
    setTimeout(() => { closing.close(); window.close(); }, 6000); // it was not closed
  } catch (e) { closing.close(); fail(e); }
}

function menu() {
  const st = state();
  if (!st || top()) return;
  const s = st.snapshot, list = el('div', {class: 'candidates'});
  const item = (label, run) => list.append(el('button', {type: 'button', class: 'secondary', text: label, onclick: () => { $('home-dialog').close(); run(); }}));
  // What saves the changes of a long page is far away from them.
  if (usable($('rules-save'))) item('Save the rule changes', () => { $('rules-save').click(); });
  if (s.server.state === 'running' && !st.activity.busy) {
    item('Stop the world', () => serverAction('stop'));
    item('Restart the world', () => serverAction('restart'));
  }
  if (st.worlds.filter(w => w.available).length > 1) item('Change world', chooseWorld);
  item(view() === 'advanced' ? 'Player view' : 'Advanced view', toggleView);
  item('Help', helpMenu);
  item('Close MultiEQ', leave);
  popup('MultiEQ', list, [['Back', null]]);
}
function toggleView() { setView(view() === 'advanced' ? 'player' : 'advanced', true); setOn(begin()); }

// The tabs, and the areas they are in.
function turn(by, wide) {
  if (view() !== 'advanced') { toggleView(); return; }
  const area = body.dataset.area, names = Object.keys(areas);
  const round = (list, now) => list[(list.indexOf(now) + by + list.length) % list.length];
  if (wide || area === 'play') go(round(names, area));
  else {
    const nav = [...document.querySelectorAll('.secondary-nav:not([hidden]) button')].filter(usable).map(b => b.dataset.tab);
    go(area, round(nav, body.dataset.scene));
  }
  scrollTo(0, 0);
  setOn(document.querySelector(wide || body.dataset.area === 'play' ? '.primary-nav button.active' : '.secondary-nav:not([hidden]) button.active'));
}

// ---- buttons and keys -------------------------------------------------------------------
const inBrowser = () => top() && top().id === 'browser';
const actions = {
  up: () => move('up'), down: () => move('down'), left: () => move('left'), right: () => move('right'),
  a: () => { if (typing) keyboard(true); else choose(); },
  b: back,
  x: () => { if (inBrowser()) $('browser-up').click(); else if (!top()) helpMenu(); },
  y: () => { if (inBrowser()) $('browser-choose').click(); else if (!top()) toggleView(); },
  lb: () => { if (!top()) turn(-1); }, rb: () => { if (!top()) turn(1); },
  lt: () => { if (!top()) turn(-1, true); }, rt: () => { if (!top()) turn(1, true); },
  view: () => { if (!top() && $('world-toggle').checkVisibility()) chooseWorld(); },
  menu: () => { if (top() && top().id === 'home-dialog') top().close(); else menu(); },
};
const turns = ['up', 'down', 'left', 'right'];

// The game is in front of this window: what the player does is for the game.
let hadFocus = document.hasFocus();
window.addEventListener('focus', () => { hadFocus = true; });
window.addEventListener('blur', () => { letGo(); });
const away = () => hadFocus && !document.hasFocus();

let last = {button: '', by: '', at: 0};
function act(button, by) {
  const now = performance.now();
  // A layout may send a key along with a button.
  if (last.button === button && last.by !== by && now - last.at < 120) return;
  last = {button, by, at: now};
  body.dataset.input = by === 'keys' ? 'keys' : 'pad';
  if (typing && turns.includes(button)) {
    if (button === 'left' || button === 'right') return;
    stopTyping();
  }
  actions[button]();
}

let held = null, timer = 0;
function letGo() { clearTimeout(timer); held = null; speed = 0; }
window.addEventListener('multieq-pad', ({detail: ev}) => {
  if (ev.window !== name) return;
  if (!ev.button) { if (!away()) scrollAt(ev.scroll || 0); return; }
  if (!ev.down) { if (held === ev.button) letGo(); return; }
  if (away()) return;
  letGo();
  act(ev.button, 'pad');
  if (!turns.includes(ev.button)) return;
  held = ev.button;
  let left = 80; // in case the end is never heard of
  const again = () => { if (held !== ev.button || away() || !left--) return; act(ev.button, 'pad'); timer = setTimeout(again, 110); };
  timer = setTimeout(again, 400);
});

const keys = {
  ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right', Enter: 'a', NumpadEnter: 'a', Space: 'a', Escape: 'b', Backspace: 'b',
  PageUp: 'lb', PageDown: 'rb', F1: 'x',
  // What the buttons send in the controller layout of the TRASC launcher
  // (docs/STEAMOS.md), so that they do here what they are named for.
  KeyW: 'up', KeyS: 'down', KeyA: 'left', KeyD: 'right', Digit4: 'up', Digit5: 'right', Digit6: 'down', Digit7: 'left',
  KeyF: 'a', Digit3: 'b', Digit1: 'x', Digit2: 'y', KeyI: 'menu',
};
let lastKey = 0;
window.addEventListener('keydown', e => {
  if (e.ctrlKey || e.altKey || e.metaKey || !keys[e.code]) return;
  if (typing) {
    if (e.code === 'Enter' || e.code === 'NumpadEnter') { enter(e); return; }
    if (e.code !== 'Escape' && !(typing.tagName === 'INPUT' && /^Arrow(Up|Down)$/.test(e.code))) return;
  }
  e.preventDefault();
  e.stopImmediatePropagation();
  if (e.repeat && (!turns.includes(keys[e.code]) || performance.now() - lastKey < 90)) return;
  lastKey = performance.now();
  act(keys[e.code], /^(Key|Digit)/.test(e.code) ? 'layout' : 'keys');
}, true);
// The pointer is hidden until it moves. A layout for EverQuest has a button that
// clicks: without a pointer to be seen, it only shows where that is.
window.addEventListener('mousemove', e => { if (e.movementX || e.movementY) body.dataset.input = 'mouse'; });
let blind = false;
window.addEventListener('pointerdown', e => {
  blind = e.pointerType === 'mouse' && body.dataset.input !== 'mouse';
  if (blind) body.dataset.input = 'mouse';
}, true);
for (const type of ['mousedown', 'mouseup', 'click', 'dblclick']) window.addEventListener(type, e => {
  if (blind && e.isTrusted) { e.preventDefault(); e.stopImmediatePropagation(); }
}, true);

// ---- what the buttons do -----------------------------------------------------------------
const bar = el('div', {id: 'pad-hints', popover: 'manual', 'aria-hidden': 'true'});
body.append(bar);
const showHints = () => { if (bar.matches(':popover-open')) bar.hidePopover(); bar.showPopover(); }; // above the dialogs
const keyNames = {a: 'Enter', b: 'Esc', lb: 'PgUp', rb: 'PgDn', x: 'F1'};
const deckNames = {lb: 'L1', rb: 'R1', lt: 'L2', rt: 'R2'};
let shownHints = '';
function hints() {
  const d = top();
  let list;
  if (typing) list = [['b', 'Done'], ['STEAM + X', 'Keyboard']];
  else if (d && d.id === 'browser') list = [['a', 'Open'], ['x', 'Up one folder'], ['y', $('browser-choose').textContent], ['b', 'Cancel']];
  else if (d && d.id === 'pad-closing') list = [];
  else if (d) list = [['a', 'Choose'], ['b', 'Back']];
  else if (view() === 'advanced') list = [['a', 'Choose'], ['b', 'Player view'], ['lb', ''], ['rb', 'Sections'], ['lt', ''], ['rt', 'Areas'], ['x', 'Help'], ['menu', 'Menu']];
  else list = [['a', 'Choose'], ['b', 'Close'], ['y', 'Advanced'], ['x', 'Help'], ['menu', 'Menu']];
  const byKeys = body.dataset.input === 'keys', deck = state() && state().info.deck;
  if (byKeys) list = list.filter(([b]) => keyNames[b] || b.includes(' '));
  const key = JSON.stringify([list, byKeys]);
  if (key === shownHints) return;
  shownHints = key;
  bar.replaceChildren(...list.map(([b, text]) => el('span', {class: actions[b] ? 'hint-for' : '', onclick: () => { if (actions[b] && b !== 'a') actions[b](); }},
    el('b', {'data-button': b, text: byKeys ? keyNames[b] || b : b === 'menu' ? '☰' : deck && deckNames[b] || b.toUpperCase()}), text)));
}

// ---- start ----------------------------------------------------------------------------------
body.dataset.input = 'pad';
document.querySelector('.launcher-quick').append(el('button', {type: 'button', id: 'pad-close', 'aria-label': 'Close MultiEQ', text: '✕', onclick: leave}));
showHints();
check();
if (view() === 'player') setOn(begin());
})();

'use strict';
// MultiEQ launcher window. Everything is drawn from the state the launcher
// pushes as server-sent events; actions are JSON calls carrying the window's
// token. Text from the launcher or the database is always set as text, never
// as HTML.
(() => {
const $ = id => document.getElementById(id);
const body = document.body;

// ---- token and API ------------------------------------------------------
const selfTest = /(?:^#|&)selftest=1(?:&|$)/.test(location.hash);
const pageErrors = [];
window.addEventListener('error', e => pageErrors.push(String(e.message || e.type)));
window.addEventListener('unhandledrejection', e => pageErrors.push(String(e.reason && e.reason.message || e.reason)));
// In Steam's Game Mode the program that shows this window gives it a name, and
// sometimes a problem to tell. The rest of that mode is in pad.js.
const opened = new URLSearchParams(location.search);
const gameMode = opened.get('gamemode') || '';
const token = (() => {
  const m = location.hash.match(/(?:^#|&)t=([0-9a-f]{16,})/);
  if (m) {
    try { sessionStorage.setItem('multieq.token', m[1]); } catch {}
    history.replaceState(null, '', location.pathname + (gameMode ? '?gamemode=' + encodeURIComponent(gameMode) : ''));
    return m[1];
  }
  try { return sessionStorage.getItem('multieq.token') || ''; } catch { return ''; }
})();

async function api(method, path, payload) {
  const opts = {method, headers: {'X-MultiEQ-Token': token}};
  if (payload !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(payload);
  }
  let res;
  try { res = await fetch(path, opts); } catch { throw new Error('MultiEQ is not answering. Is it still open?'); }
  let data = {};
  try { data = await res.json(); } catch {}
  if (!res.ok) throw new Error(data.error || ('The launcher answered ' + res.status + '.'));
  return data;
}
const get = path => api('GET', path);
const post = (path, payload = {}) => api('POST', path, payload);

// ---- small helpers -------------------------------------------------------
function el(tag, attrs, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') n.className = v;
    else if (k === 'text') n.textContent = v;
    else if (k.startsWith('on')) n.addEventListener(k.slice(2), v);
    else if (k === 'dataset') Object.assign(n.dataset, v);
    else n.setAttribute(k, v === true ? '' : v);
  }
  for (const k of kids.flat()) if (k !== null && k !== undefined && k !== false) n.append(k.nodeType ? k : String(k));
  return n;
}
const clear = n => { while (n.firstChild) n.firstChild.remove(); return n; };
const set = (id, text) => { const n = $(id); if (n && n.textContent !== text) n.textContent = text; };
const show = (id, on) => { const n = typeof id === 'string' ? $(id) : id; if (n) n.hidden = !on; };
const real = t => t && !String(t).startsWith('0001-');
function bytes(n) {
  if (!n && n !== 0) return '—';
  const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0; let v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return (i ? v.toFixed(v < 10 ? 1 : 0) : v) + ' ' + u[i];
}
function when(t) {
  if (!real(t)) return '—';
  const d = new Date(t); const s = (Date.now() - d) / 1000;
  if (s < 60) return 'just now';
  if (s < 3600) return Math.round(s / 60) + ' min ago';
  if (s < 86400 && d.getDate() === new Date().getDate()) return 'today ' + d.toLocaleTimeString([], {hour: '2-digit', minute: '2-digit'});
  return d.toLocaleString([], {year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit'});
}
function since(t) {
  if (!real(t)) return '';
  let s = Math.max(0, Math.round((Date.now() - new Date(t)) / 1000));
  const h = Math.floor(s / 3600); s -= h * 3600; const m = Math.floor(s / 60);
  return h ? `${h} h ${m} min` : `${m} min`;
}
function countdown(t) {
  if (!real(t)) return '';
  const s = Math.max(0, Math.round((new Date(t) - Date.now()) / 1000));
  return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0');
}
const plural = (n, word) => n + ' ' + word + (n === 1 ? '' : 's');
// sentence makes a launcher message start with a capital and end with a stop.
function sentence(t) {
  t = String(t || '').trim();
  if (!t) return '';
  t = t[0].toUpperCase() + t.slice(1);
  return /[.!?]$/.test(t) ? t : t + '.';
}

const capital = t => t ? t[0].toUpperCase() + t.slice(1) : t;

// ---- the world and the computer --------------------------------------------
// One window serves every world and system. W holds the words that differ;
// setWords puts them where the page marks them (data-word) and tells the
// style sheet which parts apply (data-for).
let W = {id: '', world: 'MultiEQ', client: 'EverQuest', need: 'an EverQuest client', pc: 'this PC'};
function setWords(st) {
  const w = st.snapshot.world, i = st.info;
  const linux = i.system === 'linux';
  const many = (st.worlds || []).filter(x => x.available).length > 1;
  const port = String(st.snapshot.server.endpoint || '').split(':').pop();
  const key = [w.id, i.system, i.deck, many, port].join();
  if (W.key === key) return;
  const before = W.id;
  W = {
    key, id: w.id, world: w.name, about: w.about + ' · ' + w.name, rof2: w.client === 'rof2', ownLogins: w.ownLogins, linux, many, port,
    client: w.client === 'rof2' ? w.clientName : w.clientName + ' client', need: w.clientNeed,
    system: i.deck ? 'SteamOS' : linux ? 'Linux' : 'Windows',
    pc: i.deck ? 'this Deck' : linux ? 'this computer' : 'this PC',
    addon: !linux && w.client === 'rof2',
  };
  Object.assign(body.dataset, {system: linux ? 'linux' : 'windows', client: w.client, addon: String(W.addon), worlds: many ? 'many' : 'one'});
  document.title = 'MultiEQ · ' + W.world;
  for (const n of document.querySelectorAll('[data-word]')) n.textContent = W[n.dataset.word];
  $('home').setAttribute('aria-label', 'Play ' + W.world);
  const game = W.rof2 ? 'EverQuest RoF2' : 'TAKP';
  $('play-folder-input').placeholder = $('client-folder').placeholder = linux ? '/home/deck/Games/' + game : 'C:\\' + game;
  $('import-path').placeholder = (linux ? '/home/deck/Downloads/' : 'D:\\backups\\') + w.id + '.sql.gz';
  const sel = clear($('world-profile'));
  for (const x of st.worlds || []) sel.append(el('option', {value: x.id, disabled: !x.available, text: x.about + ' · ' + x.name + (x.available ? '' : ' · coming later')}));
  sel.append(el('option', {disabled: true, text: 'Traditional EQEmu · coming later'}));
  sel.value = w.id;
  showWorldToggle();
  if (before && before !== w.id) forgetWorld();
}
// The world switch is part of the player view only when there is a choice.
function showWorldToggle() { show('world-toggle', view === 'advanced' || W.many); }

// Another world was opened: what the pages loaded belongs to the last one.
function forgetWorld() {
  candidates = null; candidatesLoaded = false; protonShown = '';
  rules.view = null; rules.edits.clear();
  addon.view = null; addon.edits.clear();
  for (const id of ['rules-list', 'rules-set', 'account-list', 'char-list', 'table-list', 'sql-result', 'backup-list', 'log-file', 'client-candidates', 'play-candidates']) clear($(id));
  for (const id of ['rules-source', 'sql-status']) set(id, '');
  set('rules-load', 'Load rules'); set('players-load', 'Load');
  show('table-pager', false); show('log-text', false);
  backupsShown = -1;
  $('play-folder-input').value = '';
  updateRulesButtons();
  if (!W.addon && lastTab.customize === 'addon') lastTab.customize = 'gameplay';
  const area = body.dataset.area, tab = body.dataset.scene;
  if (view === 'advanced') go(area, tab === 'addon' && !W.addon ? 'gameplay' : tab);
}

async function switchWorld(id) {
  if (!S || id === S.snapshot.world.id) return;
  if (rules.edits.size && !(await confirmDialog('Discard your changes?', 'You have unsaved rule changes in ' + W.world + '.', 'Discard', true))) return;
  try { await post('/api/world/select', {id}); } catch (e) { fail(e); }
}
function chooseWorld() {
  const list = el('div', {class: 'candidates worlds'});
  for (const w of S.worlds) {
    list.append(el('button', {type: 'button', class: 'secondary', disabled: !w.available, 'aria-current': w.selected ? 'true' : null, onclick: () => { $('home-dialog').close(); switchWorld(w.id); }},
      el('b', {text: w.name}), el('small', {text: w.about + (w.selected ? ' · open now' : w.available ? '' : ' · coming later')})));
  }
  popup('Choose a world', [para('Each world has its own server, characters, backups and game folder. One runs at a time.'), list], [['Close', null]]);
}

// ---- notices and dialogs --------------------------------------------------
let noticeTimer = 0;
function notice(text, error = false, warn = false) {
  const n = $('notice');
  clearTimeout(noticeTimer);
  clear(n).append(el('span', {text}));
  if (error) n.append(el('button', {type: 'button', class: 'quiet small', text: 'Get help', onclick: () => { n.hidden = true; getHelp(text); }}));
  n.append(el('button', {type: 'button', class: 'quiet', 'aria-label': 'Dismiss', text: '✕', onclick: () => { n.hidden = true; }}));
  n.classList.toggle('error', error);
  n.classList.toggle('warn', warn && !error);
  n.hidden = false;
  if (!error && !warn) noticeTimer = setTimeout(() => { n.hidden = true; }, 15000);
}
const fail = e => notice(e.message || String(e), true);

function confirmDialog(title, text, ok = 'Continue', danger = false, link = null) {
  const d = $('confirm');
  set('confirm-title', title); set('confirm-text', text); set('confirm-ok', ok);
  if (link) { $('confirm-link').href = link.href; $('confirm-link').textContent = link.text; }
  show('confirm-more', !!link);
  $('confirm-ok').className = danger ? 'danger' : '';
  d.returnValue = '';
  d.showModal();
  return new Promise(resolve => d.addEventListener('close', () => resolve(d.returnValue === 'ok'), {once: true}));
}

// Runs a background task and reports that it started; the result arrives as an event.
// Buttons are disabled at the click, so a double click starts one task.
let posting = false;
async function task(path, payload, confirmText) {
  if (posting || busy) return false;
  if (confirmText && !(await confirmDialog(confirmText[0], confirmText[1], confirmText[2] || 'Continue', confirmText[3]))) return false;
  if (posting || busy) return false;
  posting = true;
  const before = S;
  if (S) applyState({...S, activity: {...S.activity, busy: true, title: 'Starting', status: '', done: -1, cancelable: false}});
  try { await post(path, payload); return true; }
  catch (e) { if (before && S && S.activity.title === 'Starting') applyState(before); fail(e); return false; }
  finally { posting = false; }
}
const gameOpen = () => !!(S && S.snapshot.client.running > 0);

// ---- folder and file browser ----------------------------------------------
const browser = {mode: 'folder', resolve: null, path: '', listing: null, chosen: ''};
async function browse(path) {
  try {
    const q = new URLSearchParams({mode: browser.mode});
    if (path) q.set('path', path);
    const res = await get('/api/fs?' + q);
    browser.listing = res; browser.path = res.path; browser.chosen = '';
    $('browser-path').value = res.path || '';
    $('browser-up').disabled = !res.parent && !res.path;
    const places = clear($('browser-places'));
    for (const p of res.places) places.append(el('button', {type: 'button', class: 'secondary', text: p.name, title: p.path, onclick: () => browse(p.path)}));
    const list = clear($('browser-list'));
    for (const e of res.entries) {
      const li = el('li', {class: (e.dir ? '' : 'file ') + (e.game ? 'game' + (e.fits ? '' : ' other') : ''), 'data-has': e.has, tabindex: '0', title: e.path},
        el('span', {text: e.name}), !e.dir && el('span', {class: 'size', text: bytes(e.size)}));
      const open = () => e.dir ? browse(e.path) : pickFile(e.path, li);
      li.addEventListener('dblclick', open);
      li.addEventListener('keydown', ev => { if (ev.key === 'Enter') open(); });
      li.addEventListener('click', () => {
        for (const x of list.children) x.removeAttribute('aria-selected');
        li.setAttribute('aria-selected', 'true');
        if (e.dir && browser.mode === 'folder') browser.chosen = e.path;
        if (!e.dir) browser.chosen = e.path;
        updateBrowserHint();
      });
      list.append(li);
    }
    if (!res.entries.length) list.append(el('li', {class: 'file', text: browser.mode === 'file' ? 'No database files here.' : 'No folders here.'}));
    updateBrowserHint();
  } catch (e) { set('browser-hint', e.message); }
}
function pickFile(path) { browser.chosen = path; finishBrowse(); }
function updateBrowserHint() {
  const res = browser.listing || {};
  let hint;
  if (browser.mode === 'file') hint = browser.chosen ? 'Selected ' + browser.chosen : 'Choose a .sql, .sql.gz or .zip file.';
  else if (res.game) hint = 'This folder has ' + res.found.has + ', the EverQuest ' + W.world + ' needs.';
  else if (res.found) hint = sentence(res.found.problem);
  else hint = 'Open the folder that contains eqgame.exe, then press Use this folder. Folders with an EverQuest say which one it is.';
  set('browser-hint', hint);
  $('browser-choose').textContent = browser.mode === 'file' ? 'Use this file' : (browser.chosen ? 'Use selected folder' : 'Use this folder');
  $('browser-choose').disabled = browser.mode === 'file' ? !browser.chosen : !(browser.chosen || browser.path);
}
function finishBrowse() {
  const pick = browser.mode === 'file' ? browser.chosen : (browser.chosen || browser.path);
  const r = browser.resolve; browser.resolve = null;
  $('browser').close();
  if (r) r(pick || null);
}
function openBrowser(mode, title, start) {
  browser.mode = mode;
  set('browser-title', title);
  show('browser-system', mode === 'folder' && !!(S && S.info.picker));
  $('browser').showModal();
  browse(start || '');
  return new Promise(resolve => { browser.resolve = resolve; });
}
$('browser').addEventListener('close', () => { if (browser.resolve) { const r = browser.resolve; browser.resolve = null; r(null); } });
$('browser-choose').addEventListener('click', finishBrowse);
// The system's own dialog also reaches hidden folders and network places.
$('browser-system').addEventListener('click', async () => {
  const b = $('browser-system');
  b.disabled = true; set('browser-hint', 'Choose the folder in the dialog that opens.');
  try {
    const {dir} = await post('/api/client/pick');
    if (dir && browser.resolve) { browser.chosen = dir; finishBrowse(); }
  } catch (e) { fail(e); }
  b.disabled = false; updateBrowserHint();
});
$('browser-up').addEventListener('click', () => browse(browser.listing && browser.listing.parent || ''));
$('browser-go').addEventListener('click', () => browse($('browser-path').value.trim()));
$('browser-path').addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); browse($('browser-path').value.trim()); } });

// ---- navigation -------------------------------------------------------------
const areas = {play: ['play'], manage: ['setup', 'server', 'updates', 'files'], customize: ['gameplay', 'players', 'database', 'addon'], settings: ['client', 'fixes', 'logs', 'theme']};
const headlines = () => ({
  play: ['Your next adventure.', 'Check your world, finish setup and return to the game.'],
  setup: ['Set up your world', 'Every step Play does, one at a time.'],
  server: ['Server', 'Start, stop and connect to the ' + W.world + ' server.'],
  updates: ['Updates & builds', 'Keep the server and MultiEQ up to date.'],
  files: ['Backups & files', 'Your world, its database and its backups, in one folder.'],
  gameplay: ['Gameplay rules', 'Tune experience, level caps, bots and more.'],
  players: ['Players', 'Accounts, characters and game masters.'],
  database: ['Database', 'The portable MariaDB that holds the world.'],
  addon: ['Client add-on', 'Build dinput8.dll on this PC with your own switches.'],
  client: ['Game client', 'The EverQuest folder ' + W.world + ' plays with.'],
  fixes: ['Repairs', 'Put things right after a crash or a bad update.'],
  logs: ['Logs', 'What the launcher and the server did.'],
  theme: ['Launcher theme', 'Choose the look of this window.'],
});
const lastTab = {manage: 'setup', customize: 'gameplay', settings: 'client'};
function go(area, tab) {
  if (area !== 'play' && view === 'player') setView('advanced', true);
  tab = tab || (area === 'play' ? 'play' : lastTab[area]);
  if (area !== 'play') lastTab[area] = tab;
  body.dataset.area = area; body.dataset.scene = tab;
  for (const b of document.querySelectorAll('.primary-nav button')) {
    const on = b.dataset.area === area; b.classList.toggle('active', on);
    if (on) b.setAttribute('aria-current', 'page'); else b.removeAttribute('aria-current');
  }
  for (const n of document.querySelectorAll('.secondary-nav')) n.hidden = n.dataset.navArea !== area;
  for (const b of document.querySelectorAll('.secondary-nav button')) b.classList.toggle('active', b.dataset.tab === tab);
  for (const s of document.querySelectorAll('.tab')) s.classList.toggle('active', s.id === tab);
  const [h, p] = headlines()[tab] || headlines().play;
  set('headline', h); set('summary', p);
  onTab(tab);
}
for (const b of document.querySelectorAll('.primary-nav button')) b.addEventListener('click', () => go(b.dataset.area));
for (const b of document.querySelectorAll('.secondary-nav button')) b.addEventListener('click', () => go(b.closest('nav').dataset.navArea, b.dataset.tab));
$('launcher-home').addEventListener('click', () => go('play'));
$('play-manage').addEventListener('click', () => go('manage', 'setup'));

function drawer(toggle, panel, instead) {
  $(toggle).addEventListener('click', () => {
    if (instead && instead()) return;
    const open = $(panel).hidden;
    $(panel).hidden = !open;
    $(toggle).setAttribute('aria-expanded', String(open));
  });
}
drawer('world-toggle', 'profile-drawer', () => {
  if (view !== 'player' || !S) return false;
  chooseWorld();
  return true;
});
$('world-profile').addEventListener('change', async () => {
  await switchWorld($('world-profile').value);
  $('world-profile').value = S.snapshot.world.id; // the next state shows the new world
});
drawer('controls-toggle', 'manual-drawer');
// In Game Mode there is no file manager to open a folder with.
async function openFolder(what) {
  try {
    const r = await post('/api/open', {what, tell: !!gameMode});
    if (gameMode) notice('The folder is ' + r.path + '. You can open it in Desktop Mode.');
  } catch (e) { fail(e); }
}
for (const b of document.querySelectorAll('[data-open]')) b.addEventListener('click', () => openFolder(b.dataset.open));

// ---- state --------------------------------------------------------------------
let S = null;
let busy = false;
function applyState(st) {
  // After the game, "EverQuest is opening" is old news.
  if (gameOpen() && !st.snapshot.client.running && !/error|warn/.test($('notice').className)) $('notice').hidden = true;
  S = st;
  busy = st.activity.busy;
  const s = st.snapshot;
  setWords(st);
  renderActivity(st.activity);
  renderBadges(s);
  renderPlay(st);
  renderHome(st);
  renderSetup(s);
  renderServer(s);
  renderUpdates(s);
  renderFiles(s);
  renderDatabase(s);
  renderClient(s);
  renderFixes(s);
  renderAddon();
  renderApp(st);
  set('free', s.freeBytes ? bytes(s.freeBytes) : '—');
  set('footer-version', 'MultiEQ ' + st.info.version + (st.info.portable ? ' · portable' : ''));
  set('footer-path', st.info.world);
  set('world-path', 'World folder: ' + st.info.world);
  set('profile-status', W.world + ' keeps its server, portable database, backups and settings in ' + st.info.world + '.' + (W.many ? ' Stop the server before you change worlds: one runs at a time.' : ' Other worlds come later.'));
  $('world-profile').disabled = busy || !W.many;
  for (const b of document.querySelectorAll('[data-needs-idle]')) b.disabled = busy;
  for (const [id, on] of [['allow-new-accounts', s.settings.allowNewAccounts], ['auto-update', s.settings.autoUpdate]]) {
    if (document.activeElement !== $(id)) $(id).checked = !!on;
  }
  set('play-login-note', loginNote(s));
}

function renderActivity(a) {
  show('activity', a.busy);
  if (!a.busy) return;
  set('activity-title', a.title || 'Working');
  set('activity-detail', a.status || '');
  const bar = $('activity-bar');
  const known = a.total > 0 && a.done >= 0;
  bar.hidden = !(a.done >= 0);
  bar.classList.toggle('indeterminate', !known);
  $('activity-fill').style.width = known ? Math.min(100, a.done * 100 / a.total).toFixed(1) + '%' : '';
  if (known) set('activity-detail', (a.status || '') + ' · ' + bytes(a.done) + ' of ' + bytes(a.total));
  show('cancel', a.cancelable);
}
$('cancel').addEventListener('click', async () => {
  try { await post('/api/cancel'); } catch (e) { fail(e); }
});

function badge(id, label, value, state) {
  const n = $(id);
  const text = label + ' · ' + value;
  if (n.textContent !== text) n.textContent = text;
  n.dataset.state = state;
}
function dbState(s) {
  const d = s.database;
  if (d.state !== 'on') return ['Off', 'stopped'];
  if (d.mode === 'maintenance') return ['Maintenance ' + countdown(d.stopsAt), 'busy'];
  if (d.mode !== 'server') return ['Starting', 'busy'];
  return ['On', 'running'];
}
const serverWords = {stopped: 'Stopped', starting: 'Starting', running: 'Running', stopping: 'Stopping'};
function renderBadges(s) {
  const [dbText, dbSt] = dbState(s);
  badge('db-badge', 'Database', dbText, dbSt);
  const sv = s.server.state;
  if (sv === 'running' && s.server.critical) badge('server-badge', 'Server', 'Needs a restart', 'error');
  else badge('server-badge', 'Server', serverWords[sv] || sv, sv === 'running' ? 'running' : (sv === 'stopped' ? 'stopped' : 'busy'));
  badge('client-badge', 'Client', s.client.running ? 'Running' : 'Not running', s.client.running ? 'running' : 'stopped');
  $('controls-toggle').classList.toggle('services-on', sv !== 'stopped' || s.client.running > 0);
  let status = 'The server is stopped. Nothing is running in the background.';
  if (sv === 'running') status = `Running for ${since(s.server.since)} · ${plural(s.server.zones, 'zone')} up · players connect to ${s.server.endpoint}`;
  else if (sv === 'starting') status = 'Starting…';
  else if (sv === 'stopping') status = 'Stopping: zones are saving…';
  else if (s.database.state === 'on') status = 'The server is stopped; the database is open for an editor and stops by itself in ' + countdown(s.database.stopsAt) + '.';
  set('runtime-status', status);
  const ready = s.client.valid && s.client.fits;
  $('ctl-server-start').disabled = busy || sv !== 'stopped';
  $('ctl-server-restart').disabled = busy || sv !== 'running';
  $('ctl-server-stop').disabled = busy || sv === 'stopped';
  $('ctl-client-start').disabled = busy || sv !== 'running' || !ready;
  $('ctl-client-stop').disabled = !s.client.running;
}
$('ctl-server-start').addEventListener('click', () => task('/api/server/start'));
$('ctl-server-restart').addEventListener('click', () => serverAction('restart'));
$('ctl-server-stop').addEventListener('click', () => stopServer());
$('ctl-client-start').addEventListener('click', () => task('/api/client/start'));
$('ctl-client-stop').addEventListener('click', async () => {
  if (!(await confirmDialog('Close EverQuest?', 'The game closes without logging out; your character is saved where it was last saved.', 'Close the game', true))) return;
  try { await post('/api/client/stop'); } catch (e) { fail(e); }
});
// Stop and restart ask first while EverQuest is open; the launcher checks
// again when it starts and refuses if a game opened after the question.
function serverAction(kind) {
  const playing = gameOpen();
  const ask = {
    stop: ['Stop the server?', 'EverQuest is still open and will be disconnected. Zones save before the server stops, but camping out in the game first is safest.', 'Stop server'],
    restart: ['Restart the server?', 'EverQuest is still open and will be disconnected while the server restarts. Camping out in the game first is safest.', 'Restart server'],
  }[kind];
  return task('/api/server/' + kind, {force: playing}, playing ? [...ask, true] : null);
}
const stopServer = () => serverAction('stop');

// ---- Play ---------------------------------------------------------------------
function readiness(s) {
  const c = s.client, p = s.pack, d = s.database, sv = s.server;
  const gameOK = c.valid && c.fits;
  const prepared = gamePrepared(c);
  return [
    {name: 'Game folder', detail: c.dir ? c.dir + (gameOK ? ' · ' + W.client : '') : 'Not chosen yet', state: gameOK ? 'ok' : (c.dir ? 'bad' : 'todo'), word: gameOK ? 'Ready' : (c.dir ? 'Problem' : 'Choose')},
    {name: 'Server files', detail: p.installed ? 'Installed ' + p.installed : 'Downloaded when you press Play', state: p.installed && p.complete ? 'ok' : 'todo', word: p.installed ? (p.complete ? 'Ready' : 'Repair') : 'To do'},
    {name: 'World database', detail: d.imported ? 'In the portable database' + (d.source ? ' (' + d.source + ')' : '') : 'Loaded at the first start', state: d.imported ? 'ok' : 'todo', word: d.imported ? 'Ready' : 'To do'},
    {name: 'Game files prepared', detail: prepared ? (W.rof2 ? 'Spell book patch, interface and spell files in place' : 'Add-on and spell files in place') : 'Done when you press Play', state: prepared ? 'ok' : 'todo', word: prepared ? 'Ready' : 'To do'},
    {name: 'Server', detail: sv.state === 'running' ? 'Running for ' + since(sv.since) : 'Starts with Play, stops when you leave the game', state: sv.state === 'running' ? 'ok' : 'idle', word: serverWords[sv.state] || sv.state},
    {name: 'Database', detail: d.state !== 'on' ? 'Runs only while the server runs' : d.mode === 'maintenance' ? 'Open for an editor; stops by itself' : d.mode === 'server' ? 'Running with the server' : 'Starting', state: d.state === 'on' ? 'ok' : 'idle', word: d.state === 'on' ? 'On' : 'Off'},
  ];
}

const gamePrepared = c => (c.patched || !W.rof2) && c.overlay && c.spells;

// ---- the game folder ----
// EverQuest folders found on this computer, best first; null until they were
// looked for. The ones the world cannot use are shown too, with what they are.
let candidates = null;
let candidatesLoaded = false;
const fitting = () => (candidates || []).filter(f => f.fits);
async function findCandidates(again) {
  if (candidates && !again) return candidates;
  candidates = candidates || [];
  try { candidates = (await get('/api/client/candidates')).folders || []; }
  finally { if (S) renderHome(S); }
  return candidates;
}
function folderButton(f, use) {
  return el('button', {type: 'button', class: 'secondary', disabled: !f.fits, title: f.problem ? sentence(f.problem) : f.dir, onclick: () => use(f.dir)},
    f.dir, el('small', {text: f.has + (f.fits ? '' : ' · not for ' + W.world)}));
}
async function loadCandidates(target) {
  const box = clear($(target));
  box.append(el('small', {text: 'Looking for EverQuest folders…'}));
  try {
    const list = await findCandidates(true);
    clear(box).append(...list.map(f => folderButton(f, useFolder)));
    if (!fitting().length) box.append(el('small', {text: (list.length ? 'None of these has ' + W.need + '.' : 'No EverQuest folder was found in the usual places.') + ' Browse to the folder that contains eqgame.exe.'}));
  } catch (e) { clear(box).append(el('small', {text: e.message})); }
}
const browseGame = start => openBrowser('folder', 'Choose the EverQuest folder: ' + W.client, start);
async function useFolder(dir) {
  if (!dir) { notice('Type the folder that contains eqgame.exe, or use Browse.', true); return false; }
  try {
    await post('/api/client/folder', {dir});
    notice('Using the game folder ' + dir + '.');
    return true;
  } catch (e) { fail(e); return false; }
}

// ---- Play and the first account ----
// A world whose accounts the launcher makes asks for the first one before it
// starts, so nobody has to wait at the screen while the world is set up.
function play() {
  if (S && S.snapshot.world.needsLogin) return firstAccount();
  return task('/api/play');
}
function firstAccount() {
  const name = el('input', {type: 'text', id: 'first-name', maxlength: '19', spellcheck: 'false', autocomplete: 'off'});
  const password = el('input', {type: 'password', id: 'first-password', maxlength: '19', autocomplete: 'new-password'});
  const problem = el('p', {class: 'field-error', role: 'alert', hidden: true});
  popup('Your ' + W.world + ' account', [
    para('Choose the name and password you will sign in with at the login screen of the game. MultiEQ makes the account; it stays on ' + W.pc + '.'),
    el('div', {class: 'field'}, el('label', {for: 'first-name', text: 'Account name'}), name),
    el('div', {class: 'field'}, el('label', {for: 'first-password', text: 'Password'}), password),
    problem,
  ], [['Make account and play', async () => {
    if (posting || busy) return true;
    posting = true;
    try { await post('/api/play', {login: {name: name.value, password: password.value}}); return false; }
    catch (e) { problem.textContent = sentence(e.message); problem.hidden = false; return true; }
    finally { posting = false; }
  }, true], ['Cancel', null]]);
  for (const f of [name, password]) f.addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); $('home-dialog-options').querySelector('button').click(); } });
  name.focus();
}

function renderPlay(st) {
  const s = st.snapshot, a = st.activity, c = s.client, sv = s.server.state;
  const gameOK = c.valid && c.fits;
  let title, text, primary = 'Play ' + W.world, action = 'play', secondary = null, folder = false;
  if (s.worldProblem && sv !== 'running') {
    title = 'Your world needs attention';
    text = s.worldProblem === 'damaged'
      ? 'MultiEQ found your world but could not open it: its database folder is incomplete. Nothing was deleted. Restore a backup to continue; the damaged folder is kept aside.'
      : 'Your world\'s database is missing, although one was set up. Nothing was replaced. Restore a backup, or start a new world if you have none.';
    primary = 'Review backups'; action = 'backups'; secondary = 'newworld';
  } else if (sv === 'running' && s.server.critical) {
    title = 'The server has a problem';
    text = s.server.problem;
    primary = 'Restart server'; action = 'restart'; secondary = 'stop';
  } else if (!c.dir || !c.valid) {
    title = 'Choose your EverQuest folder';
    text = c.dir ? sentence(c.problem) : W.world + ' needs ' + W.need + ': the folder with eqgame.exe. Pick one MultiEQ found, or browse to it.';
    folder = true; primary = null;
  } else if (!c.fits) {
    title = 'This game folder will not work';
    text = sentence(c.problem) + ' Choose another folder.';
    folder = true; primary = null;
  } else if (c.running > 0) {
    title = W.world + ' is running';
    text = 'EverQuest is open. The server has been up for ' + since(s.server.since) + '.';
    primary = 'Return to game'; action = 'focus'; secondary = 'stop';
  } else if (sv === 'running') {
    title = 'The server is running';
    const remote = s.server.endpoint && !/^(127\.|localhost|\[?::1)/.test(s.server.endpoint);
    text = 'Open EverQuest to play.' + (remote ? ' Players on other PCs connect to ' + s.server.endpoint + '.' : '');
    primary = 'Play ' + W.world; action = s.world.needsLogin ? 'play' : 'client'; secondary = 'stop';
  } else if (!s.pack.installed) {
    title = 'Set up ' + W.world;
    text = 'The first start downloads the server, sets up its portable database with the world, and prepares your game folder. It takes a few minutes; later starts take seconds.';
    primary = 'Set up and play';
  } else {
    title = 'Your next adventure.';
    text = 'Play starts the server and its database, then opens EverQuest.' + (s.settings.stopWithGame ? ' When you leave the game, they stop again.' : '');
  }
  if (sv === 'running' && s.server.problem && !s.server.critical) text += ' ' + s.server.problem;
  if (a.busy) { title = a.title + '…'; text = a.status || 'Working…'; }
  set('play-title', title);
  set('play-text', text);
  const btn = $('play-primary');
  show(btn, !!primary);
  if (primary) { btn.textContent = primary; btn.dataset.action = action; btn.classList.toggle('return', action === 'focus'); }
  btn.disabled = a.busy && action !== 'focus';
  const sec = $('play-secondary');
  show(sec, !!secondary);
  sec.dataset.action = secondary || '';
  set('play-secondary', secondary === 'newworld' ? 'Start a new world' : 'Stop server');
  sec.disabled = a.busy;
  show('play-folder', folder);
  if (folder && !candidatesLoaded) { candidatesLoaded = true; loadCandidates('play-candidates'); }
  if (!folder) candidatesLoaded = false;
  const u = s.pack.update;
  const upd = $('play-update');
  if (u.newer && u.available && s.pack.installed && !a.busy) {
    clear(upd).append('A server update is available (' + u.available + '). It is installed the next time the server starts.', el('button', {type: 'button', class: 'secondary', text: 'See update', onclick: () => go('manage', 'updates')}));
    upd.hidden = false;
  } else upd.hidden = true;
  show('play-login-note', gameOK);
  const checks = readiness(s);
  const bars = clear($('play-bars'));
  const list = clear($('play-checks'));
  for (const ch of checks) {
    // A stopped server and a closed database are normal, not unfinished.
    if (ch.state !== 'idle') bars.append(el('i', {dataset: {state: ch.state}}));
    list.append(el('li', {dataset: {state: ch.state}}, el('span', {}, ch.name, el('small', {text: ch.detail})), el('strong', {text: ch.word})));
  }
}
$('play-primary').addEventListener('click', async () => {
  const action = $('play-primary').dataset.action;
  if (action === 'focus') {
    focusGame();
  } else if (action === 'client') task('/api/client/start');
  else if (action === 'restart') serverAction('restart');
  else if (action === 'backups') go('manage', 'files');
  else play();
});
async function focusGame() {
  try {
    const r = await post('/api/client/focus');
    if (!r.focused) notice(gameMode ? 'EverQuest comes to the front by itself when it is ready. If it does not, press the STEAM button and choose its window.' : 'The game window could not be brought to the front; use the taskbar.');
  } catch (e) { fail(e); }
}
$('play-secondary').addEventListener('click', () => {
  if ($('play-secondary').dataset.action === 'newworld') startNewWorld();
  else stopServer();
});
function startNewWorld() {
  task('/api/world/new', {}, ['Start a new world?', 'MultiEQ forgets the missing or damaged world and loads a fresh starter world at the next start: characters from the old world are not in it. A damaged database folder is kept aside, and your backups stay in Manage → Backups. Restore a backup instead if you have one.', 'Start a new world', true]);
}
$('play-folder-browse').addEventListener('click', async () => {
  const dir = await browseGame(S && S.snapshot.client.dir);
  if (dir) { $('play-folder-input').value = dir; useFolder(dir); }
});
$('play-folder-use').addEventListener('click', () => useFolder($('play-folder-input').value.trim()));

// ---- Manage → Setup ------------------------------------------------------------
function renderSetup(s) {
  const c = s.client, p = s.pack, d = s.database;
  const gameOK = c.valid && c.fits;
  const steps = [
    {title: 'Choose your game folder', text: gameOK ? c.dir : 'The folder with eqgame.exe of ' + W.need + '.', ok: gameOK, label: c.dir ? 'Change' : 'Choose', run: async () => {
      const dir = await browseGame(c.dir); if (dir) useFolder(dir);
    }},
    {title: 'Install the server files', text: p.installed ? 'Installed ' + p.installed + (p.complete ? '' : ' (incomplete: install again)') : 'Downloads the ' + W.world + ' server' + (W.rof2 ? ', Perl' : '') + ' and the portable MariaDB from GitHub.', ok: p.installed && p.complete, label: p.installed ? 'Install again' : 'Install', run: () => task('/api/pack/install')},
    {title: 'Set up the database', text: d.imported ? 'The world database is loaded into the portable MariaDB.' : 'Happens at the first server start: the database is created and the world is loaded.', ok: d.imported, label: 'Start server', run: () => task('/api/server/start'), disabled: s.server.state !== 'stopped'},
    {title: 'Prepare the game folder', text: gamePrepared(c) ? (W.rof2 ? 'Spell book patch, Triptych interface and spell files are in place.' : 'Add-on and spell files are in place.') : 'Adds ' + (W.rof2 ? 'the spell book patch and interface files' : 'the add-on files') + ' now; the spell files come from the database when the server runs.', ok: gamePrepared(c), label: 'Prepare', run: () => task('/api/client/prepare'), disabled: !gameOK},
    {title: 'Play', text: 'Starts the server and opens EverQuest.', ok: s.server.state === 'running' && c.running > 0, label: 'Play', run: play, disabled: !gameOK},
  ];
  const ol = clear($('setup-steps'));
  for (const st of steps) {
    ol.append(el('li', {dataset: {state: st.ok ? 'ok' : 'todo'}},
      el('div', {}, el('strong', {text: st.title}), el('small', {text: st.text})),
      el('button', {type: 'button', class: st.ok ? 'secondary' : '', text: st.label, disabled: busy || st.disabled, onclick: st.run})));
  }
}
$('import-browse').addEventListener('click', async () => {
  const f = await openBrowser('file', 'Choose a database file', '');
  if (f) $('import-path').value = f;
});
$('import-run').addEventListener('click', async () => {
  const path = $('import-path').value.trim();
  if (!path) { notice('Choose a database file first.', true); return; }
  if (busy || posting) return;
  const replace = $('import-replace').checked;
  notice('Reading ' + path + ' through first…');
  let info;
  try { info = await post('/api/db/inspect', {path}); } catch (e) { fail(e); return; }
  $('notice').hidden = true;
  const incoming = info.file + ' has ' + info.tables + ' tables and about ' + plural(info.characters, 'character') + '.';
  const now = info.current >= 0 ? ' Your world has ' + plural(info.current, 'character') + ' now.' : '';
  task('/api/db/import', {path, replace}, ['Import this database?', incoming + now + (replace ? ' The current world is backed up first and put back if the import fails.' : ''), 'Import', replace]);
});

// ---- Manage → Server -------------------------------------------------------------
function renderServer(s) {
  const sv = s.server;
  const tag = $('server-tag');
  tag.textContent = serverWords[sv.state] || sv.state;
  tag.className = 'tag' + (sv.state === 'running' ? ' done' : '');
  set('server-since', sv.state === 'running' ? 'UP ' + since(sv.since).toUpperCase() : '');
  let text = sv.state === 'running' ? `${plural(sv.zones, 'zone')} running. Players connect to ${sv.endpoint}.` : 'The server and its database are stopped.';
  if (sv.state === 'running' && sv.problem) text = sv.problem + ' ' + text;
  set('server-text', text);
  $('server-text').classList.toggle('problem', !!(sv.state === 'running' && sv.critical));
  const procs = clear($('server-processes'));
  for (const p of sv.processes || []) {
    procs.append(el('div', {class: 'process'}, el('b', {text: p.name}), el('span', {class: p.running ? '' : 'failed', text: p.running ? 'PID ' + p.pid : 'exited ' + p.exit})));
  }
  $('server-start').disabled = busy || sv.state !== 'stopped';
  $('server-restart').disabled = busy || sv.state !== 'running';
  $('server-stop').disabled = busy || sv.state === 'stopped';
  show('server-pending', sv.pendingRestart);
  show('rules-pending', sv.pendingRestart);
  const sel = $('address-select');
  const addrs = s.settings.addresses || ['127.0.0.1'];
  const key = addrs.join(',') + '|' + s.settings.worldAddress + '|' + W.id;
  if (sel.dataset.key !== key && document.activeElement !== sel) {
    sel.dataset.key = key;
    clear(sel);
    for (const a of addrs) sel.append(el('option', {value: a, text: a === '127.0.0.1' ? '127.0.0.1 (' + W.pc + ' only)' : a}));
    sel.append(el('option', {value: 'other', text: 'Other…'}));
    sel.value = addrs.includes(s.settings.worldAddress) ? s.settings.worldAddress : 'other';
    $('address-custom').value = addrs.includes(s.settings.worldAddress) ? '' : s.settings.worldAddress;
    $('address-custom').hidden = sel.value !== 'other';
  }
  set('endpoint', 'Game clients connect to ' + sv.endpoint + ' (eqhost.txt).');
  const w = $('workers');
  if (document.activeElement !== w) { w.value = s.settings.workers; w.max = s.settings.maxWorkers; }
}
$('address-select').addEventListener('change', () => { $('address-custom').hidden = $('address-select').value !== 'other'; });
$('server-start').addEventListener('click', () => task('/api/server/start'));
$('server-restart').addEventListener('click', () => serverAction('restart'));
$('server-stop').addEventListener('click', () => stopServer());
$('server-pending-restart').addEventListener('click', () => serverAction('restart'));
$('rules-restart').addEventListener('click', () => serverAction('restart'));
async function saveSettings(change, done) {
  try { await post('/api/settings', change); notice(done); } catch (e) { fail(e); }
}
$('address-save').addEventListener('click', () => {
  const v = $('address-select').value === 'other' ? $('address-custom').value.trim() : $('address-select').value;
  saveSettings({worldAddress: v}, 'The server address is ' + v + '. It applies when the server next starts.');
});
$('workers-save').addEventListener('click', () => saveSettings({workers: parseInt($('workers').value, 10)}, 'Saved. The zone count applies when the server next starts.'));

// ---- Manage → Updates ------------------------------------------------------------
function facts(id, rows) {
  const dl = clear($(id));
  for (const [k, v] of rows) if (v) dl.append(el('dt', {text: k}), el('dd', {}, v));
}
function commitLink(repo, sha) {
  if (!sha) return '';
  if (!/^[\w.-]+\/[\w.-]+$/.test(repo || '')) return sha.slice(0, 10);
  return el('a', {href: 'https://github.com/' + repo + '/commit/' + sha, target: '_blank', rel: 'noopener', text: sha.slice(0, 10)});
}
function renderUpdates(s) {
  const p = s.pack, u = p.update;
  const tag = $('pack-tag');
  tag.textContent = p.installed ? (p.complete ? 'Installed' : 'Incomplete') : 'Not installed';
  tag.className = 'tag' + (p.installed && p.complete ? ' done' : ' warn');
  facts('pack-facts', [['Version', p.installed || 'None yet'], ['Built', real(p.createdAt) ? when(p.createdAt) : ''], ['Source', commitLink(p.repo, p.commit)], ['Channel', p.channel], ['From', s.settings.releaseRepo]]);
  const ut = $('update-tag');
  if (!real(u.checkedAt)) { ut.textContent = 'Not checked'; ut.className = 'tag'; }
  else if (u.error) { ut.textContent = 'Check failed'; ut.className = 'tag bad'; }
  else if (u.newer) { ut.textContent = 'Update available'; ut.className = 'tag warn'; }
  else { ut.textContent = 'Up to date'; ut.className = 'tag done'; }
  facts('update-facts', [['Newest', u.available], ['Built', real(u.createdAt) ? when(u.createdAt) : ''], ['Source', commitLink(u.repo, u.commit)], ['Checked', real(u.checkedAt) ? when(u.checkedAt) : ''], ['Problem', u.error]]);
  show('update-install', u.newer && !!u.available);
  $('update-install').disabled = busy;
  $('pack-install').disabled = busy;
  $('pack-reinstall').disabled = busy || !p.installed || s.server.state !== 'stopped';
  const tb = $('test-builds');
  if (document.activeElement !== tb) tb.checked = s.settings.testBuilds;
  tb.disabled = s.settings.testVersion;
  set('test-builds-note', s.settings.testVersion ? '(this MultiEQ is a test version and always does)' : '');
}
$('update-check').addEventListener('click', async () => {
  const b = $('update-check'); b.disabled = true; b.textContent = 'Checking…';
  try { const u = await post('/api/update/check'); if (u.error) notice('The update check failed: ' + u.error, true); else notice(u.newer ? 'Update ' + u.available + ' is available.' : 'The server is up to date.'); } catch (e) { fail(e); }
  b.disabled = false; b.textContent = 'Check for updates';
});
$('update-install').addEventListener('click', () => {
  const playing = gameOpen();
  task('/api/update/install', {force: playing}, ['Install the update?', (playing ? 'EverQuest is still open and will be disconnected. ' : '') + 'The server stops if it is running, the database is backed up, the new files are installed and the server starts again.', 'Install update', playing]);
});
$('pack-install').addEventListener('click', () => task('/api/pack/install', {}, ['Repair the server files?', 'Server files that are missing are downloaded again, and a newer server is installed if one is published. Files that are there are not checked inside; use Reinstall all for that. Your world database is not touched.', 'Repair']));
$('pack-reinstall').addEventListener('click', () => {
  const size = S && S.snapshot.pack.size ? ' (about ' + bytes(S.snapshot.pack.size) + ')' : '';
  task('/api/pack/install', {full: true}, ['Reinstall every server file?', 'Every server program, quest, map' + (W.rof2 ? ', Perl' : '') + ' and MariaDB file is downloaded again' + size + ' and replaced. Your world database, backups and settings are kept. The server must be stopped.', 'Reinstall all']);
});
$('auto-update').addEventListener('change', () => saveSettings({autoUpdate: $('auto-update').checked}, $('auto-update').checked ? 'Play installs server updates.' : 'Play uses the installed server; install updates here.'));
$('allow-new-accounts').addEventListener('change', () => saveSettings({allowNewAccounts: $('allow-new-accounts').checked}, $('allow-new-accounts').checked ? 'New account names can sign in from the next server start.' : 'Only existing accounts can sign in from the next server start.'));
$('test-builds').addEventListener('change', () => saveSettings({testBuilds: $('test-builds').checked}, $('test-builds').checked ? 'Test builds are included in update checks.' : 'Only regular releases are used.'));

// ---- Manage → Backups & files ----------------------------------------------------
let backupsShown = -1;
function renderFiles(s) {
  set('backup-count', s.database.backups ? plural(s.database.backups, 'BACKUP').toUpperCase() : 'NO BACKUPS YET');
  if (body.dataset.scene === 'files' && backupsShown !== -1 && backupsShown !== s.database.backups) loadBackups();
  const daily = $('daily-backup');
  if (document.activeElement !== daily) daily.checked = s.settings.dailyBackup;
  const keep = $('keep-backups');
  if (document.activeElement !== keep) keep.value = s.settings.keepBackups;
  $('backup-now').disabled = busy || !s.database.imported;
}
const reasons = {manual: 'Made by you', daily: 'Daily', 'before-restore': 'Before a restore', 'before-import': 'Before an import', 'before-sql': 'Before a SQL change', 'before-updates': 'Before database updates', rules: 'Gameplay rules only'};
function reasonText(r) {
  if (reasons[r]) return reasons[r];
  if (r.startsWith('before-')) return 'Before installing ' + r.slice(7);
  return r;
}
async function loadBackups() {
  try {
    const res = await get('/api/backups');
    backupsShown = res.backups.length;
    const tb = clear($('backup-list'));
    for (const b of res.backups) {
      tb.append(el('tr', {},
        el('td', {text: b.name}), el('td', {text: reasonText(b.reason)}), el('td', {text: when(b.time)}), el('td', {class: 'num', text: bytes(b.size)}),
        el('td', {class: 'num'},
          el('button', {type: 'button', class: 'secondary', text: 'Restore', 'data-needs-idle': true, disabled: busy, onclick: () => restoreBackup(b)}),
          ' ',
          el('button', {type: 'button', class: 'quiet', text: 'Delete', 'data-needs-idle': true, disabled: busy, onclick: async () => {
            if (!(await confirmDialog('Delete this backup?', b.name + ' will be deleted for good.', 'Delete', true))) return;
            try { await post('/api/backups/delete', {name: b.name}); loadBackups(); } catch (e) { fail(e); }
          }}))));
    }
    if (!res.backups.length) tb.append(el('tr', {}, el('td', {colspan: '5', text: 'No backups yet. The first one is made when the server first updates its database.'})));
  } catch (e) { fail(e); }
}
// Restoring reads the backup through first and says what it holds.
async function restoreBackup(b) {
  if (busy || posting) return;
  notice('Reading ' + b.name + ' through first…');
  let info;
  try { info = await post('/api/backups/inspect', {name: b.name}); } catch (e) { fail(e); return; }
  $('notice').hidden = true;
  const damaged = S && S.snapshot.worldProblem === 'damaged';
  const text = b.partial
    ? 'Only the gameplay rules are put back from ' + b.name + '.'
    : 'Your world' + (info.current >= 0 ? ' (' + plural(info.current, 'character') + ' now)' : '') + ' is replaced by the backup from ' + when(b.time) + ', which has about ' + plural(info.characters, 'character') + '.' +
      (damaged ? ' The damaged database folder is kept aside.' : ' The current world is backed up first, so this can be undone.');
  task('/api/backups/restore', {name: b.name}, ['Restore this backup?', text + ' The server must be stopped.', 'Restore', true]);
}
$('backup-now').addEventListener('click', () => task('/api/backups/now'));
$('daily-backup').addEventListener('change', () => saveSettings({dailyBackup: $('daily-backup').checked}, $('daily-backup').checked ? 'A backup is made once a day when the server starts.' : 'Daily backups are off.'));
$('keep-save').addEventListener('click', () => saveSettings({keepBackups: parseInt($('keep-backups').value, 10)}, 'Saved.'));

// ---- Customize → Gameplay rules ----------------------------------------------------
const rules = {view: null, edits: new Map(), loading: false};
function ruleChanged(r) {
  return r.spec && r.spec.hasDefault && String(r.value) !== String(r.spec.default);
}
function checkRule(r, raw) {
  const t = r.spec.type;
  if (t === 'bool') return raw === 'true' || raw === 'false' ? '' : 'Choose on or off.';
  if (t === 'int') {
    if (!/^-?\d+$/.test(raw.trim())) return 'Enter a whole number.';
  } else if (t === 'real') {
    if (!/^-?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$/.test(raw.trim())) return 'Enter a number such as 1.5.';
  } else if (rules.view && raw.length > rules.view.maxLength) return 'At most ' + rules.view.maxLength + ' characters.';
  if (t === 'int' || t === 'real') {
    const v = Number(raw);
    if (r.spec.min !== undefined && r.spec.min !== '' && v < Number(r.spec.min)) return 'At least ' + r.spec.min + '.';
    if (r.spec.max !== undefined && r.spec.max !== '' && v > Number(r.spec.max)) return 'At most ' + r.spec.max + '.';
  }
  return '';
}
function ruleInput(r) {
  const id = 'rule-' + r.name.replace(/[^A-Za-z0-9]/g, '-');
  const cur = rules.edits.has(r.name) ? rules.edits.get(r.name) : r.value;
  let input;
  if (r.spec.type === 'bool') {
    input = el('select', {id}, el('option', {value: 'true', text: 'On (true)'}), el('option', {value: 'false', text: 'Off (false)'}));
    input.value = cur === 'true' || cur === '1' ? 'true' : 'false';
  } else if (r.spec.type === 'string') {
    input = el('textarea', {id, rows: '2', spellcheck: 'false'}); input.value = cur;
  } else {
    input = el('input', {id, type: 'text', inputmode: 'decimal', spellcheck: 'false', autocomplete: 'off'}); input.value = cur;
  }
  return input;
}
function renderRules() {
  const v = rules.view;
  const box = clear($('rules-list'));
  if (!v) return;
  const q = $('rules-search').value.trim().toLowerCase();
  const onlyChanged = $('rules-changed').checked;
  const cats = new Map();
  for (const r of v.rules) {
    if (q && !r.name.toLowerCase().includes(q) && !(r.spec.description || '').toLowerCase().includes(q)) continue;
    if (onlyChanged && !ruleChanged(r) && !rules.edits.has(r.name)) continue;
    if (!cats.has(r.category)) cats.set(r.category, []);
    cats.get(r.category).push(r);
  }
  let shown = 0;
  for (const [cat, list] of cats) {
    const det = el('details', {class: 'rule-category'}, el('summary', {}, cat, el('span', {text: plural(list.length, 'rule')})));
    if (q || onlyChanged || cats.size === 1) det.open = true;
    det.addEventListener('toggle', () => { if (det.open && !det.dataset.drawn) drawCategory(det, list); });
    if (det.open) drawCategory(det, list);
    box.append(det);
    shown += list.length;
  }
  if (!shown) box.append(el('p', {class: 'hint', text: 'No rules match.'}));
  updateRulesButtons();
}
function drawCategory(det, list) {
  det.dataset.drawn = '1';
  for (const r of list) {
    const input = ruleInput(r);
    const err = el('p', {class: 'field-error'});
    const wide = v => v === undefined || v === '' || /^-?(2147483647|2147483648|4294967295)(\.0*)?$/.test(v) || Math.abs(Number(v)) >= 1e30;
    const bounds = [!wide(r.spec.min) ? 'min ' + r.spec.min : '', !wide(r.spec.max) ? 'max ' + r.spec.max : ''].filter(Boolean).join(', ');
    const from = {selected: 'set in this rule set', default: 'inherited from the default set', source: 'not in the database: the server uses its built-in value'}[r.from] || '';
    const meta = [r.spec.type, r.spec.hasDefault ? 'server default ' + r.spec.default : '', bounds, from].filter(Boolean).join(' · ');
    const row = el('div', {class: 'rule-entry' + (rules.edits.has(r.name) ? ' changed' : '')},
      el('label', {for: input.id}, r.name.split(':').slice(1).join(':') || r.name, r.spec.description ? el('small', {text: r.spec.description}) : null),
      input, el('p', {class: 'meta', text: meta}), err);
    const onChange = () => {
      const raw = input.value;
      const problem = checkRule(r, raw);
      err.textContent = problem;
      input.setAttribute('aria-invalid', problem ? 'true' : 'false');
      if (raw === r.value) rules.edits.delete(r.name); else rules.edits.set(r.name, raw);
      row.classList.toggle('changed', rules.edits.has(r.name));
      updateRulesButtons();
    };
    input.addEventListener('input', onChange);
    input.addEventListener('change', onChange);
    det.append(row);
  }
}
function updateRulesButtons() {
  const n = rules.edits.size;
  let invalid = 0;
  if (rules.view) for (const r of rules.view.rules) if (rules.edits.has(r.name) && checkRule(r, rules.edits.get(r.name))) invalid++;
  $('rules-save').disabled = !n || invalid > 0;
  $('rules-save').textContent = n ? 'Save ' + plural(n, 'change') : 'Save changes';
  $('rules-discard').disabled = !n;
}
async function loadRules(setID) {
  if (rules.loading) return;
  rules.loading = true;
  $('rules-load').disabled = true;
  set('rules-status', 'Loading rules…');
  try {
    const v = await get('/api/rules' + (setID ? '?set=' + setID : ''));
    rules.view = v; rules.edits.clear();
    const sel = clear($('rules-set'));
    for (const rs of v.ruleSets) sel.append(el('option', {value: rs.id, text: rs.name + (rs.name === v.activeName ? ' (in use)' : '')}));
    sel.value = v.selected;
    set('rules-source', plural(v.rules.length, 'RULE').toUpperCase());
    set('rules-status', 'Showing rule set "' + (v.ruleSets.find(r => r.id === v.selected) || {}).name + '". The server uses "' + v.activeName + '". ' + (v.catalogSource ? 'Descriptions and checks come from ' + v.catalogSource + '.' : ''));
    renderRules();
  } catch (e) { set('rules-status', e.message); fail(e); }
  rules.loading = false;
  $('rules-load').disabled = false;
  $('rules-load').textContent = 'Reload rules';
}
$('rules-load').addEventListener('click', () => loadRules($('rules-set').value));
$('rules-set').addEventListener('change', async () => {
  if (rules.edits.size && !(await confirmDialog('Discard your changes?', 'You have unsaved rule changes in this rule set.', 'Discard', true))) { $('rules-set').value = rules.view.selected; return; }
  loadRules($('rules-set').value);
});
let searchTimer = 0;
$('rules-search').addEventListener('input', () => { clearTimeout(searchTimer); searchTimer = setTimeout(renderRules, 200); });
$('rules-changed').addEventListener('change', renderRules);
$('rules-discard').addEventListener('click', () => { rules.edits.clear(); renderRules(); });
$('rules-save').addEventListener('click', async () => {
  const values = Object.fromEntries(rules.edits);
  $('rules-save').disabled = true;
  show('rules-errors', false);
  try {
    const r = await post('/api/rules', {set: rules.view.selected, values});
    notice('Saved ' + plural(r.saved, 'rule') + '.' + (r.pendingRestart ? ' Restart the server to use them.' : ' They apply when the server starts.'));
    await loadRules(rules.view.selected);
  } catch (e) {
    $('rules-errors').textContent = e.message; show('rules-errors', true); updateRulesButtons();
  }
});

// ---- Customize → Players -------------------------------------------------------------
const classes = ['', 'Warrior', 'Cleric', 'Paladin', 'Ranger', 'Shadow Knight', 'Druid', 'Monk', 'Bard', 'Rogue', 'Shaman', 'Necromancer', 'Wizard', 'Magician', 'Enchanter', 'Beastlord', 'Berserker'];
const races = {1: 'Human', 2: 'Barbarian', 3: 'Erudite', 4: 'Wood Elf', 5: 'High Elf', 6: 'Dark Elf', 7: 'Half Elf', 8: 'Dwarf', 9: 'Troll', 10: 'Ogre', 11: 'Halfling', 12: 'Gnome', 128: 'Iksar', 130: 'Vah Shir', 330: 'Froglok', 522: 'Drakkin'};
const statuses = [[0, 'Player'], [20, 'Guide'], [80, 'Quest troupe'], [100, 'Game master'], [150, 'Lead GM'], [200, 'Senior GM'], [250, 'Admin'], [255, 'Server admin']];
async function loadPlayers() {
  $('players-load').disabled = true;
  try {
    const res = await get('/api/players');
    const ab = clear($('account-list'));
    for (const a of res.accounts) {
      const sel = el('select', {'aria-label': 'Status of ' + a.name});
      const opts = statuses.some(([v]) => v === a.status) ? statuses : [...statuses, [a.status, 'Status ' + a.status]];
      for (const [v, n] of opts) sel.append(el('option', {value: v, text: n + ' (' + v + ')'}));
      sel.value = a.status;
      sel.addEventListener('change', async () => {
        try { await post('/api/players/status', {id: a.id, status: parseInt(sel.value, 10)}); notice(a.name + ' is now status ' + sel.value + '. It applies at the next login.'); } catch (e) { fail(e); sel.value = a.status; }
      });
      ab.append(el('tr', {}, el('td', {text: a.name}), el('td', {class: 'num', text: a.characters}), el('td', {text: a.created}), el('td', {}, sel)));
    }
    if (!res.accounts.length) ab.append(el('tr', {}, el('td', {colspan: '4', text: W.ownLogins ? 'Nobody has signed in yet.' : 'No accounts yet: log in once to create one.'})));
    const cb = clear($('char-list'));
    for (const c of res.characters) {
      cb.append(el('tr', {}, el('td', {text: c.name}), el('td', {class: 'num', text: c.level}), el('td', {text: classes[c.class] || c.class}),
        el('td', {text: races[c.race] || c.race}), el('td', {text: c.zone}), el('td', {text: c.account}), el('td', {text: c.lastLogin})));
    }
    if (!res.characters.length) cb.append(el('tr', {}, el('td', {colspan: '7', text: 'No characters yet.'})));
  } catch (e) { fail(e); }
  $('players-load').disabled = false;
  $('players-load').textContent = 'Reload';
}
$('players-load').addEventListener('click', loadPlayers);
// Accounts of a world whose login server does not make them by itself.
async function saveLogin(reset) {
  const name = $('login-name').value.trim(), password = $('login-password').value;
  for (const b of $('login-form').querySelectorAll('button')) b.disabled = true;
  try {
    await post('/api/players/login', {name, password, reset});
    $('login-password').value = '';
    notice(reset ? name + ' has a new password.' : 'Made the account ' + name + '. Sign in with it at the login screen.');
  } catch (e) { fail(e); }
  for (const b of $('login-form').querySelectorAll('button')) b.disabled = false;
}
$('login-form').addEventListener('submit', e => { e.preventDefault(); saveLogin(false); });
$('login-reset').addEventListener('click', async () => {
  const name = $('login-name').value.trim();
  if (await confirmDialog('Set a new password?', 'The account ' + (name || '(type its name first)') + ' gets the password you typed. Its characters stay.', 'Set password')) saveLogin(true);
});

// ---- Customize → Database ----------------------------------------------------------------
function renderDatabase(s) {
  const d = s.database;
  const tag = $('db-tag');
  const [text, st] = dbState(s);
  tag.textContent = text; tag.className = 'tag' + (st === 'running' ? ' done' : st === 'busy' ? ' warn' : '');
  let p = 'Stopped. It starts with the server and stops with it; the editors here open it for a moment while the server is off.';
  if (d.state === 'on' && d.mode === 'server') p = 'Running with the server. It stops when the server stops.';
  if (d.state === 'on' && d.mode === 'maintenance') p = 'Open for the editors while the server is off. It stops by itself in ' + countdown(d.stopsAt) + ' unless it is used again.';
  set('db-text', p);
  facts('db-facts', [['Address', '127.0.0.1:' + d.port + ' (' + W.pc + ' only)'], ['World database', d.imported ? 'Loaded' + (d.source ? ' · ' + d.source : '') : 'Not loaded yet'], ['Backups', String(d.backups)], ['Last backup', real(d.lastBackup) ? when(d.lastBackup) : 'None yet']]);
  show('db-close', d.state === 'on' && d.mode === 'maintenance');
  $('db-close').disabled = busy;
  $('sql-run').disabled = !d.imported;
  $('tables-load').disabled = !d.imported;
}
$('db-close').addEventListener('click', () => task('/api/db/close'));
const pager = {table: '', offset: 0};
function drawResult(res) {
  const t = clear($('sql-result'));
  if (!res || !res.columns || !res.columns.length) return;
  t.append(el('thead', {}, el('tr', {}, res.columns.map(c => el('th', {text: c})))));
  const tb = el('tbody');
  for (const row of res.rows) tb.append(el('tr', {}, row.map(v => el('td', {text: v}))));
  t.append(tb);
}
$('sql-run').addEventListener('click', async () => {
  const query = $('sql').value.trim();
  const write = $('sql-write').checked;
  if (!query) return;
  if (write && !(await confirmDialog('Run this change?', 'The database is backed up first. The server must be stopped.', 'Run', true))) return;
  $('sql-run').disabled = true; set('sql-status', 'Running…'); show('table-pager', false);
  try { const res = await post('/api/sql', {query, write}); drawResult(res); set('sql-status', res.message + (res.truncated ? ' (only the first 1000 are shown)' : '')); }
  catch (e) { set('sql-status', e.message); clear($('sql-result')); }
  $('sql-run').disabled = false;
});
$('tables-load').addEventListener('click', async () => {
  try {
    const res = await get('/api/tables');
    const tb = clear($('table-list'));
    for (const t of res.tables) {
      const tr = el('tr', {class: 'clickable', tabindex: '0', title: 'Show rows'}, el('td', {text: t.name}), el('td', {class: 'num', text: t.rows.toLocaleString()}), el('td', {class: 'num', text: bytes(t.bytes)}));
      const open = () => { pager.table = t.name; pager.offset = 0; showRows(); };
      tr.addEventListener('click', open); tr.addEventListener('keydown', e => { if (e.key === 'Enter') open(); });
      tb.append(tr);
    }
  } catch (e) { fail(e); }
});
async function showRows() {
  set('sql-status', 'Loading ' + pager.table + '…');
  try {
    const res = await get('/api/tables/rows?' + new URLSearchParams({table: pager.table, offset: pager.offset}));
    drawResult(res);
    set('sql-status', pager.table + ': ' + res.message);
    show('table-pager', true);
    $('page-prev').disabled = pager.offset === 0;
    $('page-next').disabled = res.rows.length < 100;
    $('sql').value = 'SELECT * FROM `' + pager.table + '` LIMIT 100 OFFSET ' + pager.offset;
  } catch (e) { set('sql-status', e.message); }
}
$('page-prev').addEventListener('click', () => { pager.offset = Math.max(0, pager.offset - 100); showRows(); });
$('page-next').addEventListener('click', () => { pager.offset += 100; showRows(); });

// ---- Manage → Updates: MultiEQ itself --------------------------------------------------
function renderApp(st) {
  const a = st.app || {};
  const tag = $('app-tag');
  if (!a.supported) { tag.textContent = 'Update by hand'; tag.className = 'tag'; }
  else if (a.error) { tag.textContent = 'Check failed'; tag.className = 'tag bad'; }
  else if (a.newer) { tag.textContent = 'Update available'; tag.className = 'tag warn'; }
  else if (real(a.checkedAt)) { tag.textContent = 'Up to date'; tag.className = 'tag done'; }
  else { tag.textContent = 'Not checked'; tag.className = 'tag'; }
  const notes = a.notesUrl ? el('a', {href: a.notesUrl, target: '_blank', rel: 'noopener', text: 'what\'s new'}) : null;
  facts('app-facts', [
    ['This version', a.current],
    ['Newest', a.available ? el('span', {}, a.available + (a.size ? ' (' + bytes(a.size) + ')' : '') + (notes ? ' · ' : ''), notes) : ''],
    ['Checked', real(a.checkedAt) ? when(a.checkedAt) : ''],
    ['Problem', a.error ? sentence(a.error) : ''],
  ]);
  const can = !!(a.newer && a.supported);
  show('app-install', can);
  $('app-install').disabled = busy;
  if (!a.supported) set('app-note', W.linux ? 'MultiEQ may not change the folder it is in, so it cannot replace itself. Move it into your home folder, or download new versions from the release page.' : 'This copy of MultiEQ cannot replace itself. Download the newest MultiEQ.exe from the release page instead.');
  else if (W.linux) set('app-note', 'Updating downloads the new MultiEQ from GitHub, checks it, puts it in place of this one and starts it; this page comes back by itself. The server stops first if it is running; your world, settings and backups are not touched.');
  show('app-update', can);
  if (can) {
    set('app-update-text', 'MultiEQ ' + a.available + ' is available (you have ' + a.current + ').');
    $('app-update-notes').href = a.notesUrl || '#';
    show('app-update-notes', !!a.notesUrl);
  }
  $('app-update-install').disabled = busy;
}
async function updateApp() {
  const a = (S && S.app) || {};
  if (S && S.snapshot.client.running > 0) { notice('Close EverQuest first: MultiEQ restarts to finish the update.', true); return; }
  const running = S && S.snapshot.server.state !== 'stopped';
  task('/api/app/update', {}, ['Update MultiEQ to ' + a.available + '?',
    'MultiEQ downloads the new version from GitHub, checks it and restarts' + (W.linux ? '; this page comes back by itself.' : ' in a new window.') + (running ? ' The server stops first.' : '') + ' Your world, settings and backups are not touched.',
    'Update and restart']);
}
$('app-install').addEventListener('click', updateApp);
$('app-update-install').addEventListener('click', updateApp);
$('app-check').addEventListener('click', async () => {
  $('app-check').disabled = true;
  try {
    const a = await post('/api/app/check');
    notice(a.error ? sentence(a.error) : a.newer ? 'MultiEQ ' + a.available + ' is available.' : 'MultiEQ ' + a.current + ' is the newest version.', !!a.error);
  } catch (e) { fail(e); }
  $('app-check').disabled = false;
});

// ---- Customize → Client add-on ---------------------------------------------------------
const addon = {view: null, edits: new Map(), loading: false};
const switches = n => n === 1 ? '1 switch' : n + ' switches';
async function loadAddon() {
  if (addon.loading) return;
  addon.loading = true;
  try {
    addon.view = await get('/api/addon');
    for (const [name, v] of addon.edits) {
      const o = addon.view.options.find(x => x.name === name);
      if (!o || o.value === v) addon.edits.delete(name);
    }
    renderAddon();
    drawAddonOptions();
  } catch (e) { fail(e); }
  addon.loading = false;
}
function addonCurrent(o) { return addon.edits.has(o.name) ? addon.edits.get(o.name) : o.value; }
function renderAddon() {
  const v = addon.view;
  if (!v || !S) return;
  const b = v.build;
  const hasDir = !!S.snapshot.client.dir;
  const tag = $('addon-tag');
  if (v.installed) { tag.textContent = 'Your build'; tag.className = 'tag done'; }
  else if (v.use && b) { tag.textContent = 'Built'; tag.className = 'tag warn'; }
  else { tag.textContent = "Server's"; tag.className = 'tag'; }
  facts('addon-facts', [
    ['In the game folder', !hasDir ? 'Choose a game folder first' : v.installed ? 'Your build' : v.use && b ? 'Your build, at the next Play' : "The server's add-on"],
    ['Last build', b ? when(b.builtAt) + ', ' + switches((b.changed || []).length) + ' changed' : 'None on this PC yet'],
    ['Built from', b ? b.source : ''],
    ['Compiler', v.compiler || 'Downloaded from Microsoft at the first build (' + v.compilerSize + ', once)'],
  ]);
  const st = $('addon-source-tag');
  st.textContent = v.sourceKind === 'folder' ? 'Your folder' : v.sourceKind === 'pack' ? (v.needsDownload ? 'Not downloaded' : 'Ready') : 'Not available';
  st.className = 'tag' + (v.sourceKind === 'none' || v.problem ? ' warn' : v.needsDownload ? '' : ' done');
  set('addon-source-text', v.sourceKind === 'folder' ? 'Built from your folder ' + v.sourceDir + '.'
    : v.sourceKind === 'pack' ? 'Built from the ' + v.source + (v.needsDownload ? '. Download it (a few MB) to see the switches.' : '.')
    : sentence(v.problem || 'Install the server first.'));
  show('addon-fetch', v.sourceKind === 'pack' && v.needsDownload);
  show('addon-pack-source', v.sourceKind === 'folder');
  const problem = v.sourceKind === 'folder' ? v.problem : '';
  set('addon-problem', problem ? sentence(problem) : ''); show('addon-problem', !!problem);
  show('addon-server', v.use);
  $('addon-build').disabled = busy || v.sourceKind === 'none' || !!problem;
  $('addon-pending-build').disabled = $('addon-build').disabled;
  $('addon-fetch').disabled = busy;
  $('addon-server').disabled = busy;
  const differs = !!b && v.options.some(o => b.options && o.name in b.options && b.options[o.name] !== o.value);
  show('addon-pending', !!b && v.use && (differs || v.stale));
  set('addon-pending-text', v.stale ? 'Your build came from an older server; it is rebuilt at the next Play, or now.' : 'Your saved switches differ from your last build.');
  const f = $('addon-folder');
  if (document.activeElement !== f && f.dataset.shown !== v.sourceDir) { f.value = v.sourceDir || ''; f.dataset.shown = v.sourceDir || ''; }
  set('addon-count', v.options.length ? switches(v.options.length).toUpperCase() : '');
  set('addon-status', v.unknown && v.unknown.length ? 'This source no longer has ' + v.unknown.join(', ') + '; those saved switches are ignored.' : 'The switches come from the add-on\'s _options.h. Saved switches are used at the next build and kept across server updates.');
  updateAddonButtons();
}
function drawAddonOptions() {
  const v = addon.view;
  const box = clear($('addon-list'));
  if (!v || !v.options.length) return;
  const q = $('addon-search').value.trim().toLowerCase();
  const onlyChanged = $('addon-changed').checked;
  const cats = new Map();
  for (const o of v.options) {
    if (q && !o.name.toLowerCase().includes(q) && !(o.description || '').toLowerCase().includes(q)) continue;
    if (onlyChanged && addonCurrent(o) === o.default) continue;
    const c = o.category || 'General';
    if (!cats.has(c)) cats.set(c, []);
    cats.get(c).push(o);
  }
  for (const [cat, list] of cats) {
    const det = el('details', {class: 'rule-category', open: true}, el('summary', {}, cat, el('span', {text: switches(list.length)})));
    for (const o of list) {
      const id = 'addon-opt-' + o.name.replace(/[^A-Za-z0-9]/g, '-');
      const sel = el('select', {id}, el('option', {value: 'true', text: 'On'}), el('option', {value: 'false', text: 'Off'}));
      sel.value = String(addonCurrent(o));
      const meta = 'Default ' + (o.default ? 'on' : 'off') + (o.value !== o.default ? ' · saved as ' + (o.value ? 'on' : 'off') : '');
      const row = el('div', {class: 'rule-entry' + (addon.edits.has(o.name) ? ' changed' : '')},
        el('label', {for: id}, o.name, o.description ? el('small', {text: o.description}) : null), sel, el('p', {class: 'meta', text: meta}));
      sel.addEventListener('change', () => {
        const val = sel.value === 'true';
        if (val === o.value) addon.edits.delete(o.name); else addon.edits.set(o.name, val);
        row.classList.toggle('changed', addon.edits.has(o.name));
        updateAddonButtons();
      });
      det.append(row);
    }
    box.append(det);
  }
  if (!cats.size) box.append(el('p', {class: 'hint', text: 'No switches match.'}));
}
function updateAddonButtons() {
  const n = addon.edits.size, v = addon.view;
  $('addon-save').disabled = !n;
  $('addon-save').textContent = n ? 'Save ' + switches(n) : 'Save switches';
  $('addon-discard').disabled = !n;
  $('addon-reset').disabled = !v || !v.options.some(o => addonCurrent(o) !== o.default);
  set('addon-build', n ? 'Save and build' : 'Build and install');
}
async function saveAddonSwitches() {
  const values = {};
  for (const o of addon.view.options) values[o.name] = addonCurrent(o);
  await post('/api/addon/options', {values});
  addon.edits.clear();
  await loadAddon();
}
async function buildAddon() {
  if (!addon.view) return;
  try { if (addon.edits.size) await saveAddonSwitches(); } catch (e) { fail(e); return; }
  let accept = false;
  if (!addon.view.compiler && !addon.view.licenseAccepted) {
    let lic;
    try { lic = await get('/api/addon/license'); } catch (e) { fail(e); return; }
    const ok = await confirmDialog('Download Microsoft\'s C++ compiler?',
      'The add-on is built with Microsoft\'s C++ compiler and Windows SDK. MultiEQ downloads them from Microsoft once (' + lic.size + ') into the world folder: nothing is installed into Windows and no administrator rights are needed. By continuing you accept Microsoft\'s license terms for the Visual Studio Build Tools.',
      'Accept and build', false, {href: lic.url, text: 'Read Microsoft\'s license terms'});
    if (!ok) return;
    accept = true;
  }
  task('/api/addon/build', {acceptLicense: accept});
}
async function useAddonFolder(dir) {
  try {
    await post('/api/addon/source', {dir});
    addon.edits.clear();
    await loadAddon();
    notice(dir ? 'The add-on is now built from ' + dir + '.' : 'The add-on is built from the server\'s source again.');
  } catch (e) { fail(e); }
}
$('addon-build').addEventListener('click', buildAddon);
$('addon-pending-build').addEventListener('click', buildAddon);
$('addon-save').addEventListener('click', async () => {
  try { await saveAddonSwitches(); notice('Saved. Your switches are used at the next build.'); } catch (e) { fail(e); }
});
$('addon-discard').addEventListener('click', () => { addon.edits.clear(); drawAddonOptions(); updateAddonButtons(); });
$('addon-reset').addEventListener('click', () => {
  for (const o of addon.view.options) { if (o.default === o.value) addon.edits.delete(o.name); else addon.edits.set(o.name, o.default); }
  drawAddonOptions(); updateAddonButtons();
});
let addonSearchTimer = 0;
$('addon-search').addEventListener('input', () => { clearTimeout(addonSearchTimer); addonSearchTimer = setTimeout(drawAddonOptions, 150); });
$('addon-changed').addEventListener('change', drawAddonOptions);
$('addon-fetch').addEventListener('click', () => task('/api/addon/fetch'));
$('addon-server').addEventListener('click', () => task('/api/addon/server', {}, ['Use the server\'s add-on?', 'The add-on GitHub built for the server goes back into the game folder. Your switches and your last build are kept, so you can build again at any time.', 'Use the server\'s']));
$('addon-browse').addEventListener('click', async () => {
  const dir = await openBrowser('folder', 'Choose the add-on source folder', $('addon-folder').value.trim());
  if (dir) { $('addon-folder').value = dir; useAddonFolder(dir); }
});
$('addon-folder-use').addEventListener('click', () => useAddonFolder($('addon-folder').value.trim()));
$('addon-pack-source').addEventListener('click', () => useAddonFolder(''));

// ---- Settings → Client ----------------------------------------------------------------------
function renderClient(s) {
  const c = s.client;
  const tag = $('client-tag');
  const gameOK = c.valid && c.fits;
  tag.textContent = !c.dir ? 'Not chosen' : gameOK ? (c.running ? 'Running' : 'Ready') : 'Problem';
  tag.className = 'tag' + (gameOK ? ' done' : c.dir ? ' bad' : ' warn');
  const f = $('client-folder');
  if (document.activeElement !== f && f.dataset.shown !== c.dir) { f.value = c.dir || ''; f.dataset.shown = c.dir || ''; }
  const list = clear($('client-checks'));
  const item = (ok, text) => list.append(el('li', {dataset: {state: ok ? 'ok' : (c.valid ? 'todo' : 'bad')}, text}));
  if (c.dir) {
    if (!gameOK) list.append(el('li', {dataset: {state: 'bad'}, text: sentence(c.problem)}));
    else {
      item(true, W.rof2 ? 'Rain of Fear 2 eqgame.exe' : 'The TAKP client, complete');
      if (W.rof2) item(c.patched, c.patched ? 'Spell book patch applied' : 'Spell book patch is added when you press Play');
      const files = W.rof2 ? 'Triptych interface files' : 'Add-on files of the server';
      item(c.overlay, c.overlay ? files + ' in place' : files + ' are added when you press Play');
      item(c.spells, c.spells ? 'Spell files from the server in place' : 'Spell files come from the server when it runs');
      item(!!c.eqhost, c.eqhost ? 'eqhost.txt points to ' + c.eqhost : 'eqhost.txt is written when you press Play');
    }
  }
  $('client-prepare').disabled = busy || !gameOK || c.running > 0;
  $('client-restore').disabled = busy || !c.dir || c.running > 0 || s.server.state !== 'stopped';
  const sw = $('stop-with-game');
  if (document.activeElement !== sw) sw.checked = s.settings.stopWithGame;
  const sx = $('silence-xml');
  if (document.activeElement !== sx) sx.checked = s.settings.silenceXmlWarning;
  renderSteam(s);
  set('carddata-state', c.cardData ? 'The card data is on the server.' : 'Copies the Legends of Norrath card files from the game folder, if it has them.');
}
// Steam and Proton (Linux).
let protonShown = ''; // the versions in the list
async function loadProton() {
  if (!W.linux) return;
  try {
    const {versions} = await get('/api/proton');
    protonShown = versions.map(v => v.id).join();
    const sel = clear($('proton'));
    sel.append(el('option', {value: '', text: versions.length ? 'Choose for me: ' + versions[0].name : 'No Proton is installed in Steam yet'}));
    for (const v of versions) sel.append(el('option', {value: v.id, text: v.name}));
    if (S) renderSteam(S.snapshot);
  } catch (e) { fail(e); }
}
function renderSteam(s) {
  const sel = $('proton');
  if (document.activeElement !== sel) sel.value = protonShown.split(',').includes(s.settings.proton) ? s.settings.proton : '';
  sel.disabled = !protonShown;
}
$('proton').addEventListener('change', () => saveSettings({proton: $('proton').value}, 'Saved. The game uses it the next time it opens.'));
$('steam-add').addEventListener('click', async () => {
  try { notice((await post('/api/steam/add')).note); } catch (e) { fail(e); }
});
// The launcher itself: its window for Game Mode is downloaded on the way.
for (const id of ['steam-add-launcher', 'home-steam-add']) $(id).addEventListener('click', () => task('/api/steam/launcher'));
$('client-browse').addEventListener('click', async () => {
  const dir = await browseGame($('client-folder').value.trim());
  if (!dir) return;
  $('client-folder').value = dir;
  if (!(await useFolder(dir))) $('client-folder').value = S.snapshot.client.dir; // the last one stays
});
$('client-use').addEventListener('click', () => useFolder($('client-folder').value.trim()));
$('client-find').addEventListener('click', () => loadCandidates('client-candidates'));
$('client-prepare').addEventListener('click', () => task('/api/client/prepare'));
$('client-restore').addEventListener('click', () => task('/api/client/restore', {}, ['Restore the original game files?', 'Every file MultiEQ changed or added in the game folder is put back as it was. Press Play to prepare the folder again later.', 'Restore files', true]));
$('stop-with-game').addEventListener('change', () => saveSettings({stopWithGame: $('stop-with-game').checked}, $('stop-with-game').checked ? 'The server stops when you leave the game.' : 'The server keeps running after you leave the game.'));
$('silence-xml').addEventListener('change', () => saveSettings({silenceXmlWarning: $('silence-xml').checked}, 'Saved. It applies when the game folder is next prepared.'));
$('carddata').addEventListener('click', () => task('/api/client/carddata'));

// ---- Settings → Repairs ---------------------------------------------------------------------------
function renderFixes(s) {
  const stopped = s.server.state === 'stopped';
  for (const id of ['fix-shared', 'fix-migrations']) $(id).disabled = busy || !stopped || !s.database.imported;
  $('fix-leftovers').disabled = busy;
  const f = s.fixes;
  show('nektulos-apply', f.nektulosAvailable && !f.nektulosApplied);
  show('nektulos-revert', f.nektulosApplied);
  $('nektulos-apply').disabled = $('nektulos-revert').disabled = busy;
  set('nektulos-text', !f.nektulosAvailable && !f.nektulosApplied ? 'The server files have no older Nektulos maps, so there is nothing to apply.' :
    f.nektulosApplied ? 'Applied: the older Nektulos Forest maps are in use. Undo puts the current ones back.' :
      'Uses the older Nektulos Forest maps, which fix falling through the world near the Neriak gates. Reversible.');
}
$('fix-shared').addEventListener('click', () => task('/api/repair/shared-memory'));
$('fix-migrations').addEventListener('click', () => task('/api/repair/migrations', {}, ['Run the database updates?', 'A backup is made first. Saved gameplay rules are kept.', 'Run updates']));
$('fix-leftovers').addEventListener('click', () => task('/api/repair/leftovers'));
$('nektulos-apply').addEventListener('click', () => task('/api/repair/nektulos', {apply: true}));
$('nektulos-revert').addEventListener('click', () => task('/api/repair/nektulos', {apply: false}));

// ---- Settings → Logs ------------------------------------------------------------------------------------
const log = {lines: [], seq: 0, pending: [], frame: 0};
function addLog(l) {
  if (l.seq <= log.seq) return;
  log.seq = l.seq;
  const t = new Date(l.time).toLocaleTimeString([], {hour: '2-digit', minute: '2-digit', second: '2-digit'});
  log.pending.push(t + '  ' + l.text);
  if (!log.frame) log.frame = requestAnimationFrame(flushLog);
}
function flushLog() {
  log.frame = 0;
  log.lines.push(...log.pending); log.pending = [];
  if (log.lines.length > 2000) log.lines = log.lines.slice(-1500);
  const pre = $('live-log');
  pre.textContent = log.lines.join('\n');
  if ($('log-follow').checked) pre.scrollTop = pre.scrollHeight;
}
async function catchUpLog() {
  try { const r = await get('/api/log?after=' + log.seq); for (const l of r.lines) addLog(l); } catch {}
}
async function loadLogFiles() {
  try {
    const res = await get('/api/logs');
    const sel = clear($('log-file'));
    for (const f of res.files) sel.append(el('option', {value: f.name, text: f.name + ' · ' + bytes(f.size) + ' · ' + when(f.modified)}));
    if (!res.files.length) sel.append(el('option', {value: '', text: 'No log files yet'}));
  } catch (e) { fail(e); }
}
$('logs-load').addEventListener('click', loadLogFiles);
$('log-view').addEventListener('click', async () => {
  const name = $('log-file').value;
  if (!name) return;
  try { const r = await get('/api/logs/view?' + new URLSearchParams({name})); const pre = $('log-text'); pre.textContent = r.text || '(empty)'; pre.hidden = false; pre.scrollTop = pre.scrollHeight; } catch (e) { fail(e); }
});
$('logs-export').addEventListener('click', async () => {
  try { const r = await post('/api/logs/export'); notice('Saved ' + r.path + '. It has no passwords; send it to whoever helps you.'); } catch (e) { fail(e); }
});
$('logs-clean').addEventListener('click', async () => {
  try { const r = await post('/api/logs/clean', {days: 14}); notice('Deleted ' + plural(r.removed, 'old log file') + '.'); loadLogFiles(); } catch (e) { fail(e); }
});

// ---- Settings → Theme --------------------------------------------------------------------------------------
const themeKey = 'multieq.launcher.theme';
const themeNames = {default: 'Default', necromancer: 'Necromancer', monk: 'Monk', '1999': '1999'};
// The theme is kept in the launcher's settings (the window's address changes
// at every start, and with it the browser's storage); the browser's copy only
// avoids a flash of the default theme while the window opens.
function applyTheme(value, persist) {
  const theme = Object.prototype.hasOwnProperty.call(themeNames, value) ? value : 'default';
  try { localStorage.setItem(themeKey, theme); } catch {}
  body.dataset.launcherTheme = theme;
  $('launcher-theme').value = theme;
  set('launcher-theme-status', themeNames[theme] + ' theme.');
  if (persist) savePrefs({theme}).catch(e => set('launcher-theme-status', themeNames[theme] + ' theme. It could not be saved: ' + e.message));
}
function savePrefs(change) {
  const prefs = {...((S && S.prefs) || {}), ...change};
  if (S) S.prefs = prefs;
  return post('/api/ui/prefs', prefs);
}
let savedTheme = 'default';
try { savedTheme = localStorage.getItem(themeKey) || 'default'; } catch {}
applyTheme(savedTheme, false);
$('launcher-theme').addEventListener('change', () => applyTheme($('launcher-theme').value, true));

// ---- player view --------------------------------------------------------------------------------------------
// One world, one main action, and the words a returning player needs. The
// full launcher is the Advanced view; the choice is kept with the settings.
let view = 'player';
function setView(v, persist) {
  view = v === 'advanced' ? 'advanced' : 'player';
  body.dataset.view = view;
  $('view-toggle').setAttribute('aria-pressed', String(view === 'advanced'));
  set('view-toggle-text', view === 'advanced' ? 'Player view' : 'Advanced');
  showWorldToggle();
  if (view === 'player') { body.dataset.area = 'play'; body.dataset.scene = 'play'; }
  else go(body.dataset.area || 'play');
  if (S) renderHome(S);
  if (persist) savePrefs({view}).catch(fail);
}
$('view-toggle').addEventListener('click', () => setView(view === 'advanced' ? 'player' : 'advanced', true));

// The dialog of the player view. Buttons are [label, action, primary].
let dialogReturn = null;
let popups = 0;
function popup(title, content, buttons = [['Close', null, true]]) {
  const d = $('home-dialog'), mine = ++popups;
  if (!d.open) dialogReturn = document.activeElement;
  set('home-dialog-title', title);
  clear($('home-dialog-body')).append(...[].concat(content));
  const opts = clear($('home-dialog-options'));
  for (const [label, action, primary] of buttons) {
    opts.append(el('button', {type: 'button', class: primary ? '' : 'secondary', text: label, onclick: async () => {
      if (!action) { d.close(); return; }
      const keep = await action();
      if (keep !== true && d.open && popups === mine) d.close(); // unless it goes on with the next one
    }}));
  }
  if (!d.open) d.showModal();
  const first = opts.querySelector('button') || $('home-dialog-close');
  first.focus();
}
$('home-dialog-close').addEventListener('click', () => $('home-dialog').close());
$('home-dialog').addEventListener('close', () => {
  const back = dialogReturn && document.contains(dialogReturn) && !dialogReturn.disabled ? dialogReturn : $('home-cta');
  dialogReturn = null;
  if (back && !back.hidden) back.focus();
});
const para = (...kids) => el('p', {}, ...kids);
const bold = t => el('b', {text: t});

// Who plays here: the account the player chose, or the only one there is.
function knownLogin(s) {
  const p = s.players, chars = (p && p.characters) || [];
  if (p && !chars.length) return p.onlyLogin || '';
  const mine = S && S.prefs && S.prefs.account;
  if (mine && chars.some(c => c.login === mine)) return mine;
  const logins = [...new Set(chars.map(c => c.login).filter(Boolean))];
  return logins.length === 1 ? logins[0] : '';
}
function charactersOf(s, login) {
  return ((s.players && s.players.characters) || []).filter(c => c.login === login);
}
// The sign-in words: "Sign in as oaktrail to find Rowan."
function signIn(s) {
  const p = s.players;
  if (s.world.needsLogin) return {first: true, make: true};
  if (p && p.logins === 0 && !(p.characters || []).length) return {first: true};
  const login = knownLogin(s);
  if (!login) return {unknown: !p};
  const c = charactersOf(s, login)[0];
  return {login, character: c ? c.name : ''};
}
function signInDesc(si) {
  if (si.make) return [document.createTextNode('Play asks for the account name and password you want, then opens your world.')];
  if (si.first) return [document.createTextNode('Choose a local account name and password in EverQuest.')];
  if (si.login) return si.character
    ? [document.createTextNode('Sign in as '), bold(si.login), document.createTextNode(' to find '), bold(si.character), document.createTextNode('.')]
    : [document.createTextNode('Sign in as '), bold(si.login), document.createTextNode('.')];
  return [document.createTextNode('Sign in with your usual account name and password.')];
}

// Failed starts stay on the page until a retry works (or the result is
// cleared by another task).
const startTitles = new Set(['Play', 'Start server', 'Restart server', 'Start the game']);
let dismissedFailure = 0;
function startFailure(st) {
  const r = st.result;
  return r && !r.ok && startTitles.has(r.title) && r.message !== 'Cancelled.' && r.seq > dismissedFailure ? r : null;
}

function stageOf(a) {
  const t = (a.status || '').toLowerCase();
  if (/opening everquest|game folder|spell/.test(t)) return 4;
  if (/zone|world server|login server|chat|query/.test(t)) return 3;
  if (/database|backing up|backup|shared memory|item and spell|updates/.test(t)) return 2;
  return 1;
}
let homeTimer = 0;

function renderHome(st) {
  clearTimeout(homeTimer);
  if (view !== 'player') return;
  const s = st.snapshot, a = st.activity, c = s.client, sv = s.server.state;
  const u = s.pack.update || {};
  const ls = s.server.lastStop;
  const si = signIn(s);
  const failure = startFailure(st);
  let status = 'Ready to play', tone = '', desc = [], hint = '', cta = 'Play ' + W.world, op = 'play', sec = '', op2 = '', icon = true, steps = 0;
  const text = t => [document.createTextNode(t)];
  if (a.busy) {
    const starting = startsWorld(a);
    status = starting ? 'Starting your world' : sentence(a.title || 'Working').replace(/\.$/, '');
    tone = 'neutral';
    desc = text(sentence(a.status || 'Getting ready'));
    const known = a.total > 0 && a.done >= 0;
    hint = (known ? bytes(a.done) + ' of ' + bytes(a.total) + ' · ' : '') + (starting ? 'Keep MultiEQ open. EverQuest opens by itself.' : 'This takes a moment.');
    if (real(a.since)) hint += ' · ' + since(a.since).replace(/^0 min$/, 'under a minute');
    cta = starting ? 'Starting…' : 'Working…'; op = 'none'; icon = false;
    sec = 'What’s happening?'; op2 = 'waiting';
    steps = starting ? stageOf(a) : 0;
  } else if (s.worldProblem) {
    status = 'Your world needs attention'; tone = 'attention';
    desc = text(s.worldProblem === 'damaged' ? 'MultiEQ found your world but couldn’t open it.' : 'Your world’s database is missing, although one was set up.');
    hint = 'Nothing was deleted or replaced. Review your backups before continuing.';
    cta = 'Review backups'; op = 'recovery'; icon = false; sec = 'Get help'; op2 = 'help';
  } else if (sv === 'running' && s.server.critical) {
    status = 'Your world has a problem'; tone = 'attention';
    desc = text(sentence(s.server.problem));
    hint = c.running ? 'EverQuest is still open; restarting disconnects it.' : 'Restarting usually fixes this.';
    cta = 'Restart the world'; op = 'restart'; icon = false; sec = 'Get help'; op2 = 'help';
  } else if (!c.dir || !c.valid || !c.fits) {
    const looked = !!candidates, found = fitting();
    if (!looked) findCandidates().catch(() => {});
    if (c.dir) {
      status = 'This game folder won’t work'; tone = 'attention';
      desc = text(sentence(c.problem));
      hint = 'Choose the folder with eqgame.exe of ' + W.need + '.';
      cta = 'Choose folder'; op = 'folder'; icon = false;
    } else if (found.length) {
      status = capital(W.client) + (found.length === 1 ? ' found' : ' found in ' + found.length + ' folders'); tone = 'neutral';
      desc = text('Use the EverQuest folder below. MultiEQ backs up the files it changes.');
      hint = found[0].dir + setupSize(s, u);
      cta = s.pack.installed ? 'Play ' + W.world : 'Set up and play'; op = 'usefolder';
      sec = 'Change folder'; op2 = 'folder';
    } else {
      status = looked ? 'Choose your game folder' : 'Looking for EverQuest…'; tone = 'neutral';
      desc = text(W.world + ' needs your EverQuest folder with ' + W.need + '.');
      hint = !looked ? '' : candidates.length ? 'Found ' + candidates[0].has + ' in ' + candidates[0].dir + ', which ' + W.world + ' cannot use.' : 'It was not found in the usual places.';
      cta = 'Choose folder'; op = 'folder'; icon = false;
    }
  } else if (c.running > 0) {
    status = 'EverQuest is open';
    if (si.make) { desc = text('Choose an account name and password at the login screen and sign in twice: the first try creates the account.'); hint = 'Use the same name and password every time you play.'; }
    else if (si.first) { desc = text('Choose a local account name and password in EverQuest.'); hint = 'Use the same name and password every time you play.'; }
    else { desc = text('Return to your game whenever you’re ready.'); hint = 'Camp out in EverQuest before you close the game.'; }
    cta = 'Return to game'; op = 'focus'; sec = 'How do I exit?'; op2 = 'exit';
  } else if (sv === 'running') {
    status = 'Your world is running';
    desc = text('EverQuest is closed. Play opens it again.');
    hint = s.server.problem ? sentence(s.server.problem) : 'Your world keeps running until you stop it.';
    op = si.make ? 'play' : 'client'; sec = 'Stop the world'; op2 = 'stop';
  } else if (failure) {
    status = 'The world didn’t finish starting'; tone = 'attention';
    desc = text(sentence(failure.message));
    hint = 'EverQuest hasn’t opened. Try again; if it happens twice, save a report for help.';
    cta = 'Try again'; sec = 'Get help'; op2 = 'help';
  } else if (!s.pack.installed || !s.pack.complete) {
    status = s.pack.installed ? 'Setup isn’t finished' : 'Ready to set up'; tone = 'neutral';
    desc = text(s.pack.installed ? 'Some server files are missing. Play downloads them and carries on.' : 'Play ' + (si.make ? 'asks for your account name, then ' : '') + 'downloads the server, sets up its database and prepares your game folder.');
    hint = c.dir + setupSize(s, u);
    cta = s.pack.installed ? 'Resume setup' : 'Set up and play'; sec = 'Change folder'; op2 = 'folder';
  } else {
    const fresh = ls && ls.clean && !ls.forced && (Date.now() - new Date(ls.at)) < 6 * 3600 * 1000;
    if (ls && ls.forced && (Date.now() - new Date(ls.at)) < 6 * 3600 * 1000) {
      status = 'Your world was stopped by force'; tone = 'attention';
      desc = text('Some zones had to be closed, so the last moments of play may not have been saved.');
      hint = 'You can play again; your characters are where the world last saved them.';
      sec = 'Get help'; op2 = 'help';
    } else if (fresh) {
      status = 'Your world closed normally';
      const login = knownLogin(s), ch = login ? charactersOf(s, login)[0] : null;
      desc = login && ch ? [document.createTextNode('Welcome back, '), bold(login), document.createTextNode('. ' + ch.name + ' is ready for your next visit.')]
        : text('Your characters are saved for your next visit.');
      hint = 'You can close MultiEQ or start playing again.';
      sec = 'Find my character'; op2 = 'find';
    } else {
      desc = signInDesc(si);
      hint = si.first ? 'Use the same name and password every time you play.'
        : si.login ? 'Use your usual password on the EverQuest login screen.'
        : si.unknown ? 'MultiEQ remembers your characters once you have played.' : 'Not sure which account? Find your character.';
      sec = si.first ? 'How does signing in work?' : 'Find my character'; op2 = si.first ? 'login' : 'find';
    }
    if (u.newer && u.available) {
      if (s.settings.autoUpdate) hint += ' Play installs the server update ' + u.available + (u.download ? ' first (' + bytes(u.download) + ').' : ' first.');
      else { desc = text('A server update is available. You can keep playing your installed version.'); sec = 'Review update'; op2 = 'update'; }
    }
  }

  const st0 = $('home-status');
  set('home-status', status);
  st0.className = 'home-status' + (tone ? ' ' + tone : '');
  clear($('home-desc')).append(...desc);
  set('home-hint', hint);
  const cbtn = $('home-cta');
  set('home-cta-text', cta);
  cbtn.dataset.op = op;
  cbtn.disabled = op === 'none' || (busy && op !== 'focus');
  cbtn.querySelector('svg').style.display = icon ? '' : 'none'; // an SVG element has no .hidden
  const sbtn = $('home-secondary');
  set('home-secondary', sec);
  sbtn.dataset.op = op2;
  show(sbtn, !!sec);
  sbtn.disabled = busy && !['waiting', 'help', 'find', 'exit', 'login'].includes(op2);
  const pr = $('home-steps');
  show(pr, steps > 0);
  if (steps) {
    const known = a.total > 0 && a.done >= 0;
    pr.max = known ? a.total : 4; pr.value = known ? a.done : steps;
  }
  // The launcher's own update.
  const app = st.app || {};
  show('home-app', !!(app.newer && app.supported));
  if (app.newer) set('home-app-text', 'MultiEQ ' + app.available + ' is available.');
  $('home-app-install').disabled = busy;
  show('home-steam', !!(W.linux && !gameMode && s.pack.installed && s.pack.complete && !busy && !(st.prefs || {}).steam));
  renderHomeDetails(st);
  if (a.busy) homeTimer = setTimeout(() => S && renderHome(S), 15000); // elapsed time
}

function setupSize(s, u) {
  if (!u.download) return '';
  const need = u.download * 3 + 2 * 1024 * 1024 * 1024;
  return '  ·  About ' + bytes(u.download) + ' to download. Allow ' + bytes(need) + ' of free space' + (s.freeBytes && s.freeBytes < need ? ' (only ' + bytes(s.freeBytes) + ' is free).' : '.');
}

function renderHomeDetails(st) {
  const s = st.snapshot, c = s.client, sv = s.server.state, a = st.activity;
  const lb = s.database.lastBackup;
  set('home-backup', real(lb) ? 'Last full backup ' + when(lb) : 'No full backup yet');
  const local = !s.server.endpoint || /^(127\.|localhost)/.test(s.server.endpoint);
  let world = 'Starts when you press Play';
  if (a.busy) world = sentence(a.status || a.title || 'Working');
  else if (s.worldProblem) world = 'Needs review';
  else if (sv === 'running') world = 'Running on ' + W.pc + ' · ' + plural(s.server.zones, 'zone') + ' up';
  else if (!s.pack.installed) world = 'Not set up yet';
  const rows = [
    ['Game folder', c.dir ? (c.valid && c.fits ? W.client + ' · ' + c.dir : sentence(c.problem)) : 'Not chosen yet'],
    ['World', world],
    ['Server', s.pack.installed ? s.pack.installed + (s.pack.update && s.pack.update.newer ? ' · update ' + s.pack.update.available + ' available' : '') : 'Not installed'],
    ['Connection', local ? capital(W.pc) + ' · plays offline' : 'Other PCs connect to ' + s.server.endpoint],
  ];
  const box = clear($('home-rows'));
  for (const [k, v] of rows) box.append(el('div', {}, el('b', {text: k}), v));
}

// What the buttons of the player view do.
async function homeAction(op) {
  const s = S && S.snapshot;
  switch (op) {
    case 'play': dismissedFailure = 0; return play();
    case 'client': return task('/api/client/start');
    case 'focus':
      return focusGame();
    case 'restart': return serverAction('restart');
    case 'stop': return stopServer();
    case 'usefolder': {
      const found = fitting();
      if (found.length !== 1) return chooseFolder();
      try { await post('/api/client/folder', {dir: found[0].dir}); } catch (e) { fail(e); return; }
      return play();
    }
    case 'folder': return chooseFolder();
    case 'find': return findCharacter();
    case 'help': return getHelp();
    case 'recovery': return reviewBackups();
    case 'update': return reviewUpdate();
    case 'waiting': return whatsHappening();
    case 'exit': return howToExit();
    case 'login': return popup('Signing in', [
      para(s.world.needsLogin ? 'Play asks for an account name and a password of your choice and makes the account on ' + W.pc + '. Type the same ones at the EverQuest login screen.'
        : 'At the EverQuest login screen, type an account name and a password of your choice. The first time, that creates your account on ' + W.pc + '.'),
      para('Use the same name and password every time: a different name opens a different, empty account.'),
    ]);
  }
}
$('home-cta').addEventListener('click', () => homeAction($('home-cta').dataset.op));
$('home-secondary').addEventListener('click', () => homeAction($('home-secondary').dataset.op));
$('home-app-install').addEventListener('click', () => $('app-update-install').click());

async function chooseFolder() {
  if (!candidates) {
    popup('Looking for EverQuest…', [para('One moment…')], [['Cancel', null]]);
    try { await findCandidates(); } catch (e) { fail(e); }
    if (!$('home-dialog').open) return;
  }
  const all = candidates || [];
  const use = dir => { $('home-dialog').close(); useFolder(dir); };
  popup('Choose your game folder', [
    para(W.world + ' needs ' + W.need + '. Choose the folder that contains ', bold('eqgame.exe'), '. MultiEQ backs up every file it changes there.'),
    all.length ? el('div', {class: 'candidates'}, all.map(f => folderButton(f, use))) : para('No EverQuest folder was found in the usual places' + (W.linux ? ': your home folder, the SD card, Steam’s libraries and the Windows drives of Proton, Lutris, Heroic and Bottles.' : '.')),
  ], [['Browse…', async () => {
    const dir = await browseGame(S && S.snapshot.client.dir);
    if (dir) await useFolder(dir);
  }, true], ['Look again', async () => {
    set('home-dialog-title', 'Looking for EverQuest…');
    try { await findCandidates(true); } catch (e) { fail(e); }
    chooseFolder();
    return true;
  }], ['Cancel', null]]);
}

function charRow(c, mine) {
  const line = [c.level ? 'Level ' + c.level + (c.class ? ' ' + c.class : '') : '', c.zone].filter(Boolean).join(' · ');
  return el('li', {class: mine ? 'mine' : ''},
    el('div', {}, el('b', {text: c.name}), el('small', {text: line + (real(c.lastPlayed) ? ' · played ' + when(c.lastPlayed) : '')})),
    el('div', {}, el('small', {text: 'Account'}), el('b', {text: c.login || '—'})),
    c.login ? el('button', {type: 'button', class: mine ? 'quiet small' : 'secondary small', text: mine ? 'Yours' : 'This is me', disabled: mine, onclick: async () => {
      try { await savePrefs({account: c.login}); notice('Play will remind you to sign in as ' + c.login + '.'); $('home-dialog').close(); } catch (e) { fail(e); }
    }}) : null);
}

function findCharacter(fresh) {
  const s = S.snapshot, p = s.players, chars = (p && p.characters) || [];
  const mine = knownLogin(s);
  const content = [];
  if (chars.length) {
    content.push(para('Use the account shown beside your character on the EverQuest login screen.'));
    content.push(el('ul', {class: 'char-list'}, chars.map(c => charRow(c, c.login === mine && !!S.prefs.account))));
    content.push(para('A different account name opens a different (empty) character list. Check the spelling before you restore a backup.'));
    if (real(p.at)) content.push(el('small', {text: 'As of ' + when(p.at) + '.'}));
  } else if (p) {
    content.push(para('Your world has no characters yet. At the login screen choose an account name and password, then create a character.'));
  } else {
    content.push(para('MultiEQ learns your characters while your world runs. Look them up now, or play once and look again.'));
  }
  const look = ['Look up now', async () => {
    set('home-dialog-title', 'Looking up your characters…');
    try { await post('/api/players/lookup'); } catch (e) { fail(e); return; }
    findCharacter(true);
    return true;
  }, !chars.length];
  const buttons = chars.length ? [['Got it', null, true], look, ['Get help', getHelp]] : [look, ['Close', null]];
  popup(fresh ? 'Your characters' : 'Find my character', content, buttons);
}

function getHelp(about) {
  const r = S && S.result;
  const problem = typeof about === 'string' ? about
    : S.snapshot.worldProblem ? 'The existing world could not be opened (' + S.snapshot.worldProblem + ').'
    : (S.snapshot.server.problem || (r && !r.ok ? r.title + ': ' + r.message : ''));
  const content = [para('Save a short report for the person helping you. You decide who gets it: nothing is sent anywhere.')];
  if (problem) content.push(el('p', {class: 'example'}, bold('What happened'), el('br'), problem));
  content.push(para('It has the MultiEQ and server versions, what went wrong and the end of the recent logs. Passwords and your user name are taken out.'));
  popup('Get help', content, [['Save help report', async () => {
    let res;
    try { res = await post('/api/help/report', {problem}); } catch (e) { fail(e); return true; }
    popup('Report saved', [para('Saved ', bold(res.name), ' in the exports folder of your world.'), para('Send that file to whoever helps you.')],
      [[gameMode ? 'Where is it?' : 'Open report folder', () => openFolder('exports'), true], ['Done', null]]);
    return true;
  }, true], ['User guide', () => { $('home-dialog').close(); openGuide('trouble'); }], ['Back', null]]);
}

async function reviewBackups() {
  let list = [];
  try { list = ((await get('/api/backups')).backups || []).filter(b => !b.partial); } catch (e) { fail(e); }
  const items = el('ul', {class: 'char-list'});
  for (const b of list.slice(0, 6)) {
    items.append(el('li', {},
      el('div', {}, el('b', {text: when(b.time)}), el('small', {text: reasonText(b.reason) + ' · ' + bytes(b.size)})),
      el('button', {type: 'button', class: 'secondary small', text: 'Review', onclick: () => { $('home-dialog').close(); restoreBackup(b); }})));
  }
  popup('Review backups', [
    para(S.snapshot.worldProblem === 'damaged'
      ? 'Your world’s database folder is incomplete. Restoring a backup builds it again; the damaged folder is kept aside, nothing is deleted.'
      : 'Your world’s database is missing. Restoring a backup brings it back.'),
    list.length ? items : para('There are no full backups. You can start a new world (your characters will not be in it) or get help first.'),
    para('Each backup is read through and shows how many characters it holds before anything is replaced.'),
  ], [['Get help', getHelp, !list.length], ['Start a new world', () => { $('home-dialog').close(); startNewWorld(); }], ['Back', null]]);
}

function reviewUpdate() {
  const u = S.snapshot.pack.update || {};
  popup('Server update', [
    para('Your installed server ', bold(S.snapshot.pack.installed || '—'), ' keeps working; the update can wait until you finish playing.'),
    el('p', {class: 'example'}, bold(W.world + ' ' + (u.available || '')), el('br'), (real(u.createdAt) ? 'Built ' + when(u.createdAt) + '. ' : '') + (u.download ? 'About ' + bytes(u.download) + ' to download; files that did not change stay on ' + W.pc + '.' : '')),
    para('Installing checks every download first and backs up your world at the next start. If anything fails, the installed files are put back.'),
  ], [['Install now', () => { $('home-dialog').close(); $('update-install').click(); }, true], ['Later', null]]);
}

const startsWorld = a => /start|play|restart/i.test(a.title || '') || !a.title;
function whatsHappening() {
  const a = S.activity;
  const now = el('p', {class: 'example'}, bold(sentence(a.title || 'Working')), el('br'), sentence(a.status || 'Getting ready') + (real(a.since) ? ' (' + since(a.since) + ' so far)' : ''));
  popup(startsWorld(a) ? 'Starting your world' : 'One moment', !startsWorld(a) ? now : [
    para('MultiEQ starts the local database, opens the world and waits until a zone is ready before it opens EverQuest.'),
    now,
    para('A first start downloads the server and loads the world, which can take a while. Later starts take seconds.'),
  ], a.cancelable ? [['Back', null, true], ['Cancel', async () => { try { await post('/api/cancel'); } catch (e) { fail(e); } }]] : [['Back', null, true]]);
}

function howToExit() {
  popup('Leaving EverQuest', [
    para('Return to game brings the open EverQuest window to the front.'),
    para('When you are done, camp out in the game (', bold('/camp'), ' while sitting) and exit. MultiEQ then saves and closes your world by itself' + (S.snapshot.settings.stopWithGame ? '.' : ' when you press Stop.')),
  ], [['Return to game', () => homeAction('focus'), true], ['Back', null]]);
}

// Help in the header: what fits the moment, then the guide and a report.
function helpMenu() {
  const s = S && S.snapshot;
  if (!s) return openGuide('index');
  if (S.activity.busy) return whatsHappening();
  if (s.worldProblem || startFailure(S) || (s.server.state === 'running' && s.server.problem)) return getHelp();
  if (s.client.running > 0) return howToExit();
  popup('Playing ' + W.world, [
    para('Press ', bold('Play ' + W.world), '. MultiEQ starts your world and opens EverQuest for you.'),
    para('Use the same account name and password every time. If your characters seem to be missing, check which account they belong to before changing any files.'),
  ], [['Find my character', findCharacter, true], ['User guide', () => { $('home-dialog').close(); openGuide('index'); }], ['Save help report', getHelp], ['Close', null]]);
}
$('help-open').addEventListener('click', helpMenu);
function openGuide(topic) {
  const back = document.activeElement;
  guide(topic);
  $('guide').showModal();
  $('guide').addEventListener('close', () => { if (back && document.contains(back) && !back.hidden) back.focus(); }, {once: true});
}

// The login reminder of the Advanced Play page says the same as Home.
function loginNote(s) {
  const si = signIn(s);
  if (si.make) return s.server.state === 'running' ? 'Make an account under Customize → Players, or sign in twice with a new name: the first try creates the account.' : 'Play asks for the account name and password you want and makes the account.';
  if (si.first) return 'At the login screen, choose an account name and password: the first login creates the account. Use the same ones next time.';
  if (si.login) return 'At the login screen, sign in as ' + si.login + (si.character ? ' to find ' + si.character : '') + '.';
  return 'At the login screen, sign in with your usual account name and password.';
}

// ---- user guide ------------------------------------------------------------------------------------------------
function guide(topic) {
  for (const b of document.querySelectorAll('#guide-topics button')) b.classList.toggle('active', b.dataset.topic === topic);
  for (const sct of document.querySelectorAll('#guide-text section')) sct.hidden = sct.dataset.topic !== topic;
}
for (const b of document.querySelectorAll('#guide-topics button')) b.addEventListener('click', () => guide(b.dataset.topic));
$('guide-open').addEventListener('click', () => { guide('index'); $('guide').showModal(); });

// ---- lazy loading per page ----------------------------------------------------------------------------------------
function onTab(tab) {
  if (tab === 'files') loadBackups();
  if (tab === 'gameplay' && !rules.view && S && S.snapshot.database.imported) loadRules();
  if (tab === 'players' && S && S.snapshot.database.imported && !$('account-list').children.length) loadPlayers();
  if (tab === 'logs') { loadLogFiles(); flushLog(); }
  if (tab === 'addon') loadAddon();
  if (tab === 'client') loadProton();
}

// ---- Game Mode ----------------------------------------------------------------------------------------------------------
// While the game covers this window, the window has nothing to draw.
const resting = st => !!gameMode && !document.hasFocus() && st.snapshot.client.running > 0 && !st.activity.busy;
window.addEventListener('focus', () => { if (gameMode && S) applyState(S); });
function startGameMode() {
  body.dataset.gamemode = '';
  window.MultiEQ = {name: gameMode, state: () => S, view: () => view, setView, go, post, popup, para, el, fail, helpMenu, chooseWorld, serverAction, areas, browser};
  document.head.append(el('link', {rel: 'stylesheet', href: 'pad.css'}), el('script', {src: 'pad.js'}));
  const say = opened.get('say');
  if (say) popup('EverQuest did not start', [el('p', {class: 'say', text: say})], [['OK', null, true], ['Get help', () => { getHelp(say); return true; }]]);
}

// ---- events from the launcher ------------------------------------------------------------------------------------------
let es = null;
let lastResult = 0;
let restarting = false;
function showResult(r) {
  notice(r.message || (r.ok ? r.title + ': done.' : r.title + ' failed.'), !r.ok, !!r.warn);
  post('/api/result/ack', {seq: r.seq}).catch(() => {});
}
// On Linux the new MultiEQ answers at the address of the old one, and this
// page becomes its window.
async function comeBack(version) {
  set('restarting-text', 'MultiEQ ' + version + ' starts in a moment; this page comes back by itself.');
  show('restarting', true);
  for (const end = Date.now() + 5 * 60000; Date.now() < end;) {
    await new Promise(done => setTimeout(done, 700));
    try { if ((await get('/api/ping')).version === version) { location.reload(); return; } } catch {}
  }
  set('restarting-text', 'MultiEQ ' + version + ' did not come back. Close this page and open MultiEQ again.');
}
function connect() {
  es = new EventSource('/api/events?t=' + encodeURIComponent(token));
  es.addEventListener('state', e => {
    show('offline', false);
    const st = JSON.parse(e.data);
    if (S === null) {
      const prefs = st.prefs || {};
      if (prefs.theme && prefs.theme !== body.dataset.launcherTheme) applyTheme(prefs.theme, false);
      catchUpLog();
      applyState(st);
      setView(prefs.view || 'player', false);
      if (gameMode) startGameMode();
      // A task that ended while no window was open: show a failure or a warning once.
      if (st.result) {
        lastResult = st.result.seq;
        if (st.result.seq > (st.resultAcked || 0) && (!st.result.ok || st.result.warn)) showResult(st.result);
      }
      if (selfTest) post('/api/selftest', {title: (view === 'player' ? $('home-status') : $('play-title')).textContent, errors: pageErrors}).catch(() => {});
      return;
    }
    if (resting(st)) { S = st; return; }
    applyState(st);
  });
  es.addEventListener('pad', e => window.dispatchEvent(new CustomEvent('multieq-pad', {detail: JSON.parse(e.data)})));
  es.addEventListener('activity', e => {
    if (!S) return;
    S.activity = JSON.parse(e.data);
    renderActivity(S.activity);
  });
  es.addEventListener('log', e => addLog(JSON.parse(e.data)));
  es.addEventListener('restart', e => {
    const r = JSON.parse(e.data);
    restarting = true;
    if (W.linux) { comeBack(r.version); return; }
    // An update started the new MultiEQ, which opens its own window.
    set('restarting-text', 'MultiEQ ' + r.version + ' opens in a new window in a moment; this one closes by itself.');
    show('restarting', true);
    setTimeout(() => {
      try { window.close(); } catch {}
      set('restarting-text', 'MultiEQ ' + r.version + ' opened in a new window; you can close this one.');
    }, 3000);
  });
  es.addEventListener('result', e => {
    const r = JSON.parse(e.data);
    if (r.seq <= lastResult) return;
    lastResult = r.seq;
    showResult(r);
    if (r.ok && r.title === 'Add MultiEQ to Steam') savePrefs({steam: true}).then(() => renderHome(S)).catch(fail);
    if (/back ?up|restore|import|update/i.test(r.title) && body.dataset.scene === 'files') loadBackups();
    if (body.dataset.scene === 'addon') loadAddon();
  });
  es.onerror = () => {
    if (restarting) { es.close(); return; } // the old launcher is gone; comeBack or a new window takes over
    if (es.readyState === EventSource.CLOSED) { show('offline', true); setTimeout(connect, 3000); }
    else show('offline', true);
  };
  es.onopen = () => show('offline', false);
}
if (!token) {
  show('offline', true);
  set('offline-text', 'This window was opened without its key. Close it and open MultiEQ again.');
} else connect();

// Countdowns and "running for" texts move even without new events.
setInterval(() => { if (S && !resting(S)) { renderBadges(S.snapshot); renderDatabase(S.snapshot); } }, 1000);
go('play');
})();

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
const token = (() => {
  const m = location.hash.match(/(?:^#|&)t=([0-9a-f]{16,})/);
  if (m) {
    try { sessionStorage.setItem('multieq.token', m[1]); } catch {}
    history.replaceState(null, '', location.pathname);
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

// ---- notices and dialogs --------------------------------------------------
let noticeTimer = 0;
function notice(text, error = false, warn = false) {
  const n = $('notice');
  clearTimeout(noticeTimer);
  clear(n).append(el('span', {text}), el('button', {type: 'button', class: 'quiet', 'aria-label': 'Dismiss', text: '✕', onclick: () => { n.hidden = true; }}));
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
      const li = el('li', {class: (e.dir ? '' : 'file ') + (e.game ? 'game' : ''), tabindex: '0', title: e.path},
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
  else if (res.game) hint = 'This folder has eqgame.exe.';
  else hint = 'Open the folder that contains eqgame.exe, then press Use this folder. Folders marked EverQuest have one.';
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
  $('browser').showModal();
  browse(start || '');
  return new Promise(resolve => { browser.resolve = resolve; });
}
$('browser').addEventListener('close', () => { if (browser.resolve) { const r = browser.resolve; browser.resolve = null; r(null); } });
$('browser-choose').addEventListener('click', finishBrowse);
$('browser-up').addEventListener('click', () => browse(browser.listing && browser.listing.parent || ''));
$('browser-go').addEventListener('click', () => browse($('browser-path').value.trim()));
$('browser-path').addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); browse($('browser-path').value.trim()); } });

// ---- navigation -------------------------------------------------------------
const areas = {play: ['play'], manage: ['setup', 'server', 'updates', 'files'], customize: ['gameplay', 'players', 'database', 'addon'], settings: ['client', 'fixes', 'logs', 'theme']};
const headlines = {
  play: ['Your next adventure.', 'Check your world, finish setup and return to the game.'],
  setup: ['Set up your world', 'Every step Play does, one at a time.'],
  server: ['Server', 'Start, stop and connect to the Triptych server.'],
  updates: ['Updates & builds', 'Keep the server and MultiEQ up to date.'],
  files: ['Backups & files', 'Your world, its database and its backups, in one folder.'],
  gameplay: ['Gameplay rules', 'Tune experience, level caps, bots and more.'],
  players: ['Players', 'Accounts, characters and game masters.'],
  database: ['Database', 'The portable MariaDB that holds the world.'],
  addon: ['Client add-on', 'Build dinput8.dll on this PC with your own switches.'],
  client: ['Game client', 'Your EverQuest Rain of Fear 2 folder.'],
  fixes: ['Repairs', 'Put things right after a crash or a bad update.'],
  logs: ['Logs', 'What the launcher and the server did.'],
  theme: ['Launcher theme', 'Choose the look of this window.'],
};
const lastTab = {manage: 'setup', customize: 'gameplay', settings: 'client'};
function go(area, tab) {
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
  const [h, p] = headlines[tab] || headlines.play;
  set('headline', h); set('summary', p);
  onTab(tab);
}
for (const b of document.querySelectorAll('.primary-nav button')) b.addEventListener('click', () => go(b.dataset.area));
for (const b of document.querySelectorAll('.secondary-nav button')) b.addEventListener('click', () => go(b.closest('nav').dataset.navArea, b.dataset.tab));
$('launcher-home').addEventListener('click', () => go('play'));
$('play-manage').addEventListener('click', () => go('manage', 'setup'));

function drawer(toggle, panel) {
  $(toggle).addEventListener('click', () => {
    const open = $(panel).hidden;
    $(panel).hidden = !open;
    $(toggle).setAttribute('aria-expanded', String(open));
  });
}
drawer('world-toggle', 'profile-drawer');
drawer('controls-toggle', 'manual-drawer');
for (const b of document.querySelectorAll('[data-open]')) {
  b.addEventListener('click', async () => {
    try { await post('/api/open', {what: b.dataset.open}); } catch (e) { fail(e); }
  });
}

// ---- state --------------------------------------------------------------------
let S = null;
let busy = false;
function applyState(st) {
  S = st;
  busy = st.activity.busy;
  const s = st.snapshot;
  renderActivity(st.activity);
  renderBadges(s);
  renderPlay(st);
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
  set('profile-status', 'Triptych keeps its server, portable database, backups and settings in ' + st.info.world + '. Other worlds come later.');
  for (const b of document.querySelectorAll('[data-needs-idle]')) b.disabled = busy;
  if (body.classList.contains('first-visit') && s.pack.installed) leaveWelcome();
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
  const ready = s.client.valid && s.client.rof2;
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
  const gameOK = c.valid && c.rof2;
  const prepared = c.patched && c.overlay && c.spells;
  return [
    {name: 'Game folder', detail: c.dir ? c.dir + (gameOK ? ' · Rain of Fear 2' : '') : 'Not chosen yet', state: gameOK ? 'ok' : (c.dir ? 'bad' : 'todo'), word: gameOK ? 'Ready' : (c.dir ? 'Problem' : 'Choose')},
    {name: 'Server files', detail: p.installed ? 'Installed ' + p.installed : 'Downloaded when you press Play', state: p.installed && p.complete ? 'ok' : 'todo', word: p.installed ? (p.complete ? 'Ready' : 'Repair') : 'To do'},
    {name: 'World database', detail: d.imported ? 'In the portable database' + (d.source ? ' (' + d.source + ')' : '') : 'Loaded at the first start', state: d.imported ? 'ok' : 'todo', word: d.imported ? 'Ready' : 'To do'},
    {name: 'Game files prepared', detail: prepared ? 'Spell book patch, interface and spell files in place' : 'Done when you press Play', state: prepared ? 'ok' : 'todo', word: prepared ? 'Ready' : 'To do'},
    {name: 'Server', detail: sv.state === 'running' ? 'Running for ' + since(sv.since) : 'Starts with Play, stops when you leave the game', state: sv.state === 'running' ? 'ok' : 'idle', word: serverWords[sv.state] || sv.state},
    {name: 'Database', detail: d.state !== 'on' ? 'Runs only while the server runs' : d.mode === 'maintenance' ? 'Open for an editor; stops by itself' : d.mode === 'server' ? 'Running with the server' : 'Starting', state: d.state === 'on' ? 'ok' : 'idle', word: d.state === 'on' ? 'On' : 'Off'},
  ];
}

let candidatesLoaded = false;
async function loadCandidates(target) {
  const box = clear($(target));
  box.append(el('small', {text: 'Looking for EverQuest folders…'}));
  try {
    const res = await get('/api/client/candidates');
    clear(box);
    for (const f of res.folders) {
      box.append(el('button', {type: 'button', class: 'secondary', onclick: () => useFolder(f.dir)}, f.dir, el('small', {text: f.rof2 ? 'Rain of Fear 2' : 'other version'})));
    }
    if (!res.folders.length) box.append(el('small', {text: 'No EverQuest folder was found in the usual places. Browse to the folder that contains eqgame.exe.'}));
  } catch (e) { clear(box).append(el('small', {text: e.message})); }
}
async function useFolder(dir) {
  if (!dir) { notice('Type the folder that contains eqgame.exe, or use Browse.', true); return; }
  try {
    await post('/api/client/folder', {dir});
    notice('Using the game folder ' + dir + '.');
  } catch (e) { fail(e); }
}

function renderPlay(st) {
  const s = st.snapshot, a = st.activity, c = s.client, sv = s.server.state;
  const gameOK = c.valid && c.rof2;
  let title, text, primary = 'Play Triptych', action = 'play', secondary = null, folder = false;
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
    text = c.dir ? sentence(c.problem) : 'MultiEQ needs the folder with eqgame.exe from EverQuest Rain of Fear 2. Pick one it found, or browse to it.';
    folder = true; primary = null;
  } else if (!c.rof2) {
    title = 'This game folder will not work';
    text = sentence(c.problem) + ' Choose the Rain of Fear 2 folder instead.';
    folder = true; primary = null;
  } else if (c.running > 0) {
    title = 'Triptych is running';
    text = 'EverQuest is open. The server has been up for ' + since(s.server.since) + '.';
    primary = 'Return to game'; action = 'focus'; secondary = 'stop';
  } else if (sv === 'running') {
    title = 'The server is running';
    const remote = s.server.endpoint && !/^(127\.|localhost|\[?::1)/.test(s.server.endpoint);
    text = 'Open EverQuest to play.' + (remote ? ' Players on other PCs connect to ' + s.server.endpoint + '.' : '');
    primary = 'Play Triptych'; action = 'client'; secondary = 'stop';
  } else if (!s.pack.installed) {
    title = 'Set up Triptych';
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
    bars.append(el('i', {dataset: {state: ch.state}}));
    list.append(el('li', {dataset: {state: ch.state}}, el('span', {}, ch.name, el('small', {text: ch.detail})), el('strong', {text: ch.word})));
  }
}
$('play-primary').addEventListener('click', async () => {
  const action = $('play-primary').dataset.action;
  if (action === 'focus') {
    try { const r = await post('/api/client/focus'); if (!r.focused) notice('The game window could not be brought to the front; use the taskbar.'); } catch (e) { fail(e); }
  } else if (action === 'client') task('/api/client/start');
  else if (action === 'restart') serverAction('restart');
  else if (action === 'backups') go('manage', 'files');
  else task('/api/play');
});
$('play-secondary').addEventListener('click', () => {
  if ($('play-secondary').dataset.action === 'newworld') startNewWorld();
  else stopServer();
});
function startNewWorld() {
  task('/api/world/new', {}, ['Start a new world?', 'MultiEQ forgets the missing or damaged world and loads a fresh starter world at the next start: characters from the old world are not in it. A damaged database folder is kept aside, and your backups stay in Manage → Backups. Restore a backup instead if you have one.', 'Start a new world', true]);
}
$('play-folder-browse').addEventListener('click', async () => {
  const dir = await openBrowser('folder', 'Choose the EverQuest folder', S && S.snapshot.client.dir);
  if (dir) { $('play-folder-input').value = dir; useFolder(dir); }
});
$('play-folder-use').addEventListener('click', () => useFolder($('play-folder-input').value.trim()));

// ---- Manage → Setup ------------------------------------------------------------
function renderSetup(s) {
  const c = s.client, p = s.pack, d = s.database;
  const steps = [
    {title: 'Choose your game folder', text: c.valid && c.rof2 ? c.dir : 'The folder with eqgame.exe from Rain of Fear 2.', ok: c.valid && c.rof2, label: c.dir ? 'Change' : 'Choose', run: async () => {
      const dir = await openBrowser('folder', 'Choose the EverQuest folder', c.dir); if (dir) useFolder(dir);
    }},
    {title: 'Install the server files', text: p.installed ? 'Installed ' + p.installed + (p.complete ? '' : ' (incomplete: install again)') : 'Downloads the Triptych server, Perl and the portable MariaDB from GitHub.', ok: p.installed && p.complete, label: p.installed ? 'Install again' : 'Install', run: () => task('/api/pack/install')},
    {title: 'Set up the database', text: d.imported ? 'The world database is loaded into the portable MariaDB.' : 'Happens at the first server start: the database is created and the world is loaded.', ok: d.imported, label: 'Start server', run: () => task('/api/server/start'), disabled: s.server.state !== 'stopped'},
    {title: 'Prepare the game folder', text: c.patched && c.overlay && c.spells ? 'Spell book patch, Triptych interface and spell files are in place.' : 'Adds the spell book patch and interface files now; the spell files come from the database when the server runs.', ok: c.patched && c.overlay && c.spells, label: 'Prepare', run: () => task('/api/client/prepare'), disabled: !(c.valid && c.rof2)},
    {title: 'Play', text: 'Starts the server and opens EverQuest.', ok: s.server.state === 'running' && c.running > 0, label: 'Play', run: () => task('/api/play'), disabled: !(c.valid && c.rof2)},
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
  const key = addrs.join(',') + '|' + s.settings.worldAddress;
  if (sel.dataset.key !== key && document.activeElement !== sel) {
    sel.dataset.key = key;
    clear(sel);
    for (const a of addrs) sel.append(el('option', {value: a, text: a === '127.0.0.1' ? '127.0.0.1 (this PC only)' : a}));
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
function commitLink(sha) {
  if (!sha) return '';
  return el('a', {href: 'https://github.com/Russianranger/Triptych-Triumvirate/commit/' + sha, target: '_blank', rel: 'noopener', text: sha.slice(0, 10)});
}
function renderUpdates(s) {
  const p = s.pack, u = p.update;
  const tag = $('pack-tag');
  tag.textContent = p.installed ? (p.complete ? 'Installed' : 'Incomplete') : 'Not installed';
  tag.className = 'tag' + (p.installed && p.complete ? ' done' : ' warn');
  facts('pack-facts', [['Version', p.installed || 'None yet'], ['Built', real(p.createdAt) ? when(p.createdAt) : ''], ['Source', commitLink(p.commit)], ['Channel', p.channel], ['From', s.settings.releaseRepo]]);
  const ut = $('update-tag');
  if (!real(u.checkedAt)) { ut.textContent = 'Not checked'; ut.className = 'tag'; }
  else if (u.error) { ut.textContent = 'Check failed'; ut.className = 'tag bad'; }
  else if (u.newer) { ut.textContent = 'Update available'; ut.className = 'tag warn'; }
  else { ut.textContent = 'Up to date'; ut.className = 'tag done'; }
  facts('update-facts', [['Newest', u.available], ['Built', real(u.createdAt) ? when(u.createdAt) : ''], ['Source', commitLink(u.commit)], ['Checked', real(u.checkedAt) ? when(u.checkedAt) : ''], ['Problem', u.error]]);
  show('update-install', u.newer && !!u.available);
  $('update-install').disabled = busy;
  $('pack-install').disabled = busy;
  $('pack-reinstall').disabled = busy || !p.installed || s.server.state !== 'stopped';
  const tb = $('test-builds');
  if (document.activeElement !== tb) tb.checked = s.settings.testBuilds;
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
  task('/api/pack/install', {full: true}, ['Reinstall every server file?', 'Every server program, quest, map, Perl and MariaDB file is downloaded again' + size + ' and replaced. Your world database, backups and settings are kept. The server must be stopped.', 'Reinstall all']);
});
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
    if (!res.accounts.length) ab.append(el('tr', {}, el('td', {colspan: '4', text: 'No accounts yet: log in once to create one.'})));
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
  facts('db-facts', [['Address', '127.0.0.1:' + d.port + ' (this PC only)'], ['World database', d.imported ? 'Loaded' + (d.source ? ' · ' + d.source : '') : 'Not loaded yet'], ['Backups', String(d.backups)], ['Last backup', real(d.lastBackup) ? when(d.lastBackup) : 'None yet']]);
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
  if (!a.supported) set('app-note', 'This copy of MultiEQ cannot replace itself (it is not the Windows program). Download the newest MultiEQ.exe from the release page instead.');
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
    'MultiEQ downloads the new version from GitHub, checks it and restarts in a new window.' + (running ? ' The server stops first.' : '') + ' Your world, settings and backups are not touched.',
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
  tag.textContent = !c.dir ? 'Not chosen' : c.valid && c.rof2 ? (c.running ? 'Running' : 'Ready') : 'Problem';
  tag.className = 'tag' + (c.valid && c.rof2 ? ' done' : c.dir ? ' bad' : ' warn');
  const f = $('client-folder');
  if (document.activeElement !== f && f.dataset.shown !== c.dir) { f.value = c.dir || ''; f.dataset.shown = c.dir || ''; }
  const list = clear($('client-checks'));
  const item = (ok, text) => list.append(el('li', {dataset: {state: ok ? 'ok' : (c.valid ? 'todo' : 'bad')}, text}));
  if (c.dir) {
    if (!c.valid || !c.rof2) list.append(el('li', {dataset: {state: 'bad'}, text: sentence(c.problem)}));
    else {
      item(c.rof2, 'Rain of Fear 2 eqgame.exe');
      item(c.patched, c.patched ? 'Spell book patch applied' : 'Spell book patch is added when you press Play');
      item(c.overlay, c.overlay ? 'Triptych interface files in place' : 'Interface files are added when you press Play');
      item(c.spells, c.spells ? 'Spell files from the server in place' : 'Spell files come from the server when it runs');
      item(!!c.eqhost, c.eqhost ? 'eqhost.txt points to ' + c.eqhost : 'eqhost.txt is written when you press Play');
    }
  }
  $('client-prepare').disabled = busy || !(c.valid && c.rof2) || c.running > 0;
  $('client-restore').disabled = busy || !c.dir || c.running > 0 || s.server.state !== 'stopped';
  const sw = $('stop-with-game');
  if (document.activeElement !== sw) sw.checked = s.settings.stopWithGame;
  const sx = $('silence-xml');
  if (document.activeElement !== sx) sx.checked = s.settings.silenceXmlWarning;
  set('carddata-state', c.cardData ? 'The card data is on the server.' : 'Copies the Legends of Norrath card files from the game folder, if it has them.');
}
$('client-browse').addEventListener('click', async () => {
  const dir = await openBrowser('folder', 'Choose the EverQuest folder', $('client-folder').value.trim());
  if (dir) { $('client-folder').value = dir; useFolder(dir); }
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
}

// ---- welcome (first visit) -------------------------------------------------------------------------------------------
function leaveWelcome() {
  body.classList.remove('first-visit');
  show('welcome', false);
  if (S && !(S.prefs && S.prefs.welcomed)) savePrefs({welcomed: true}).catch(() => {});
}
$('welcome-start').addEventListener('click', () => { leaveWelcome(); go('play'); });

// ---- events from the launcher ------------------------------------------------------------------------------------------
let es = null;
let lastResult = 0;
let restarting = false;
function showResult(r) {
  notice(r.message || (r.ok ? r.title + ': done.' : r.title + ' failed.'), !r.ok, !!r.warn);
  post('/api/result/ack', {seq: r.seq}).catch(() => {});
}
function connect() {
  es = new EventSource('/api/events?t=' + encodeURIComponent(token));
  es.addEventListener('state', e => {
    show('offline', false);
    const st = JSON.parse(e.data);
    if (S === null) {
      const prefs = st.prefs || {};
      if (prefs.theme && prefs.theme !== body.dataset.launcherTheme) applyTheme(prefs.theme, false);
      if (!prefs.welcomed && !st.snapshot.pack.installed) { body.classList.add('first-visit'); show('welcome', true); }
      catchUpLog();
      applyState(st);
      // A task that ended while no window was open: show a failure or a warning once.
      if (st.result) {
        lastResult = st.result.seq;
        if (st.result.seq > (st.resultAcked || 0) && (!st.result.ok || st.result.warn)) showResult(st.result);
      }
      if (selfTest) post('/api/selftest', {title: $('play-title').textContent, errors: pageErrors}).catch(() => {});
      return;
    }
    applyState(st);
  });
  es.addEventListener('activity', e => {
    if (!S) return;
    S.activity = JSON.parse(e.data);
    renderActivity(S.activity);
  });
  es.addEventListener('log', e => addLog(JSON.parse(e.data)));
  es.addEventListener('restart', e => {
    // An update started the new MultiEQ, which opens its own window.
    const r = JSON.parse(e.data);
    restarting = true;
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
    if (/back ?up|restore|import|update/i.test(r.title) && body.dataset.scene === 'files') loadBackups();
    if (body.dataset.scene === 'addon') loadAddon();
  });
  es.onerror = () => {
    if (restarting) { es.close(); return; } // the old launcher is gone; the new one has its own window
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
setInterval(() => { if (S) { renderBadges(S.snapshot); renderDatabase(S.snapshot); } }, 1000);
go('play');
})();

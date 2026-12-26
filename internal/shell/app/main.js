// The launcher's own window: the page that the launcher serves, and nothing
// else. In Steam's Game Mode it fills the screen.
'use strict';
const {app, BrowserWindow, Menu, screen, session, shell} = require('electron');

const want = JSON.parse(process.env.MULTIEQ_WINDOW); // {url, full, data}
const home = new URL(want.url).origin;
app.setPath('userData', want.data);

// It talks to the launcher and to nobody else: no spelling dictionaries, no
// updates of its parts.
for (const off of ['disable-background-networking', 'disable-component-update', 'disable-domain-reliability', 'no-pings']) app.commandLine.appendSwitch(off);
function alone(s) {
  s.setSpellCheckerEnabled(false);
  s.setSpellCheckerLanguages([]);
  s.setPermissionRequestHandler((_page, _what, answer) => answer(false));
  s.webRequest.onBeforeRequest((r, answer) => answer({cancel: /^(https?|wss?):/.test(r.url) && new URL(r.url).host !== new URL(home).host}));
}

app.whenReady().then(() => {
  alone(session.defaultSession);
  alone(session.fromPartition('multieq'));
  Menu.setApplicationMenu(null);
  const area = screen.getPrimaryDisplay().bounds;
  const place = want.full
    ? {x: area.x, y: area.y, width: area.width, height: area.height, frame: false, fullscreen: true}
    : {width: 1280, height: 860};
  const win = new BrowserWindow({
    ...place, title: 'MultiEQ', backgroundColor: '#0d1818',
    // Nothing the page keeps goes to the disk: the launcher has it all.
    webPreferences: {partition: 'multieq', sandbox: true, contextIsolation: true, nodeIntegration: false, spellcheck: false},
  });
  const page = win.webContents;

  // The page is made to be read from 1024 by 640 up. A Deck's screen has that
  // 1.25 times, a television more.
  const fit = () => {
    const [w, h] = win.getContentSize();
    page.setZoomFactor(want.full ? Math.min(4, Math.max(1, Math.min(w / 1024, h / 640))) : 1);
  };
  win.on('resize', fit);
  page.on('did-finish-load', fit);

  // Links to other places are for a browser. In Game Mode the page shows
  // their address itself.
  page.setWindowOpenHandler(({url}) => {
    if (!want.full && /^https:/.test(url)) shell.openExternal(url);
    return {action: 'deny'};
  });
  page.on('will-navigate', e => { if (new URL(e.url).origin !== home) e.preventDefault(); });

  // The launcher may be a moment behind, or restarting after an update.
  page.on('did-fail-load', (_e, _code, _text, _url, isMain) => { if (isMain) setTimeout(() => page.loadURL(want.url), 1000); });
  let gone = 0;
  page.on('render-process-gone', () => {
    if (++gone > 3) app.exit(1); // the program that opened this window knows what to do
    else setTimeout(() => page.loadURL(want.url), 1000);
  });
  page.loadURL(want.url);
});
app.on('window-all-closed', () => app.quit());

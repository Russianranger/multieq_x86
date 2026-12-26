# How MultiEQ works

## Pieces

| Where | What |
| --- | --- |
| `cmd/multieq` | `MultiEQ.exe`: serves the window, opens it, ends when it closes |
| `cmd/multieqctl` | the same launcher in a console, used by CI and for troubleshooting |
| `cmd/packtool` | writes and checks a server pack's `manifest.json`, the DLL check, the rule catalog |
| `internal/app` | finds the MultiEQ folder (default, portable, remembered), moves a 0.1 layout |
| `internal/web` | the window: a page embedded in the program (`ui/`), a JSON API and server-sent events on 127.0.0.1 |
| `internal/desktop` | the Edge app window, one launcher per folder |
| `internal/launch` | one world: install, start and stop, the database's life, the game, the management tools |
| `internal/rules` | gameplay rule catalog and checks |
| `internal/pack` | manifest format |
| `internal/ghrel`, `internal/fetch`, `internal/archive` | release lookup, verified resumable downloads, safe unzip |
| `internal/mariadb` | the portable MariaDB instance |
| `internal/eqemu` | server configs, boot order, ports, environment |
| `internal/eqclient`, `internal/spellbook` | the EverQuest clients (which one is in a folder), game folder preparation and the `eqgame.exe` patch |
| `internal/procs` | hidden server processes in a job object (Windows) or found through `/proc` (Linux) |
| `internal/session` | Linux: playing from Steam, the keeper and the runner |
| `internal/shell`, `internal/pad` | Linux: the window for Game Mode, and the controllers |
| `internal/steam`, `internal/directx` | Linux: Steam's folders and Proton versions, Microsoft's D3DX files |
| `packaging/`, `.github/workflows/server-pack.yml`, `linux.yml` | how server packs are built |

## Worlds

A world (`launch.World`) is a server (`eqemu.Server`), the client it is made
for (`eqclient.Kind`) and a folder under `worlds\` with its own database,
backups and settings. The rest of the launcher asks the world:

| | Triptych | TAKP |
| --- | --- | --- |
| Client | Rain of Fear 2: `eqgame.exe` built May 10, 2013 | December 2002, with `eqmac.exe` |
| Prepared with | spell book patch, `dinput8.dll`, interface files | `eqw.dll`, `eqgame.dll`, `d3d8.dll`, `eqclient.ini` defaults |
| Login port | UDP 5999 | UDP 6000 |
| Database updates | the server's own (`world database:updates`) | SQL files in the pack's `server/updates`, noted in the table `multieq_updates` |
| First account | made by the login server at the first login | made by the launcher (Play asks for it), stored the way the login server checks it |
| Quests | Perl and Lua | Lua |

Both use the same ports for world, zones and chat, so one runs at a time.
`launcher.json` in the MultiEQ folder remembers the world used last.

Each world has its own releases: `server-*` holds Triptych for Windows,
`linux-triptych-*` and `linux-takp-*` the packs for Linux. The manifest says
which world and system a pack is for, and the launcher refuses any other. A
component can name another release of the repository (`release`): the Linux
pack of a Triptych server takes the maps, quests, game add-on and world
database from the Windows release of the same server.

A pack in `packs/<world>/` in the MultiEQ folder is used instead of a
release: that is how a build is tried before it is published.

## The window

`MultiEQ.exe` listens on 127.0.0.1 (a free port) and opens
`http://127.0.0.1:<port>/#t=<token>` in a Microsoft Edge app window
(`--app`, its own profile in `ui\`, so it does not touch the player's
browser). Chrome is tried when Edge is missing, then the default browser.

- Every API call carries the random token (`X-MultiEQ-Token`; the event
  stream takes it as `?t=`). The token is in the address fragment, which the
  browser never sends. Requests for any host name other than 127.0.0.1 or
  localhost on that port, cross-site requests and other origins are refused.
  The page allows only its own scripts and styles (Content-Security-Policy),
  and the script sets text, never HTML.
- The page draws everything from the state the launcher pushes as
  server-sent events (state, progress, log lines, task results). Long tasks
  run in the background, one at a time.
- The folder browser is part of the page (it lists names only), because a web
  page cannot learn a folder's path and a dialog from a background program
  could open behind the window.
- One launcher per folder: `run\ui.json` holds the running launcher's port
  and token; starting MultiEQ again opens that launcher's window.
- When the window has been closed for 8 seconds and nobody is playing, the
  launcher stops the server and the database and exits. While the game runs
  the server stays up, and the window can be opened again.

The window opens in the player view (`body[data-view=player]`): one page
that turns the state into a few words and one main action (setup, ready,
starting with its stage and elapsed time, game open, a failed start with Try
again and Get help, a world that needs attention, closed normally), with
Find my character, Help and the world's details. **Advanced** shows the
launcher laid out like the TRASC Android launcher: Play, Manage, Customize
and Settings; the Controls drawer. The four themes with their artwork apply
to both. The view, the theme and the account the player picked in Find my
character are kept in `settings.json` (`ui`), not in the browser, because
the window's address changes at every start.

A task result the window has not shown (a failure while the window was
closed, say) is shown when a window opens; the window acknowledges results it
showed. Two quick clicks start one task: the server reserves the task slot
before replying, and the page disables its buttons at the click.

## The database's life

The portable MariaDB runs in one of two modes:

| Mode | When | Stops |
| --- | --- | --- |
| server | while the server runs (started first, stopped last) | with the server |
| maintenance | the server is off and an editor, a backup, a restore or an import needs it | after 2 idle minutes, or **Stop database now** |

A server start takes over a database open for maintenance. The idle timer
never stops the database while an editor query is using it.

## Editors

- **Gameplay rules** read `rule_sets`, the active rule set (`variables.RuleSet`,
  else `default`) and `rule_values`; rules missing from the database show the
  server's built-in value from `rule-catalog.json`. Every value is checked
  (type, bounds, length) before saving; `rule_values` is backed up to
  `backups\<db>-<time>-rules.sql.gz` and the changes are written in one
  transaction. The server reads rules when it starts.
- **SQL**: read mode runs one SELECT/SHOW/DESCRIBE/EXPLAIN in a read-only
  transaction (no file access); write mode needs the server stopped and makes
  a backup first.
- **Players**: accounts and characters; an account's status (255 = server
  admin) applies at its next login.

## Server packs

A server pack is a GitHub release of this repository tagged
`server-<yyyymmdd>-<run>-<commit>`, holding a `manifest.json` and one zip per
component:

| Component | File | Unpacked to | Notes |
| --- | --- | --- | --- |
| server | `server-<v>.zip` | `server\` | programs, their DLLs (vcpkg dependencies and the Visual C++ runtime, checked by `packtool deps`), opcode files, `plugin.pl`, config examples, `rule-catalog.json` (every rule's type, default and description from `common/ruletypes.h`, written by `packtool rules`) |
| maps | `maps-<v>.zip` | `server\maps\` | about 1 GB |
| quests | `quests-<v>.zip` | `server\quests\` | `Release-NMS-Quests` plus `Release-NMS-Plugins` as `quests\plugins` |
| client | `client-<v>.zip` | `runtime\client\`, then the game folder | `dinput8.dll` and `ClientFiles` |
| addon-source | `addon-source-<v>.zip` | `runtime\addon-source\`, only when the player builds the add-on | `Release-NMS-Client` without `ClientFiles` and `SpellIcons`; optional (older packs lack it) |
| perl | `perl-5.24.4.1.zip` | `runtime\perl\` | the Perl the server was compiled against |
| mariadb | `mariadb-12.3.3.zip` | `runtime\mariadb\` | |
| database | `release-peq-<date>.zip` | imported, not unpacked | only on first install |
| symbols | `symbols-<v>.zip` | not downloaded | `.pdb` files for crash dumps |

The manifest lists each file's SHA-256 and size, and its content hash: the
SHA-256 of every file's name, size and SHA-256 inside the zip, in name order
(`pack.ContentHash`, written by `packtool manifest`). Every pack zips its
components afresh, so the zips of two packs never match byte for byte even
when they hold the same files; the content hash does. The launcher downloads
only components whose zip and content both differ from what it installed
(for an unchanged component it only updates its record), into `cache\`, and
resumes interrupted downloads.

An update goes in all together or not at all:

1. Every changed component is downloaded and checked first. A failure here
   changes nothing (finished downloads are kept for next time).
2. Each one is unpacked into `.staging\new\<id>`.
3. `.staging\swap.json` records, per component, the installed entries that
   will be moved aside and the new entries that did not exist. Then each
   component's installed entries are moved to `.staging\old\<id>` and the
   new ones moved in (renames on the same drive).
4. If a move fails, everything already moved is put back. If the launcher is
   stopped in the middle (a power cut), the journal is undone before the
   next task. Only after the journal is removed are `installed.json` and the
   pack's manifest updated, so the records never claim files that are not
   there.

Once the components are in place, `cache\` is emptied except for the world
database while it waits to be imported. A new MariaDB is noted in
`installed.json`; at the next start the world is backed up and
`mariadb-upgrade` updates the system tables.

Play waits 10 seconds for the release check when the installed server is
complete (and plays it when GitHub is slow); a first setup or an update the
player asked for waits 45 seconds. With **Install server updates when I press
Play** off, Play does not look at all. **Repair** puts back missing files
(it compares records and top-level entries, not file contents); **Reinstall
all** downloads and replaces every component except the world database.

Server packs are published with `--latest=false`, so "latest release" always
means the launcher and `releases/latest/download/MultiEQ.exe` stays a fixed
link. Test packs are pre-releases; the launcher ignores them unless
**Include test builds** is on (Manage → Updates & builds).

## World folder

`C:\MultiEQ\worlds\triptych` (or under `MultiEQ-data` beside the program in
portable mode; `%LOCALAPPDATA%\MultiEQ\location.json` remembers a folder that
is not the default):

```
settings.json    choices and generated passwords (this PC only)
installed.json   what is installed      pack-manifest.json   the installed pack's manifest
cache\           downloaded zips
runtime\perl\    runtime\mariadb\    runtime\client\    runtime\addon-source\    runtime\msvc\ (the compiler, once downloaded)
database\my.ini  database\client.cnf (root password for the tools)  database\mysql\ (databases)
server\          programs, eqemu_config.json, login.json, rule-catalog.json, maps\, quests\, shared\, logs\, lon_data\
backups\         release_peq-<time>-<reason>.sql.gz, rules-pending.json while a migration runs, nektulos\
client-backup\   folder-<hash of the game folder>\ledger.json and files\: originals of every game file changed, one record per game folder
client-addon\    state.json (switches, source folder, license accepted), dinput8.dll and build.json of the last build
logs\            launcher.log, console-*.log of every server program, mariadb*.log
exports\         help reports and log bundles (passwords, keys and the Windows user name removed)
players.json     the last known characters and the account name each signs in with
.staging\        unpacked components and the journal of an update being swapped in
```

If `settings.json` is lost, the database password is read back from
`database\client.cnf`. MultiEQ 0.1 kept these directly in `C:\MultiEQ` (with
`data\` for the database) and its settings in `%LOCALAPPDATA%\MultiEQ`; they
are moved into the world folder on the first start (renames, nothing copied).

## Play, step by step

1. **Game folder.** The saved one. The window asks for it before Play: it
   lists folders found in the usual places (drive roots, Program Files, Steam,
   the user's folders, two levels deep) and has its own folder browser.
2. **Pack.** List releases (one unauthenticated REST call), pick the newest
   `server-*` release, download and parse its `manifest.json` (checked against
   GitHub's asset digest). Offline or rate-limited: use the installed pack.
3. **Leftovers.** Programs running from the world folder (a crashed session)
   are ended. Nothing outside the world folder is touched.
4. **Install** changed components (free space is checked first).
5. **Game folder prep** (before the server starts, so a wrong folder is
   reported quickly):
   - `eqgame.exe` gets the 1440-slot spell book patch and the 4 GB flag. The
     server sends 1440 spell book slots; an unpatched client cannot enter the
     world. The patch checks all 117 places it changes before changing any,
     and refuses any other build of `eqgame.exe`.
   - `dinput8.dll` and the UI files are copied in.
   - String 3146 in `eqstr_us.txt` (the "XML files are not compatible" popup)
     is blanked, because following its advice resets the custom windows.
   Every file is backed up to `client-backup\` before its first change, in
   a record of that game folder's own: restoring one folder never writes
   another folder's originals into it. (MultiEQ 0.2 kept one record for all
   folders; it is moved to the folder `installed.json` names.)
6. **Database.** `mariadb-install-db` on first run (the generated passwords
   are saved first); then `mariadbd` with our `my.ini` (127.0.0.1:13306 only).
   Setup never clears a database folder that has files: a folder without
   MariaDB's own tables stops Play with "Your world needs attention" (the
   leftover of a first setup that never finished is moved aside instead).
   If the `release_peq` database is missing it is imported from the pack,
   but only for a world that was never loaded: a loaded world that is gone
   stops Play the same way, and the window offers its backups. The import strips stray lines at the top of
   `release-peq.sql` (release-2026-12-01 has four bare lines from a broken
   header comment, twice, which stop `mysql < release-peq.sql` with a syntax
   error). An existing database with characters is never dropped. The `eqemu`
   account is created or its password reset.
7. **Configs.** `eqemu_config.json` and `login.json` are rendered from the
   pack's examples, keeping key order and JSON types. The login web API is
   turned off (it listens on every network interface and nothing uses it).
   The login server creates an account for an unknown name only while the
   world has no login account yet, or when the owner allows it (Players).
   World's console is kept on 127.0.0.1:9002: the launcher stops the server
   through it.
8. **Backup** of `release_peq` when the pack changed since the last boot, or
   once a day (unless turned off). Automatic backups beyond the number to keep
   (7) are removed; backups made with **Back up now** are not.
9. **Migrations.** `world.exe database:updates --skip-backup` with
   `FORCE_INTERACTIVE=1` (otherwise world waits 60 s for a y/n nobody can type
   and quits). It runs every start and does nothing when up to date. Saved
   gameplay rules survive it: `rule_values` is written to
   `backups\rules-pending.json` first and put back after (the journal stays
   until it has been applied, so a crash in between loses nothing).
10. **Zone workers.** The `launcher` row named `trasc` gets the chosen number
    of dynamic zones: 15 by default, so players spread over many zones are
    not left waiting for a free one. (Before 0.3.1 the default was 4; a world
    still on 4 moves to 15 once, a number chosen by hand is kept.)
11. **Shared memory.** When the pack changed, migrations ran or the segments
    are missing, `shared\` is cleared and `shared_memory.exe` rebuilds the item
    and spell segments that zones read.
12. **Client data.** `export_client_files.exe` writes `spells_us.txt`,
    `dbstr_us.txt`, `SkillCaps.txt` and `BaseData.txt`, which go into the game
    folder and its `Resources\`. `eqhost.txt` points at `127.0.0.1:5999`. The
    Legends of Norrath card data is copied from the game to `server\lon_data`.
13. **Boot**, in the order of the fork's `start-servers.bat`: loginserver
    (ready when TCP 5998 accepts), world (TCP 9001), ucs, queryserv,
    `eqlaunch trasc`. Ports owned by another program are reported by name.
    The server counts as running only when world reports a zone server ready
    (`zonestatus` on its console: "N zones are static zones, N zones are
    booted zones, N zones available"); world or eqlaunch stopping on the way
    fails the start. While the server runs, world is asked every 20 seconds;
    no zone servers twice in a row, or a server program that stopped on its
    own, is shown as a problem with **Restart**.
14. **Game.** `eqgame.exe patchme` from the game folder. A game that closes
    within 3 seconds with an error code is reported as a failure. When the
    last game window closes the server is stopped (unless turned off); a
    task still running (an editor query, say) is waited for first. The
    character list (`players.json`) is refreshed when the server starts and
    stops, while its database is up anyway.

## Stopping

Like the Android launcher, the server is stopped so that every zone saves:

1. `eqlaunch` is closed, so it does not start zones again.
2. `worldshutdown now` is sent to world's console (127.0.0.1:9002; local
   connections are admin). World tells every zone to save (`entity_list.Save()`)
   and shut down, then exits itself.
3. The launcher waits up to 90 seconds for world and every zone to exit, then
   ends whatever is left, then the other server programs. A stop that had to
   end zones is reported as a warning, not as done.
4. After the world's first clean stop (and unless daily backups are off),
   a first full backup is made while the database is still up.
5. MariaDB is shut down cleanly (`mariadb-admin shutdown`).

Stop, restart and server updates refuse to run under an open game unless the
player confirmed it in the window.

Steps that must not be interrupted (stopping, restoring or importing a
database, the database updates) offer no Cancel in the window.

All server programs run hidden with their output in `logs\console-*.log`. The
launcher puts itself in a job object with kill-on-close, so if it crashes
every server program ends with it; the game is started outside the job.

## Linux and SteamOS

The launcher's folder is `~/MultiEQ`; everything above holds there too, with
these differences.

**Two programs.** When a player picks *Exit game*, or Steam closes, Steam ends
every program that came out of the shortcut it started, at once. A server
among them gets no time to save. And Game Mode shows only windows of programs
that came from Steam. So the work is shared:

- The **keeper** (`multieq -keeper`) is the launcher without a window: it
  serves the API and runs the server and the database. `systemd-run --user`
  starts it as a service of the user, outside Steam's reach. (Without systemd
  it is only detached.)
- The **runner** (`multieq play takp`) is what the Steam entry starts. It asks
  the keeper for the world, shows its steps with zenity or kdialog, and opens
  the game as its own child, in the environment Steam gave it: the keeper sends
  it an `open` event with the command, and it answers with the process
  (`internal/web/runner.go`, `internal/session`).

The runner holds an event connection to the keeper, like a window. However the
runner ends, killed included, the connection ends with it; the keeper then does
what it does when the last window closes: it has the world save, stops
everything in order and ends. At a shutdown systemd sends the keeper alone
SIGTERM (`KillMode=mixed`) and waits up to 110 seconds. A new session that
starts while the last world still saves waits for it.

`multieq` without arguments opens the window on the keeper, in a Chromium-based
browser as an app window or in the default browser.

**Game Mode.** There (`XDG_CURRENT_DESKTOP=gamescope`, or Steam's Big Picture)
`multieq` is a runner that shows the page itself (`cmd/multieq/gamemode_linux.go`,
`session.Window`). It stays as long as its window and any game it opened, so Steam
does too.

- *The window* (`internal/shell`) is Electron with a script of some 60 lines:
  one page, full screen, no way to another address. It is pinned by version and
  SHA-256 and downloaded into `window/` when it is first needed. gamescope finds
  out whose window something is by walking up from its process to Steam's
  `reaper`, and among the windows of one entry it shows the one that was mapped
  last: the game covers the launcher, which is there again after it. Electron
  takes GTK 3, NSS, ALSA, CUPS' library and Mesa from the system; SteamOS has
  them all (checked against the package list of 3.9.5). If the window fails, a
  browser that is installed takes its place, and if there is none, a dialog says
  so.
- *The controller* (`internal/pad`) is read from `/dev/input` as games do it,
  Steam's virtual one (28de:11ff) before any other. Browsers often do not see
  it. What happens goes from the runner to the keeper (`/api/runner/pad`) and on
  to the page as an event; the page ignores it while it does not have the focus,
  because then it is meant for the game.
- *The page* gets `?gamemode=<name>` and loads `pad.js`, which highlights one
  control and moves between those that are visible by where they are on the
  screen, so the rest of the page knows nothing of it. Lists open inside the
  page, since a system list is a window of its own. The name connects the page
  with its runner: Steam's keyboard (`steam://open/keyboard`) and closing the
  window are things only the runner can do.
- A world's own entry (`multieq play takp`) uses zenity to show its progress, and
  the window to ask for something or to say what went wrong.

**Processes** are found through `/proc`, Windows programs under Wine included
(by their name and working folder). There is no job object: children get
SIGKILL when the thread that started them ends (`Pdeathsig`), except MariaDB,
which gets SIGTERM so that it closes its files; programs that are left anyway
are ended at the next start.

**Libraries.** SteamOS lets nobody install any. The packs carry every library
their programs need except glibc's (`packaging/linux/bundle.sh`), found through
an `RPATH` relative to the program, which comes before the `LD_LIBRARY_PATH`
that Steam sets. They are built on Debian 12 for its older glibc. The launcher
is one static file.

**The game** runs through a Proton that Steam has installed, inside the Steam
Linux Runtime its manifest names, the way Steam does it
(`internal/steam`): `STEAM_COMPAT_DATA_PATH` is `proton/` in the world's folder.
`WINEDLLOVERRIDES` names the client's own DLLs. Microsoft's D3DX files, which
Wine's own versions do not replace fully for these clients, are taken from the
DirectX runtime package Microsoft publishes (checked against its SHA-256) and
put beside `eqgame.exe`, recorded like every other changed file. On a Deck
(`/sys/devices/virtual/dmi/id`), the first preparation sets 1280 × 800.

**File names.** The clients were made for Windows, where case does not matter:
files are looked up without it (`eqclient.Path`), so a second `eqw.dll` never
lands beside `EQW.dll`. MariaDB keeps the case of table names, as on Android.

## Updating the launcher

`internal/selfupdate` looks at the release GitHub marks as the latest (the
launcher releases; server packs are published without the mark), or else
the newest `launcher-v*` release in the list, and compares versions
(a development build, `0.0.0-dev+<commit>`, is older than any release). The
window checks once when it opens. **Update and restart** downloads
`MultiEQ.exe` as `MultiEQ.exe.new` beside the running program, checks it
against GitHub's SHA-256 of the file (or `MultiEQ.exe.sha256` from the
release), checks that it is a 64-bit Windows program and that it prints the
release's version when run with `-version`. Only then is the server stopped
(when running; the game must be closed), the running program renamed to
`MultiEQ.exe.old` (Windows allows renaming a running program, not replacing
it) and the new one put in its place. The new program is started outside the
launcher's job object with `-restart-after <pid>`; it waits for the old
launcher to exit (which releases the window lock), opens its own window and
removes `MultiEQ.exe.old`. The old window is told to close. If the new
program cannot be started, the old one is put back.

On Linux the release's file is `MultiEQ-linux-x86_64.tar.gz` with two programs,
`multieq` and `multieqctl`, and both are replaced together: the new files are
written beside them, checked the same way (64-bit x86 programs that print the
release's version), the old ones get a second name (`.old`) and the new ones
take their place in one step each. The new keeper is started as a service like
the first, waits for the old one to save and end, and takes over its port and
token (`run/next.json`, readable by the user only). So the page that is open
finds it at the same address and loads itself again. In Game Mode the runner
then turns into the new version too (`exec`), and Steam goes on following it.

A test version (`0.4.0-test.1`) and a development build also take pre-releases
into account; other versions do not. Releases without a file for the system are
passed over, so older ones that have only `MultiEQ.exe` do no harm.

## Building the client add-on

`internal/msvc` downloads a portable compiler the way Visual Studio's
installer would, but only what one 32-bit DLL needs: it reads Microsoft's
channel (`https://aka.ms/vs/17/release/channel`) and package list, picks the
newest MSVC 14.x and Windows SDK, downloads the x86-hosted x86 tools, the CRT
headers and libraries and the redistributable DLLs the tools need (VSIX files,
unzipped) and the SDK's headers, UCRT and x86 libraries (MSIs and their cabs,
extracted with `msiexec /a`, which installs nothing), checks every file's
SHA-256 from the package list, and writes `toolchain.json`. The player accepts
the Build Tools' license terms first; the window links them.

`internal/addon` reads the project instead of running MSBuild:
`eqgame_dll.vcxproj`'s Release|Win32 configuration becomes cl.exe and
link.exe options (warning level, optimisation, runtime, packing, defines,
include and library folders, module definition file, default libraries), with
C++ and C files compiled in two `/MP` batches through response files. The
switches are the `bool name = true/false;` lines of `_options.h`, with the
comments above them as descriptions; the build works on a copy of the source
with the player's values written in. The result must be a 32-bit DLL that
exports `DirectInput8Create`, or it is not installed.

The source is the installed pack's `addon-source` component (downloaded when
the page first needs it) or a folder the player chooses. The DLL goes into the
game folder through the same ledger as the other files, so Restore puts the
original back. After each Play prepares the game folder, the player's build is
put back over the server's copy; a build made from an older pack's source is
rebuilt first, and if that fails the server's add-on is used and Play goes on.

## Testing

`go test ./...` runs everything that does not need Windows, including the
whole pipeline against stand-in programs (`internal/launch/testdata/fakebin`,
which also plays world's console with its `zonestatus` answer and the
database's answers) and a stand-in `eqgame.exe` that the spell book patch
accepts. The stand-in server uses the real server's fixed ports, so test
processes take turns through a lock (a listening socket on 127.0.0.1:47391).
The safety tests break things on purpose: a database folder without system
tables, a missing world, truncated and wrong database files, a failing
import, a full disk during a backup, a failed download, a failed and an
interrupted update swap, zones that never come up, and help reports checked
for planted passwords and user names in every file. The web tests drive the API
end to end and check that every element the script uses exists in the page. The patch is
also checked byte for byte against the original JavaScript when Node.js is
installed. The Windows job in CI runs the same tests on Windows and
`MultiEQ.exe -selftest`, which loads the window in headless Edge and checks
that the page drew the launcher's state. Every server pack is booted on a
Windows runner before it is published; the boot test also checks that world
saved the zones at shutdown and that the database stopped with the server, and
then builds the client add-on from the pack's source. The add-on job of the
launcher workflow downloads the compiler from Microsoft on a clean Windows
runner and builds `dinput8.dll` with a changed switch, then again with the
downloaded compiler; the stand-in programs play cl.exe and link.exe in the Go
tests.

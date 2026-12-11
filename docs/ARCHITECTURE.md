# How MultiEQ works

## Pieces

| Where | What |
| --- | --- |
| `cmd/multieq` | `MultiEQ.exe`, the window (Win32 through `syscall`, no modules) |
| `cmd/multieqctl` | the same launcher in a console, used by CI and for troubleshooting |
| `cmd/packtool` | writes and checks a server pack's `manifest.json` |
| `internal/launch` | the Launch pipeline |
| `internal/pack` | manifest format |
| `internal/ghrel`, `internal/fetch`, `internal/archive` | release lookup, verified resumable downloads, safe unzip |
| `internal/mariadb` | the private MariaDB instance |
| `internal/eqemu` | server configs, boot order, ports, environment |
| `internal/eqclient`, `internal/spellbook` | game folder preparation and the `eqgame.exe` patch |
| `internal/procs` | hidden server processes in a job object |
| `internal/ui` | the window |
| `packaging/`, `.github/workflows/server-pack.yml` | how server packs are built |

## Server packs

A server pack is a GitHub release of this repository tagged
`server-<yyyymmdd>-<run>-<commit>`, holding a `manifest.json` and one zip per
component:

| Component | File | Unpacked to | Notes |
| --- | --- | --- | --- |
| server | `server-<v>.zip` | `server\` | programs, their DLLs (vcpkg dependencies and the Visual C++ runtime, checked by `packtool deps`), opcode files, `plugin.pl`, config examples |
| maps | `maps-<v>.zip` | `server\maps\` | about 1 GB |
| quests | `quests-<v>.zip` | `server\quests\` | `Release-NMS-Quests` plus `Release-NMS-Plugins` as `quests\plugins` |
| client | `client-<v>.zip` | `runtime\client\`, then the game folder | `dinput8.dll` and `ClientFiles` |
| perl | `perl-5.24.4.1.zip` | `runtime\perl\` | the Perl the server was compiled against |
| mariadb | `mariadb-12.3.3.zip` | `runtime\mariadb\` | |
| database | `release-peq-<date>.zip` | imported, not unpacked | only on first install |
| symbols | `symbols-<v>.zip` | not downloaded | `.pdb` files for crash dumps |

The manifest lists each file's SHA-256 and size. The launcher downloads only
components whose hash differs from what it installed, into `cache\`, and
resumes interrupted downloads. A component is unpacked into `.staging\` and
then swapped in entry by entry; entries a newer version dropped are removed.

Server packs are published with `--latest=false`, so "latest release" always
means the launcher and `releases/latest/download/MultiEQ.exe` stays a fixed
link. Test packs are pre-releases; the launcher ignores them unless
**Use test builds** is on.

## Data folder

`C:\MultiEQ` (or `%LOCALAPPDATA%\MultiEQ\data` if `C:\` is not writable):

```
cache\           downloaded zips
runtime\perl\    runtime\mariadb\    runtime\client\
data\my.ini      data\client.cnf (root password for the tools)    data\mysql\ (databases)
server\          programs, eqemu_config.json, login.json, maps\, quests\, shared\, logs\, lon_data\
backups\         release_peq-<time>-before-<pack>.sql.gz, newest five kept
client-backup\   originals of every game file changed, and ledger.json
logs\            launcher.log, console-*.log of every server program, mariadb*.log
installed.json   what is installed      pack-manifest.json   the installed pack's manifest
```

Settings and the generated passwords are in `%LOCALAPPDATA%\MultiEQ\settings.json`.
If that file is lost, the database password is read back from `data\client.cnf`.

## Launch, step by step

1. **Game folder.** Use the saved one, or search the usual places (drive
   roots, Program Files, Steam, the user's folders) two levels deep and ask.
2. **Pack.** List releases (one unauthenticated REST call), pick the newest
   `server-*` release, download and parse its `manifest.json` (checked against
   GitHub's asset digest). Offline or rate-limited: use the installed pack.
3. **Leftovers.** Programs running from the data folder (a crashed session)
   are ended. Nothing outside the data folder is touched.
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
   Every file is backed up to `client-backup\` before its first change.
6. **Database.** `mariadb-install-db` on first run; then `mariadbd` with our
   `my.ini` (127.0.0.1 only). If the `release_peq` database is missing it is
   imported from the pack. The import strips stray lines at the top of
   `release-peq.sql` (release-2026-12-01 has four bare lines from a broken
   header comment, twice, which stop `mysql < release-peq.sql` with a syntax
   error). An existing database with characters is never dropped. The `eqemu`
   account is created or its password reset.
7. **Configs.** `eqemu_config.json` and `login.json` are rendered from the
   pack's examples, keeping key order and JSON types. The login web API is
   turned off (it listens on every network interface and nothing uses it).
8. **Backup** of `release_peq` when the pack changed since the last boot.
9. **Migrations.** `world.exe database:updates --skip-backup` with
   `FORCE_INTERACTIVE=1` (otherwise world waits 60 s for a y/n nobody can type
   and quits). It runs every launch and does nothing when up to date.
10. **Shared memory.** When the pack changed, migrations ran or the segments
    are missing, `shared\` is cleared and `shared_memory.exe` rebuilds the item
    and spell segments that zones read.
11. **Client data.** `export_client_files.exe` writes `spells_us.txt`,
    `dbstr_us.txt`, `SkillCaps.txt` and `BaseData.txt`, which go into the game
    folder and its `Resources\`. `eqhost.txt` points at `127.0.0.1:5999`. The
    Legends of Norrath card data is copied from the game to `server\lon_data`.
12. **Boot**, in the order of the fork's `start-servers.bat`: loginserver
    (ready when TCP 5998 accepts), world (TCP 9001), ucs, queryserv,
    `eqlaunch peq`. Ports owned by another program are reported by name.
13. **Game.** `eqgame.exe patchme` from the game folder. When the last game
    window closes the server is stopped (unless turned off).

All server programs run hidden with their output in `logs\console-*.log`. The
launcher puts itself in a job object with kill-on-close, so if it crashes
every server program ends with it; the game is started outside the job.

## Testing

`go test ./...` runs everything that does not need Windows, including the
whole pipeline against stand-in programs (`internal/launch/testdata/fakebin`)
and a stand-in `eqgame.exe` that the spell book patch accepts. The patch is
also checked byte for byte against the original JavaScript when Node.js is
installed. The Windows job in CI runs the same tests on Windows, and every
server pack is booted on a Windows runner before it is published.

# Releasing

## Server packs

Every push to `main` that touches the packaging or the code the boot test
runs builds and publishes a **stable** server pack; pushes to `claude/**`
branches publish **test** packs. A pack can also be built by hand with
**Actions → Server pack → Run workflow**:

| Input | Meaning |
| --- | --- |
| Triptych repository | normally `Russianranger/Triptych-Triumvirate` |
| Branch, tag or commit | what to build, e.g. `main` |
| Channel | `test` publishes a pre-release that only launchers with **Include test builds** install; `stable` reaches everyone |
| allow older | publish a stable pack that lacks work the current stable one has: a deliberate rollback |

**Merge into the fork's `main` first.** Launchers install the stable pack that
was published last, whatever commit it holds, and pushes here build the fork's
`main`. A stable pack made any other way, for example from a fix branch, has
to reach `main` too, or the next push here would put players back on the
server without it. The workflow checks this before it builds and again before
it publishes (`packaging/not-older.sh`): a stable pack must contain the commit
of the current stable pack, or the run stops with *Not published*. Merge with
a merge commit; after a squash the commit itself is missing.

The run takes about an hour and a half:

1. *Build the server* compiles the fork with MSVC on `windows-2022` against the
   pinned Strawberry Perl 5.24.4.1 (the runner's own Perl is kept out). Staging
   checks every DLL the programs import and copies in the vcpkg ones and the
   Visual C++ runtime, so the pack runs on a PC without Visual Studio.
2. *Build the client add-on* compiles `dinput8.dll` (Win32, v143).
3. *Package maps and quests* and *Package Perl, MariaDB and the world
   database* run in parallel on Linux. Every download is checked against
   `packaging/versions.env` (MariaDB against the checksum MariaDB publishes).
4. *Boot the pack on Windows* writes `manifest.json`, installs the pack with
   `multieqctl` into an empty folder, loads the database, runs the migrations,
   starts every server program, waits until world reports a zone server ready
   (its console's `zonestatus`) and checks them for two minutes, failing if
   world reports no ready zone server. Then `multieqctl backup-check` backs
   the world up with the real MariaDB, changes it (a marker row, a dropped
   table), restores the backup and checks that every table came back. Then it stops
   the server the way the launcher does and fails unless world saved the zones
   through its console and the database stopped with the server. Its logs are
   kept as the `smoke-logs` artifact.
5. *Publish the release* runs only when the boot passed.

To try a test pack, open **Manage → Updates & builds**, tick **Include test
builds**, then **Check for updates** and **Install update**. The launcher never
goes back to an older pack on its own: after turning test builds off again it
keeps the installed test pack until a newer stable one is published. Test on your own PC rather than the player's: a test server may
update the database in ways an older stable server does not understand.

To change Perl, MariaDB or the world database snapshot, edit
`packaging/versions.env`. A new world database snapshot only affects new
installs: existing ones keep their database and receive migrations.

## Linux packs

The *Linux packs* workflow (`.github/workflows/linux.yml`) builds the launcher
and the packs of both worlds for Linux. A push publishes nothing: the results
are the run's artifacts `MultiEQ-linux`, `pack-triptych` and `pack-takp`. To try
a pack of a run, unpack it into `~/MultiEQ/packs/triptych` or
`~/MultiEQ/packs/takp`; delete that folder afterwards.

- **Triptych** follows the newest stable Windows pack: the same commit of the
  fork, compiled on Debian 12 with GCC, its Perl and LuaJIT. The pack holds the
  server programs, Perl and MariaDB; the rest is named in the manifest as part
  of the Windows release (`packtool manifest -share`), so **do not delete a
  release that a Linux pack names**.
- **TAKP** is built from the commits in `packaging/takp/pins.env`, which are the
  ones TRASC uses on Android. The starter world is put together from the SQL
  files in Servertakp, updated, checked for the bot tables and dumped
  (`packaging/takp/database.sh`). To move to a newer server, change the pins
  together, and give a new database update in `packaging/takp/updates.py` a
  query that tells whether a world already has it.
- Each pack is booted for two minutes on Arch Linux as a normal user, backed up
  and restored. MariaDB's own Linux archive and the DirectX files from Microsoft
  are tested as the launcher uses them.
- The libraries in the packs are Debian 12's. `packaging/linux/bundle.sh` puts
  the licenses of their packages beside them.

The launcher finds published packs by their tag: `linux-triptych-<date>-<run>-<commit>`
and `linux-takp-<date>-<run>-<commit>`, with the pack's zips and `manifest.json`
attached.

### Publishing a test version for Linux

1. Put the new version into the download command in [STEAMOS.md](STEAMOS.md) and
   push.
2. Start the workflow with that version: **Actions → Linux packs → Run
   workflow**. GitHub shows that button for workflows on `main` only; for one on
   another branch, use
   `gh workflow run linux.yml --ref steamos -f publish=0.4.0-test.2`.

It tests the launcher, builds and boots both packs, and only then publishes
three pre-releases (`packaging/linux/publish-test.sh`): the two packs, and
`launcher-v<version>` with the Linux program alone. Test versions of MultiEQ for
Linux are offered them; regular versions and MultiEQ for Windows are not. Do not
push to the branch in the meantime: GitHub lets a workflow tag a commit that
changes a workflow file only while it is the newest one of its branch, and the
tag then goes to the newest one instead.

A regular launcher for Linux takes regular packs only, and there are none yet.
Before the first one, edit the releases of the two packs on GitHub and untick
*Set as a pre-release*. Leave *Set as the latest release* off: MultiEQ for Windows
updates itself from that one.

## Launcher

Push a tag `launcher-v<version>` (for example `launcher-v0.2.0`). The
*Launcher* workflow tests on Linux and Windows, builds `MultiEQ.exe`,
`multieqctl.exe` and, for Linux, `MultiEQ-linux-x86_64.tar.gz` with that
version, and publishes them as the repository's latest release, so
`https://github.com/Russianranger/multieq_x86/releases/latest/download/MultiEQ.exe`
always gets the newest launcher.

A version with something after a dash, such as `launcher-v0.4.0-test.1`, is a
test version: it is published as a pre-release, the latest release stays the
one it was, and only launchers that are test versions themselves are offered
it. Pushing such a tag publishes the programs for both systems;
[the Linux packs workflow](#publishing-a-test-version-for-linux) publishes a
test version for Linux alone.

Launchers already installed find the release by themselves (Play page,
**Update and restart**): the updater takes the file for its system from the
release GitHub marks as the latest and checks it against GitHub's SHA-256 of the
file, or against the `.sha256` file beside it, which the workflow attaches too.
Keep the tag format: the updater reads the version from it, and a downloaded
program must print that same version for `-version`.

### Game Mode

The *Game Mode* workflow (`.github/workflows/gamemode.yml`) plays an evening on
the Steam Deck without one: the launcher in its real window, under gamescope on
Arch Linux, used with a virtual controller, with stand-ins for Steam and
EverQuest (`TestUnderGamescope` in `cmd/multieq`). It prints its pictures at the
end of the log as base64. To move to a newer Electron, change the version, the
checksum (from its `SHASUMS256.txt`) and the size in `internal/shell/shell.go`,
and let this workflow run.

The executables are not code-signed, so SmartScreen (and Smart App Control,
where it is on) warns about them. Signing needs a certificate, for example
Azure Trusted Signing, and a signing step in `launcher.yml`.

## Order for the first release

1. Merge into `main`; the push builds the first stable server pack.
2. Tag `launcher-v0.2.0` on `main`.
3. Send the `MultiEQ.exe` link. Later launcher releases reach installed
   launchers through **Update and restart**.

## Known issues in the inputs

- The fork's `zone/CMakeLists.txt` (since 8dd1cd0c) adds `${LUA_INCLUDE_DIR}`
  to `lua_zone` unconditionally. That variable comes from `FindLua51`, so on a
  machine with only LuaJIT (the vcpkg export) CMake stops at the generate
  step. The workflow retries the configure with `LUA_INCLUDE_DIR` set to the
  LuaJIT headers. A fix in the fork would be to add only
  `${LUA_LIBRARY_INCLUDE}`, or to guard the line with `IF(LUA_INCLUDE_DIR)`.
- `release-peq.sql` (upstream `release-2026-12-01`) has a header comment split
  over several lines, leaving bare lines (`` ` ``, `release_peq`, `` ` ``, `)`)
  before the first statement, twice. `mysql < release-peq.sql` fails on them;
  the launcher drops them while importing.

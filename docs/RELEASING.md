# Releasing

## Server packs

Server packs are built by **Actions → Server pack → Run workflow**:

| Input | Meaning |
| --- | --- |
| Triptych repository | normally `Russianranger/Triptych-Triumvirate` |
| Branch, tag or commit | what to build, e.g. `main` |
| Channel | `test` publishes a pre-release that only launchers with **Include test builds** install; `stable` reaches everyone |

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
   starts every server program and checks them for two minutes. Then it stops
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

## Launcher

Push a tag `launcher-v<version>` (for example `launcher-v0.2.0`). The
*Launcher* workflow tests on Linux and Windows, builds `MultiEQ.exe` and
`multieqctl.exe` with that version, and publishes them as the repository's
latest release, so
`https://github.com/Russianranger/multieq_x86/releases/latest/download/MultiEQ.exe`
always gets the newest launcher.

The executables are not code-signed, so SmartScreen (and Smart App Control,
where it is on) warns about them. Signing needs a certificate, for example
Azure Trusted Signing, and a signing step in `launcher.yml`.

## Order for the first release

1. Run *Server pack* with channel `stable` (packs built before the rules
   catalog existed still work; the gameplay editor then guesses each rule's
   type from its value).
2. Tag `launcher-v0.2.0`.
3. Send the `MultiEQ.exe` link.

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

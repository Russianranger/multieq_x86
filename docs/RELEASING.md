# Releasing

## Server packs

Server packs are built by **Actions → Server pack → Run workflow**:

| Input | Meaning |
| --- | --- |
| Triptych repository | normally `Russianranger/Triptych-Triumvirate` |
| Branch, tag or commit | what to build, e.g. `main` |
| Channel | `test` publishes a pre-release that only launchers with **Use test builds** install; `stable` reaches everyone |

The run takes about an hour and a half:

1. *Build the server* compiles the fork with MSVC on `windows-2022` against the
   pinned Strawberry Perl 5.24.4.1 (the runner's own Perl is kept out).
2. *Build the client add-on* compiles `dinput8.dll` (Win32, v143).
3. *Package maps and quests* and *Package Perl, MariaDB and the world
   database* run in parallel on Linux. Every download is checked against
   `packaging/versions.env` (MariaDB against the checksum MariaDB publishes).
4. *Boot the pack on Windows* writes `manifest.json`, installs the pack with
   `multieqctl` into an empty folder, loads the database, runs the migrations,
   starts every server program and checks them for two minutes. Its logs are
   kept as the `smoke-logs` artifact.
5. *Publish the release* runs only when the boot passed.

To try a test pack, open **More ▾ → Use test builds** and press Launch. The
launcher never goes back to an older pack on its own: after turning test
builds off again it keeps the installed test pack until a newer stable one is
published. Test on your own PC rather than the player's: a test server may
update the database in ways an older stable server does not understand.

To change Perl, MariaDB or the world database snapshot, edit
`packaging/versions.env`. A new world database snapshot only affects new
installs: existing ones keep their database and receive migrations.

## Launcher

Push a tag `launcher-v<version>` (for example `launcher-v0.1.0`). The
*Launcher* workflow tests on Linux and Windows, builds `MultiEQ.exe` and
`multieqctl.exe` with that version, and publishes them as the repository's
latest release, so
`https://github.com/Russianranger/multieq_x86/releases/latest/download/MultiEQ.exe`
always gets the newest launcher.

The executables are not code-signed, so SmartScreen (and Smart App Control,
where it is on) warns about them. Signing needs a certificate, for example
Azure Trusted Signing, and a signing step in `launcher.yml`.

## Order for the first release

1. Run *Server pack* with channel `stable`.
2. Tag `launcher-v0.1.0`.
3. Send the `MultiEQ.exe` link.

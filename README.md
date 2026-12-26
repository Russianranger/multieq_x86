# MultiEQ

Windows launcher for the **Triptych Triumvirate** EverQuest server
([Russianranger/Triptych-Triumvirate](https://github.com/Russianranger/Triptych-Triumvirate)),
built like the [TRASC Android launcher](https://github.com/Russianranger/trasc-server-android):
the same themes and artwork, on a Windows PC. Press **Play** and it downloads
the server, sets up its portable database, starts it, prepares the game folder
and opens EverQuest. The window opens on one page with one button; everything
else (the TRASC Play / Manage / Customize / Settings pages) is under
**Advanced**.

On Windows, only the **Triptych (TRASC Custom)** world is available for now;
Traditional EQEmu and TAKP are listed as coming later.

There is a test version for the **Steam Deck** and other Linux computers, with
the Triptych and the TAKP world, used with the controller in Game Mode:
[docs/STEAMOS.md](docs/STEAMOS.md) says how to get it.

## For the player

You need Windows 10 or 11 (64-bit) and the **Rain of Fear 2** EverQuest client
(the folder with `eqgame.exe`). The first start needs about 6 GB of free disk
space and downloads about 1.5 GB.

1. Download [**MultiEQ.exe**](https://github.com/Russianranger/multieq_x86/releases/latest/download/MultiEQ.exe)
   and put it anywhere, for example on the Desktop.
2. Double-click it. Windows may say the program is from an unknown publisher,
   because it is not code-signed: choose **More info**, then **Run anyway**.
   The launcher opens in its own window (a Microsoft Edge app window).
3. MultiEQ looks for your EverQuest folder and shows the one it found (or
   **Change folder**). Press **Set up and play**. The first time it works for a
   while: the world database takes several minutes to load. Later starts take
   seconds. EverQuest opens once the world has a zone ready.
4. At the EverQuest login screen, choose an account name and password. The
   first login creates the account; use the same ones next time. After that,
   the page says which name to sign in with ("Sign in as oaktrail to find
   Rowan"), and **Find my character** shows every character with its account.

When you leave the game, the server and its database stop. Closing the
launcher window also stops them once nobody is playing; while the game runs,
the server stays up and MultiEQ can be opened again at any time.

Windows Firewall may ask whether the server programs may use the network.
For playing on this PC either answer works.

When something goes wrong, the page says so in plain words with **Try again**
and **Get help**. Get help saves a short report (versions, what failed and the
end of the recent logs) in the world's `exports` folder for whoever helps you.
Passwords and your Windows user name are taken out, and nothing is sent
anywhere.

### Your world is protected

- MultiEQ never deletes a world it cannot open. If the database folder is
  damaged or the world is missing, Play stops and offers **Review backups**
  (the damaged folder is kept aside) or, only when you ask, a new world.
- The first time you leave the game, MultiEQ saves a full backup of the
  world; after that, one a day and one before every server update.
- A restore or an import first reads the whole file and shows how many
  characters it holds, backs up the current world, and puts it back if
  loading fails.
- Stopping, restarting or updating the server while EverQuest is open asks
  first; a stop that had to close zones by force says so.
- Only the world's first account is created by signing in with a new name;
  after that a mistyped name is refused instead of opening an empty account
  (**Advanced → Customize → Players** can allow new names).

### Updates

**Play** installs a newer server by itself; only what changed is downloaded
(usually the server programs, about 20 MB; the 1 GB of zone maps only when
the maps change). Everything is downloaded and checked before anything is
replaced, and the new files go in together or not at all, so a failed or
interrupted update leaves the installed server working. When GitHub does
not answer within 10 seconds, Play plays the installed server. To decide
yourself, turn off **Install server updates when I press Play** under
Advanced → Manage → Updates & builds; the page then offers **Review update**. When a new MultiEQ is published, the Play page offers
**Update and restart**: MultiEQ downloads the new `MultiEQ.exe`, checks it,
puts it in place of the old one and opens again. The same is under
**Manage → Updates & builds**, with **Check for a new MultiEQ**. (The Linux
version does the same with its two programs.)

### The window

The window opens in the **player view**: the world, what it is doing, one
main button (Set up and play, Play Triptych, Return to game, Try again,
Review backups), **Find my character**, **Help** and the world's details
(game folder, server version, last full backup). **Advanced** (top right)
switches to the full launcher; the choice is remembered.

| Advanced area | What is there |
| --- | --- |
| **Play** | the main button and the world's readiness checklist |
| **Controls** (top right) | start, restart and stop the server; start or close the game; Database, Server and Client status |
| **Manage** | Setup (each step on its own, importing your own database), Server (status, network address for other PCs, zone workers), Updates & builds, Backups & files |
| **Customize** | Gameplay rules (every server rule with its description, checked before saving), Players (accounts, characters, game master status), Database (SQL editor, tables), Client add-on (build `dinput8.dll` with your own switches) |
| **Settings** | Client (game folder, restore the original game files), Repairs, Logs (live activity, log files, export for help), Launcher theme (Default, Necromancer, Monk, 1999) |

### The portable database

The world lives in a portable MariaDB inside the MultiEQ folder: nothing is
installed into Windows and nothing runs as a service. It starts when the server
starts and stops when the server stops. The editors under Customize can work
while the server is off: the database then opens for a moment and closes by
itself after two idle minutes (or at once with **Stop database now**).

### The client add-on (dinput8.dll)

GitHub builds Triptych's client add-on with every server, and Play copies it
into the game folder. To change its switches (the `_options.h` settings, such
as the field-of-view commands or the retro races), open **Customize → Client
add-on**, choose the switches and press **Build and install**. The first build
downloads Microsoft's C++ compiler and Windows SDK (about 320 MB to download
and 1.5 GB on disk, once, after you accept Microsoft's license terms) into the
world folder: nothing is installed into Windows and no administrator rights
are needed. A build takes about a minute. MultiEQ keeps the original file, rebuilds your add-on by itself
when the server is updated, and **Use the server's add-on** goes back. It can
also build from your own `Release-NMS-Client` folder, to try changes to the
add-on's code. `multieqctl build-addon` does the same from a console.

### Where things are

Everything is in `C:\MultiEQ` (one folder per world, `worlds\triptych`):
server, database, backups and settings. To keep everything beside the program
instead (a USB drive, say), put an empty file named `MultiEQ.portable` next to
`MultiEQ.exe`; the data then goes into `MultiEQ-data` beside it.

## Building

Go 1.24, no other modules. On any OS:

```sh
go test ./...
GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o MultiEQ.exe ./cmd/multieq
GOOS=windows GOARCH=amd64 go build -o multieqctl.exe ./cmd/multieqctl
```

`multieqctl` is the console version of the launcher, used by CI to boot every
server pack before it is published (`multieqctl -pack-dir dist -no-client -smoke 120s launch`).
`MultiEQ.exe -selftest` checks that the window loads (CI runs it on Windows).

To look at the window without Windows, run
`MULTIEQ_UI_DEMO=/tmp/demo.url go test ./internal/web -run TestUIDemo -timeout 60m`
and open the address it writes; it drives a stand-in server. With
`MULTIEQ_UI_DEMO_AS=deck` it is the Steam Deck's window with both worlds.

On Linux, `go build ./cmd/multieq` makes the launcher itself.

How it works: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).
Publishing server packs and launcher builds: [docs/RELEASING.md](docs/RELEASING.md).

## Credits and licences

- The look, the artwork and the theme palettes come from the TRASC Android
  launcher (same author). The Cinzel and Crimson Pro fonts are under the SIL
  Open Font License (`internal/web/ui/fonts`).
- The 1440-slot spell book patch is a Go port of
  [thezerodivide/SpellbookSizeUpdate](https://github.com/thezerodivide/SpellbookSizeUpdate)
  (MIT, see `internal/spellbook/LICENSE-SpellbookSizeUpdate`).
- Server packs contain the Triptych server (GPL-3.0) and client add-on (MIT),
  [MariaDB](https://mariadb.org) (GPL-2.0) and [Strawberry Perl](https://strawberryperl.com)
  (Artistic/GPL); each release lists where their sources are.
- EverQuest is a trademark of Daybreak Game Company. No game client files are
  stored or distributed here: MultiEQ only changes the copy already on the PC.

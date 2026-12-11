# MultiEQ

One-button Windows launcher for the **Triptych Triumvirate** EverQuest server
([Russianranger/Triptych-Triumvirate](https://github.com/Russianranger/Triptych-Triumvirate)).
Press **Launch** and it downloads the server, sets up its database, starts it,
prepares the game folder and opens EverQuest, all on one Windows PC.

## For the player

You need Windows 10 or 11 (64-bit) and the **Rain of Fear 2** EverQuest client
(the folder with `eqgame.exe`). The first launch needs about 6 GB of free disk
space and downloads about 1.5 GB.

1. Download [**MultiEQ.exe**](https://github.com/Russianranger/multieq_x86/releases/latest/download/MultiEQ.exe)
   and put it anywhere, for example on the Desktop.
2. Double-click it. Windows may say the program is from an unknown publisher,
   because it is not code-signed: choose **More info**, then **Run anyway**.
3. Press **Launch**. The first time, it asks where EverQuest is installed and
   then works for a while (the world database takes several minutes to load).
   Later launches take under a minute.
4. At the EverQuest login screen, type any account name and password. The
   first login creates the account; use the same ones next time.

Closing EverQuest stops the server. Pressing **Launch** while the server is
running opens another EverQuest window.

Windows Firewall may ask whether the server programs may use the network.
For playing on this PC either answer works.

**More ▾** has the other options: use test builds, keep the server running
after the game closes, open the database backups, and **Restore the original
game files**, which undoes every change MultiEQ made to the game folder.

## What Launch does

1. Finds the newest server pack among this repository's releases (one GitHub
   request; when offline it uses what is installed).
2. Downloads what changed, checks each file's SHA-256, and installs it under
   `C:\MultiEQ`.
3. Prepares the game folder: patches `eqgame.exe` for the server's 1440-slot
   spell book, copies the add-on (`dinput8.dll`) and UI files, and points
   `eqhost.txt` at this PC. Every original is backed up first.
4. Starts a private MariaDB (port 3307, this PC only), loads the world database
   the first time, and backs it up before a new server version updates it.
5. Starts the login server, world, chat, query server and zones, then opens
   EverQuest.

Details: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).
Publishing server packs and launcher builds: [docs/RELEASING.md](docs/RELEASING.md).

## Building

Go 1.24, no other modules. On any OS:

```sh
go test ./...
GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o MultiEQ.exe ./cmd/multieq
GOOS=windows GOARCH=amd64 go build -o multieqctl.exe ./cmd/multieqctl
```

`multieqctl` is the console version of the launcher, used by CI to boot every
server pack before it is published (`multieqctl -pack-dir dist -no-client -smoke 120s launch`).

## Credits and licences

- The 1440-slot spell book patch is a Go port of
  [thezerodivide/SpellbookSizeUpdate](https://github.com/thezerodivide/SpellbookSizeUpdate)
  (MIT, see `internal/spellbook/LICENSE-SpellbookSizeUpdate`).
- Server packs contain the Triptych server (GPL-3.0) and client add-on (MIT),
  [MariaDB](https://mariadb.org) (GPL-2.0) and [Strawberry Perl](https://strawberryperl.com)
  (Artistic/GPL); each release lists where their sources are.
- EverQuest is a trademark of Daybreak Game Company. No game client files are
  stored or distributed here: MultiEQ only changes the copy already on the PC.

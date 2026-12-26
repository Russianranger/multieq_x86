# MultiEQ on a Steam Deck

MultiEQ runs on SteamOS (and other 64-bit Linux with Steam) with both worlds:

| World | Server | EverQuest client you need |
| --- | --- | --- |
| **Triptych** | Triptych Triumvirate (TRASC Custom) | Rain of Fear 2, built May 10, 2013 |
| **TAKP** | The Al'Kabor Project, Planes of Power era | the TAKP client, v2.1 or 2.2 |

The servers and the database are native Linux programs. Only the game itself
is a Windows program; it runs through the Proton that Steam installs. Nothing
is installed into SteamOS and nothing needs an administrator password, so
system updates do not remove anything. After the first setup it all works
without a network.

This is new and has not been released. [What has been tested](#what-has-been-tested)
says how far it got.

## Setting it up

Until there is a release, the files come from a build on GitHub. In Desktop
Mode, signed in to GitHub:

1. Open the newest finished **Linux packs** run under
   [Actions](https://github.com/Russianranger/multieq_x86/actions/workflows/linux.yml)
   (choose the branch `steamos`) and download `MultiEQ-linux`, and `pack-triptych`, `pack-takp` or both.
2. In a terminal (Konsole):

   ```sh
   cd ~/Downloads
   bsdtar -xf MultiEQ-linux.zip && tar -xzf MultiEQ-linux-x86_64.tar.gz -C ~
   # one of these for each world you downloaded
   mkdir -p ~/MultiEQ/packs/triptych && bsdtar -xf pack-triptych.zip -C ~/MultiEQ/packs/triptych
   mkdir -p ~/MultiEQ/packs/takp && bsdtar -xf pack-takp.zip -C ~/MultiEQ/packs/takp
   ~/MultiEQ/multieq
   ```

   `bsdtar` is there on every SteamOS, because its package manager uses it.

3. The window opens: a page in your browser, without the browser's bars in
   Chrome, Edge and other Chromium-based ones. (If the Deck has no browser yet,
   install one from Discover first.) The button at the top right with the
   world's name changes the world.
4. Choose the game folder (below) and press **Set up and play**. TAKP first
   asks for the account name and password you want to sign in with. The first
   start of Triptych downloads about 1 GB of maps and takes a few minutes;
   later starts take seconds.
5. Press **Add to Steam**. From then on the world is in your library as
   **EverQuest: Triptych** or **EverQuest: TAKP**, also in Game Mode.

Steam needs a Proton version. If MultiEQ says there is none: in Steam's
Library, turn on **Tools** in the filter, search for Proton and install the
newest numbered one.

## Choosing the game folder

Copy the whole client folder to the Deck first, into your home folder (such as
`~/Games/TAKP`) or onto the SD card.

- MultiEQ looks in the usual places by itself: your home folder, `Games`,
  Desktop, Downloads and Documents, SD cards and USB drives, Steam's
  libraries, and the Windows drives of Proton, Lutris, Heroic and Bottles.
- **Change folder** lists every EverQuest it found and says which version each
  one is. The ones the world cannot use are shown too, with the reason, so a
  Titanium folder does not look like a missing one.
- **Browse…** opens a folder browser that marks EverQuest folders the same
  way. Its **System dialog…** button opens the desktop's own dialog, which
  also reaches hidden folders.
- Started from Steam with nothing chosen yet, MultiEQ asks with the system's
  dialogs instead, and asks again when a folder does not fit.
- From a terminal: `~/MultiEQ/multieqctl -world takp clients` lists what it
  finds, and `-client <folder>` chooses one.

Each world remembers its own folder. Every file MultiEQ changes there is kept
first, and **Settings → Client → Restore original files** puts them back.

## Playing from Steam and Game Mode

Start the entry in your library. A small window shows what happens until the
game opens; when you leave the game, it stays until the world is saved.

- Leave the entry's compatibility setting off. MultiEQ is a Linux program and
  starts Proton for the game itself. **Settings → Client** in MultiEQ's window
  has the Proton version.
- **Exit game is safe.** Steam ends everything it started at once, and a
  server would lose the last minutes that way. So the server and the database
  do not run below Steam: they are a service of your user account, which
  notices that the game is gone, has every zone save and then stops. The same
  happens when Steam closes, the game crashes or the Deck is turned off. Still,
  camp out first when you can, as in any EverQuest. You can start either world
  again right away; it waits until the last one is saved.
- Before a long break with the Deck asleep, camp out too: the world may take
  you for disconnected afterwards.

### 60 frames a second

- Set the frame limit to 60 in the ••• menu under Performance. (The OLED
  model's screen starts at 90 Hz; the limit sets the matching refresh rate.)
- The first time a folder is prepared on a Deck, the game is set to the
  screen's 1280 × 800. TAKP also gets its own limiter at 60. Your later changes
  in the game are kept.
- The server needs memory too: Triptych about 4.4 GB with its 15 zone workers,
  TAKP about 0.6 GB. If the Deck runs short, lower **Zone workers** under
  Manage → Server; 6 should do for one player.

### Controls

There is no controller layout to install yet. The one of the TRASC Android
launcher, to copy into Steam Input:

| Button | Key | Button | Key |
| --- | --- | --- | --- |
| A | F | Right stick | mouse |
| X, Y, B | 1, 2, 3 | Left stick | W, A, S, D |
| R1 | left click | D-pad up, right, down, left | 4, 5, 6, 7 |
| L1 | right click | View | Esc |
| R2 | Tab | Menu | I |
| L2 | next layer | L3, R3 | Home, C |

Steam + X opens the keyboard, for the login screen and for chat.

## Your worlds

Everything is in `~/MultiEQ`: `worlds/triptych` and `worlds/takp` hold each
world's server, database, backups and settings. The database is a normal
portable MariaDB in there. **Manage → Backups & files** makes, reads and
restores backups, and **Manage → Setup → Bring your own database** loads one
from elsewhere, for example a database backup of the TRASC app's TAKP World,
which is built from the same server. Accounts from another device need a new
password after that (**Customize → Players → Set new password**), because each
install stores passwords with a key of its own; the characters stay.

The files under `~/MultiEQ/packs` are always used instead of a published server.
Delete that folder once there are releases, or updates will not arrive.

The game folder can be on the SD card. Keep `~/MultiEQ` on the internal drive,
which is faster and cannot be pulled out.

SteamOS updates replace the system and leave your home folder alone, so the
worlds stay. A factory reset or a new system image erases the home folder too:
copy `~/MultiEQ/worlds/*/backups` to another device first.

To remove MultiEQ, use **Restore original files** first, then delete
`~/MultiEQ`, `~/.config/MultiEQ` and `~/.local/share/applications/multieq*.desktop`.

## When something goes wrong

- **The game closes right after it opens.** What Proton said is in `game.log`
  (Settings → Logs). Try another Proton version under Settings → Client.
- **Characters do not move or do not show.** The game needs Microsoft's DirectX
  9 helper files; MultiEQ downloads them once from Microsoft and puts them
  beside `eqgame.exe`. If the Deck was offline at that moment, connect it and
  press Play again.
- **Anything else.** **Get help** saves a report without passwords or your
  user name.

## What has been tested

Tested by building and running it, on Linux without a graphics card:

- both servers built for Linux, booted with the real worlds and MariaDB, zones
  loaded with their quests, stopped in order, backed up and restored;
- the whole session as Steam runs it, with a real user `systemd`: first start,
  account, game opened as Steam's child, then everything Steam started killed
  at once, and separately the user session shut down. The world was saved each
  time;
- starting, closing and killing a small Windows program in place of each game
  through a real Proton (GE-Proton10-10): it loads the world's own add-on files
  from the game folder, reads `eqhost.txt` and reaches the world;
- leaving a world with "Exit game" and starting it, or the other one, at once;
- setting up TAKP and playing both worlds with all system folders read-only, as
  SteamOS has them;
- the folder search, the window and the dialogs, with stand-ins for the game
  clients.

Not tested yet, because it needs a Deck and the game:

- the game's picture, sound and frame rate, and which Proton suits each client
  best;
- signing in and playing;
- Game Mode itself, **Add to Steam** and sleep.

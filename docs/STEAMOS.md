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
without a network. In Game Mode the whole launcher is used
[with the controller](#in-game-mode-with-the-controller).

This is a test version. [What has been tested](#what-has-been-tested) says how
far it got.

## Setting it up

In Desktop Mode (Steam button, Power, Switch to Desktop):

1. Open Konsole, paste this (Ctrl + Shift + V) and press Enter:

   ```sh
   curl -fL https://github.com/Russianranger/multieq_x86/releases/download/launcher-v0.4.0-test.1/MultiEQ-linux-x86_64.tar.gz | tar -xz -C ~
   ~/MultiEQ/multieq
   ```

   This puts MultiEQ into the folder `MultiEQ` in your home folder and starts
   it. Later, start it from Steam (step 4) or with `~/MultiEQ/multieq`.
2. The window opens: a page in your browser, without the browser's bars in
   Chrome, Edge and other Chromium-based ones. (If the Deck has no browser yet,
   install one from Discover first.) The button at the top right with the
   world's name changes the world.
3. Choose the game folder (below) and press **Set up and play**. TAKP first
   asks for the account name and password you want to sign in with. The first
   start of a world downloads its server (Triptych 1.1 GB, TAKP 0.4 GB) and
   takes a few minutes; later starts take seconds.
4. Press **Add MultiEQ to Steam**. From then on MultiEQ is in your library
   under Non-Steam, and works in Game Mode. This downloads its window for Game
   Mode once (about 120 MB). Under **Settings → Client**, each world can get an
   entry of its own as well (**EverQuest: Triptych**, **EverQuest: TAKP**), which
   starts the world and the game at once.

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
- A world's own entry in Steam asks for a missing folder or account in
  MultiEQ's window in Game Mode, and with the system's dialogs on the desktop.
- From a terminal: `~/MultiEQ/multieqctl -world takp clients` lists what it
  finds, and `-client <folder>` chooses one.

Each world remembers its own folder. Every file MultiEQ changes there is kept
first, and **Settings → Client → Restore original files** puts them back.

## In Game Mode, with the controller

Start **MultiEQ** in your library. It fills the screen, and a bright frame
shows which control is chosen. The bar at the bottom says what the buttons do
at that moment.

| Button | What it does |
| --- | --- |
| D-pad or left stick | go to the next control |
| A | choose it |
| B | go back; on the first page, close MultiEQ |
| Right stick | scroll |
| X | help |
| Y | the Advanced view, and back |
| L1, R1 and L2, R2 | the pages and the areas of the Advanced view |
| Menu (☰) | stop or restart the world, change the world, close MultiEQ |
| View (⧉) | change the world |

- **Playing.** Press A on **Play**. The game takes the screen when it is ready,
  and MultiEQ is there again after it. When you close MultiEQ, it saves the
  world first.
- **Typing.** A on a text field opens Steam's keyboard. If it does not, press
  STEAM + X. Enter goes on to the next field; B ends typing.
- **Choosing a folder.** A opens a folder, X goes up, Y takes the one that is
  shown.
- **The touchscreen, the trackpads and a mouse** work as well.
- **Controller layouts.** Steam gives an entry one layout, for MultiEQ and the
  game together. With Steam's gamepad layout MultiEQ reads the controller
  itself, as in the table. EverQuest needs keys and a mouse. MultiEQ knows the
  keys of the layout [below](#controls): there the D-pad, the left stick, A, B,
  X, Y and Menu do the same as in the table, View goes back, and the right stick
  moves a pointer that R1 clicks with. The arrow keys, Enter and Esc work, too,
  for a layout of your own.
- **A television** is fine: the page grows with the screen.
- To see it on the desktop first, run `~/MultiEQ/multieq gamemode` there.

The window is a small browser without anything around it (Electron, from its
makers' releases on GitHub). It is in `~/MultiEQ/window`, takes 275 MB there, and
talks to nobody but MultiEQ.

## Playing from Steam

- A world's own entry shows a small window with what happens until the game
  opens; when you leave the game, it stays until the world is saved.
- Leave the compatibility setting of the entries off. MultiEQ is a Linux
  program and starts Proton for the game itself. **Settings → Client** in
  MultiEQ's window has the Proton version.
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

## Updates

MultiEQ looks for a new version of itself when it starts and offers **Update and
restart**, in Game Mode too: it downloads the new version from GitHub, checks it,
saves and stops a world that runs, puts both programs (`multieq` and
`multieqctl`) in place of the old ones and carries on in the same window. If
something fails, the old ones stay. **Play** installs newer servers as it does on
Windows. A test version of MultiEQ (such as 0.4.0-test.1) is offered newer test
versions, of the servers too; others are offered regular releases only.

MultiEQ can do this wherever it may write to its own folder, which is anywhere in
your home folder.

## Your worlds

Everything is in `~/MultiEQ`: `worlds/triptych` and `worlds/takp` hold each
world's server, database, backups and settings. The database is a normal
portable MariaDB in there. **Manage → Backups & files** makes, reads and
restores backups, and **Manage → Setup → Bring your own database** loads one
from elsewhere, for example a database backup of the TRASC app's TAKP World,
which is built from the same server. Accounts from another device need a new
password after that (**Customize → Players → Set new password**), because each
install stores passwords with a key of its own; the characters stay.

If you tried MultiEQ before its first release, delete `~/MultiEQ/packs`: a
server in that folder is always used instead of the published one, so updates
would not arrive.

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
- **MultiEQ does not open in Game Mode.** It says so in a dialog; the reason
  may be in `~/MultiEQ/window/window.log`. In Desktop Mode it opens in a browser,
  and the worlds' own entries work without this window.
- **The controller does nothing in MultiEQ.** Use the touchscreen to look at
  Advanced → Settings → Logs: near the start it says which controller MultiEQ
  uses, or why it cannot read one.
- **Characters do not move or do not show.** The game needs Microsoft's DirectX
  9 helper files; MultiEQ downloads them once from Microsoft and puts them
  beside `eqgame.exe`. If the Deck was offline at that moment, connect it and
  press Play again.
- **GitHub's hourly limit was reached.** GitHub answers a limited number of
  update checks an hour from one internet connection. Wait a while, then press
  **Try again**. A world that is set up starts without it.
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
  clients;
- MultiEQ in Game Mode, on Arch Linux under gamescope, the program that shows
  the windows there, with a virtual controller like the one Steam makes:
  changing the world, making an account, starting the game, buttons that are
  meant for the game, MultiEQ again after it, and closing. Steam and the game
  were stand-ins. Every control of every page can be reached with the D-pad;
- MultiEQ updating itself from a stand-in release while a world runs, on the
  desktop and in Game Mode;
- the published test version 0.4.0-test.1: downloaded into an empty home folder
  with the command above, both worlds set up from the published servers, started
  and closed on the desktop, then TAKP from the Game Mode window.

Not tested yet, because it needs a Deck and the game:

- the game's picture, sound and frame rate, and which Proton suits each client
  best;
- signing in and playing;
- Game Mode on a Deck itself: MultiEQ's window on its graphics chip, its own
  controls through Steam, Steam's keyboard, **Add to Steam** and sleep.

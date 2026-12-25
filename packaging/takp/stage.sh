#!/usr/bin/env bash
# The TAKP pack's own parts, for Linux:
#   server-<version>.zip  the programs with their libraries, opcode files,
#                         config examples, rule catalog and database updates
#   quests-<version>.zip  quests/
#   maps-<version>.zip    maps/
#   client-<version>.zip  the three DLLs of the TAKP client
#
# Usage: stage.sh <folder> <output folder> <version> <packtool>
# The folder holds the checkouts of pins.env as server/, quests/, maps/ and
# trasc/, and the build of the server as build/.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=pins.env
source "$here/pins.env"
in=$(cd "${1:?folder}" && pwd)
out=$(mkdir -p "${2:?output folder}" && cd "$2" && pwd)
version=${3:?version}
packtool=${4:?packtool}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pack() { rm -f "$2" && (cd "$1" && zip -qr -X "${@:3}" "$2" .) && ls -l "$2"; }

s="$work/server"
mkdir -p "$s"
for p in world zone loginserver ucs queryserv eqlaunch shared_memory export_client_files import_client_files; do
	install -m755 "$in/build/bin/$p" "$s/$p"
	strip --strip-unneeded "$s/$p"
done
"$here/../linux/bundle.sh" "$s" lib
for f in utils/patches/patch_Mac.conf utils/patches/opcodes.conf utils/patches/chat_opcodes.conf \
	loginserver/login_util/login_opcodes_oldver.conf; do
	install -m644 "$in/server/$f" "$s/$(basename "$f")"
done
install -m644 "$here/eqemu_config.json.example" "$here/login.json.example" "$s/"
install -m644 "$in/server/LICENSE.md" "$s/LICENSE-EQMacEmu.md"
install -m644 "$in/server/GPL.txt" "$s/"
"$packtool" rules -header "$in/server/common/ruletypes.h" -out "$s/rule-catalog.json" -source "TAKP server $version" -min 200
python3 "$here/updates.py" stage "$in/server" "$s/updates"
pack "$s" "$out/server-$version.zip"

mkdir -p "$work/q/quests"
cp -r "$in/quests/." "$work/q/quests/"
find "$work/q/quests" -name '.git*' -prune -exec rm -rf {} +
for d in global lua_modules; do
	[ -d "$work/q/quests/$d" ] || { echo "::error::the quests have no $d folder" >&2; exit 1; }
done
pack "$work/q" "$out/quests-$version.zip"

mkdir -p "$work/m/maps"
find "$in/maps/" -maxdepth 1 -type f \( -name '*.map' -o -name '*.wtr' -o -name '*.path' -o -name '*.nav' \) -exec cp {} "$work/m/maps/" \;
n=$(find "$work/m/maps" -name '*.map' | wc -l)
if [ "$n" -lt 150 ]; then
	echo "::error::only $n zone maps found in $in/maps" >&2
	exit 1
fi
pack "$work/m" "$out/maps-$version.zip" -1

c="$work/client"
mkdir -p "$c"
from="$in/trasc/backend/takp-client"
check() { echo "$2  $from/$1" | sha256sum -c -; install -m644 "$from/$1" "$c/$1"; }
check d3d8.dll "$D3D8_SHA256"
check eqgame.dll "$EQGAME_SHA256"
check eqw.dll "$EQW_SHA256"
install -m644 "$from/d3d8to9-LICENSE.txt" "$from/eqw-LICENSE.txt" "$c/"
pack "$c" "$out/client-$version.zip"

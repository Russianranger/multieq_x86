#!/usr/bin/env bash
# Zone maps and quests from a Triptych checkout.
#   maps-<version>.zip    maps/ (base, nav, water, ...; the map tools are left out)
#   quests-<version>.zip  quests/ = Release-NMS-Quests, with Release-NMS-Plugins
#                         as quests/plugins (where eqemu_config.json looks)
# Usage: content.sh <triptych checkout> <output folder> <version>
set -euo pipefail
src=$(cd "${1:?triptych checkout}" && pwd)
out=$(mkdir -p "${2:?output folder}" && cd "$2" && pwd)
version=${3:?version}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

test -d "$src/Release-NMS-Server/maps/base"
test -d "$src/Release-NMS-Quests"
test -d "$src/Release-NMS-Plugins"

# Maps hardly compress, so use the fastest level.
rm -f "$out/maps-$version.zip"
(cd "$src/Release-NMS-Server" && zip -qr -1 -X "$out/maps-$version.zip" maps \
	-x 'maps/tools/*' -x 'maps/.git*' -x 'maps/*/.git*')

mkdir -p "$work/quests"
cp -r "$src/Release-NMS-Quests/." "$work/quests/"
if [ -e "$work/quests/plugins" ]; then
	echo "::error::Release-NMS-Quests already has a plugins folder; refusing to merge" >&2
	exit 1
fi
mkdir "$work/quests/plugins"
cp -r "$src/Release-NMS-Plugins/." "$work/quests/plugins/"
find "$work/quests" -name '.git*' -prune -exec rm -rf {} +
test -d "$work/quests/lua_modules"
rm -f "$out/quests-$version.zip"
(cd "$work" && zip -qr -X "$out/quests-$version.zip" quests)
ls -l "$out/maps-$version.zip" "$out/quests-$version.zip"

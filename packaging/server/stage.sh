#!/usr/bin/env bash
# The Linux counterpart of stage.ps1: collects the built Triptych server into
# server-<version>.zip, with the libraries it needs, the opcode files, the
# defaults the server reads from its own folder, the gameplay rule catalog and
# the two config examples the launcher fills in.
#
# Usage: stage.sh <triptych checkout> <cmake build folder> <output folder> <version> <packtool>
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
srv=$(cd "${1:?triptych checkout}/Release-NMS-Server" && pwd)
build=$(cd "${2:?cmake build folder}" && pwd)
out=$(mkdir -p "${3:?output folder}" && cd "$3" && pwd)
version=${4:?version}
packtool=${5:?packtool}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

for p in world zone loginserver ucs queryserv eqlaunch shared_memory export_client_files import_client_files; do
	install -m755 "$build/bin/$p" "$work/$p"
	strip --strip-unneeded "$work/$p"
done
"$here/../linux/bundle.sh" "$work" lib

# Opcode files for every client the server speaks to, and the login server's.
install -m644 "$srv"/utils/patches/*.conf "$srv"/loginserver/login_util/*.conf "$work/"
for f in plugin.pl mime.types log.ini; do
	install -m644 "$srv/utils/defaults/$f" "$work/$f"
done
"$packtool" rules -header "$srv/common/ruletypes.h" -out "$work/rule-catalog.json" -source "Triptych server $version"
install -m644 "$srv/eqemu_config.json.example" "$srv/login.json.example" "$work/"
install -m644 "$srv/LICENSE" "$work/LICENSE-EQEmu.txt"

zip="$out/server-$version.zip"
rm -f "$zip"
(cd "$work" && zip -qr -X "$zip" .)
ls -l "$zip"

#!/usr/bin/env bash
# MariaDB for Windows x64, checked against the checksum MariaDB publishes and
# trimmed of headers, static libraries and test files. The zip's top folder is
# removed so bin/, lib/ and share/ sit at the root.
# Usage: mariadb.sh <output folder>      (reads packaging/versions.env)
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=../versions.env
source "$here/versions.env"
out=$(mkdir -p "${1:?output folder}" && cd "$1" && pwd)
v=$MARIADB_VERSION
file="mariadb-$v-winx64.zip"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

base="https://archive.mariadb.org/mariadb-$v/winx64-packages"
curl -fsSL --retry 3 --retry-delay 5 -o "$work/$file" "$base/$file"

want=""
if curl -fsSL --retry 3 -o "$work/sums" "$base/sha256sums.txt"; then
	want=$(awk -v f="$file" '{ n=$2; sub(/^\*/, "", n); if (n == f) { print $1; exit } }' "$work/sums")
fi
if [ -z "$want" ]; then
	# Fall back to the downloads REST API, which lists every file with its checksums.
	want=$(curl -fsSL --retry 3 "https://downloads.mariadb.org/rest-api/mariadb/$v/" | python3 -c '
import json, sys
name = sys.argv[1]
def walk(o):
    if isinstance(o, dict):
        if o.get("file_name") == name:
            cs = o.get("checksum") or {}
            print(cs.get("sha256sum", ""))
            sys.exit(0)
        for v in o.values(): walk(v)
    elif isinstance(o, list):
        for v in o: walk(v)
walk(json.load(sys.stdin))
' "$file")
fi
if [ -z "$want" ]; then
	echo "::error::no published SHA-256 found for $file" >&2
	exit 1
fi
echo "$want  $work/$file" | sha256sum -c -

mkdir "$work/x"
unzip -q "$work/$file" -d "$work/x"
src=$(find "$work/x" -mindepth 1 -maxdepth 1 -type d | head -1)
test -f "$src/bin/mariadbd.exe"
test -f "$src/bin/mariadb-install-db.exe"
test -f "$src/bin/mariadb.exe"
rm -rf "$src/include" "$src/mysql-test" "$src/sql-bench" "$src/data"
find "$src" -name '*.pdb' -delete
find "$src/lib" -maxdepth 1 -name '*.lib' -delete
rm -f "$out/mariadb-$v.zip"
(cd "$src" && zip -qr -X "$out/mariadb-$v.zip" .)
ls -l "$out/mariadb-$v.zip"

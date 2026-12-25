#!/usr/bin/env bash
# MariaDB for Linux x64, the same version as the Windows pack has: MariaDB's own
# archive, checked against the checksum MariaDB publishes and trimmed of
# headers, test files and what a private server does not use.
# Usage: mariadb.sh <output folder>      (reads packaging/versions.env)
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=../versions.env
source "$here/versions.env"
out=$(mkdir -p "${1:?output folder}" && cd "$1" && pwd)
v=$MARIADB_VERSION
name="mariadb-$v-linux-systemd-x86_64"
base="https://archive.mariadb.org/mariadb-$v/bintar-linux-systemd-x86_64"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

curl -fsSL --retry 3 --retry-delay 5 -o "$work/$name.tar.gz" "$base/$name.tar.gz"
curl -fsSL --retry 3 -o "$work/sums" "$base/sha256sums.txt"
want=$(awk -v f="$name.tar.gz" '{ n=$2; sub(/^\*/, "", n); if (n == f) { print $1; exit } }' "$work/sums")
if [ -z "$want" ]; then
	echo "::error::no published SHA-256 found for $name.tar.gz" >&2
	exit 1
fi
echo "$want  $work/$name.tar.gz" | sha256sum -c -
tar -xzf "$work/$name.tar.gz" -C "$work"
"$here/linux/mariadb-pack.sh" "$work/$name" "$out/mariadb-$v.zip"

#!/usr/bin/env bash
# Trim a MariaDB folder (bin/, scripts/, share/, lib/) to what the launcher
# uses, bundle its libraries and zip it.
# Usage: mariadb-pack.sh <mariadb folder> <output zip>
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
src=$(cd "${1:?mariadb folder}" && pwd)
zip=$(mkdir -p "$(dirname "${2:?output zip}")" && cd "$(dirname "$2")" && pwd)/$(basename "$2")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/m/bin" "$work/m/scripts" "$work/m/lib"

for p in mariadbd mariadb mariadb-admin mariadb-dump mariadb-upgrade mariadb-check my_print_defaults; do
	install -m755 "$(readlink -f "$src/bin/$p")" "$work/m/bin/$p"
	strip --strip-unneeded "$work/m/bin/$p"
done
install -m755 "$(readlink -f "$src/scripts/mariadb-install-db")" "$work/m/scripts/mariadb-install-db"
# Debian's setup tool looks for the server in sbin/.
if grep -q 'sbin/' "$src/scripts/mariadb-install-db" && [ -e "$src/sbin/mariadbd" ]; then
	mkdir "$work/m/sbin" && install -m755 "$src/sbin/mariadbd" "$work/m/sbin/mariadbd" && strip --strip-unneeded "$work/m/sbin/mariadbd"
fi
# Messages in English, the character sets and the scripts for the system
# tables. The zip may not hold links.
cp -rL "$src/share" "$work/m/share"
find "$work/m/share" -type d \( -name mini-benchmark -o -name man -o -name doc -o -name applications -o -name icons -o -name groonga\* -o -name pkgconfig -o -name aclocal \) -prune -exec rm -rf {} +
find "$work/m/share" -name errmsg.sys ! -path '*/english/*' -delete
find "$work/m/share" -type d -empty -delete
cp "$src"/COPYING "$src"/README.md "$work/m/" 2>/dev/null || true
"$here/bundle.sh" "$work/m" lib/bundled

# It has to work as the launcher uses it: a new database, from another place.
if [ "$(id -u)" != 0 ]; then
	mv "$work/m" "$work/elsewhere"
	(cd / && env -i PATH=/usr/bin:/bin HOME="$work" "$work/elsewhere/scripts/mariadb-install-db" --no-defaults --basedir="$work/elsewhere" \
		--datadir="$work/data" --auth-root-authentication-method=normal --skip-test-db --skip-name-resolve --force > "$work/log" 2>&1) || { cat "$work/log"; exit 1; }
	test -d "$work/data/mysql"
	mv "$work/elsewhere" "$work/m"
fi
rm -f "$zip"
(cd "$work/m" && zip -qr -X "$zip" .)
ls -l "$zip"

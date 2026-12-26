#!/usr/bin/env bash
# The licenses of the Debian packages that files of a pack come from: each
# package's copyright file, and the common licenses these refer to.
#
# Usage: licenses.sh <folder> <package>...
set -euo pipefail
out=${1:?folder}
shift
mkdir -p "$out"
for p; do
	install -m644 "/usr/share/doc/$p/copyright" "$out/$p.txt"
done
{ grep -rhoE '/usr/share/common-licenses/[A-Za-z0-9.+-]*[A-Za-z0-9]' "$out" || true; } | sort -u | while read -r f; do
	if [ -f "$f" ]; then install -m644 "$f" "$out/$(basename "$f").txt"; fi
done

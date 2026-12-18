#!/usr/bin/env bash
# Strawberry Perl for the server's quest scripts, trimmed to what runs them:
# perl/ (interpreter, perl524.dll and modules) and the DLLs in c/bin that some
# modules load. The compiler toolchain in c/ is left out.
# Usage: perl.sh <output folder>      (reads packaging/versions.env)
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=../versions.env
source "$here/versions.env"
out=$(mkdir -p "${1:?output folder}" && cd "$1" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# PERL_CACHE, when set, is a folder that keeps the checked download (CI keeps
# it in the Actions cache, since strawberryperl.com is not always reachable).
cache=${PERL_CACHE:-}
fetch() {
	if [ -n "$cache" ] && [ -f "$cache/perl.zip" ]; then
		cp "$cache/perl.zip" "$work/perl.zip"
		return 0
	fi
	for url in "$PERL_URL" "${PERL_URL/https:/http:}"; do
		if curl -fsSL --retry 3 --retry-delay 5 -o "$work/perl.zip" "$url"; then
			return 0
		fi
	done
	return 1
}
fetch
echo "$PERL_SHA256  $work/perl.zip" | sha256sum -c -
if [ -n "$cache" ] && [ ! -f "$cache/perl.zip" ]; then
	mkdir -p "$cache" && cp "$work/perl.zip" "$cache/perl.zip"
fi

mkdir "$work/x" "$work/stage"
unzip -q "$work/perl.zip" -d "$work/x"
test -f "$work/x/perl/bin/perl524.dll"
cp -r "$work/x/perl" "$work/stage/perl"
mkdir -p "$work/stage/c/bin"
cp "$work/x/c/bin/"*.dll "$work/stage/c/bin/"
if [ -d "$work/x/licenses" ]; then cp -r "$work/x/licenses" "$work/stage/licenses"; fi
rm -f "$out/perl-$PERL_VERSION.zip"
(cd "$work/stage" && zip -qr -X "$out/perl-$PERL_VERSION.zip" .)
ls -l "$out/perl-$PERL_VERSION.zip"

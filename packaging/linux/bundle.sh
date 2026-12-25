#!/usr/bin/env bash
# Make the programs in a folder run on any Linux with glibc at least as new as
# the one they were built on: SteamOS lets nobody install libraries. Copies the
# shared libraries they need (all but glibc's own) into <folder>/<lib folder>
# and has the programs look there.
#
# Usage: bundle.sh <folder> [lib folder, default lib] [extra file or folder to scan]...
set -euo pipefail
dir=$(cd "${1:?folder}" && pwd)
libs=${2:-lib}
shift $(($# > 1 ? 2 : 1))
mkdir -p "$dir/$libs"

# glibc comes with the system, and its parts must match each other.
system='^(linux-vdso|ld-linux.*|libc|libm|libdl|libpthread|librt|libresolv|libutil|libnsl|libnss_.*|libanl|libBrokenLocale|libthread_db)\.so'

elf() { # the ELF files among the arguments (files or folders)
	find "$@" -type f -exec sh -c 'for f; do
		if [ "$(head -c 4 "$f" | od -An -c | tr -d " ")" = "177ELF" ]; then printf "%s\n" "$f"; fi; done' sh {} +
}

for round in 1 2 3 4 5 6; do
	copied=0
	while read -r f; do
		while read -r name path; do
			[[ $name =~ $system ]] && continue
			if [ "$path" = "not" ]; then
				echo "::error::$f needs $name, which is not installed here" >&2
				exit 1
			fi
			case $path in "$dir"/*) continue ;; esac
			[ -e "$dir/$libs/$name" ] && continue
			cp -L "$path" "$dir/$libs/$name"
			chmod 755 "$dir/$libs/$name"
			copied=1
		done < <(env -u LD_PRELOAD LD_LIBRARY_PATH="$dir/$libs" ldd "$f" 2>/dev/null | awk '$2 == "=>" { print $1, $3 }')
	done < <(elf "$dir" "$@")
	[ $copied = 0 ] && break
done

while read -r f; do
	# DT_RPATH, not RUNPATH: Steam sets LD_LIBRARY_PATH for what it starts, and
	# only RPATH comes before that.
	rel=$(realpath --relative-to="$(dirname "$f")" "$dir/$libs")
	patchelf --force-rpath --set-rpath "\$ORIGIN/$rel" "$f"
done < <(elf "$dir")

# Nothing may be left that this folder does not have.
bad=0
while read -r f; do
	if env -i PATH="$PATH" ldd "$f" 2>/dev/null | awk '$2 == "=>" { print $1, $3 }' | grep -vE "$system" | grep -v " $dir/"; then
		echo "::error::$f uses a library outside $dir" >&2
		bad=1
	fi
done < <(elf "$dir")
exit $bad

#!/usr/bin/env bash
# Publishes the launcher for Linux and the server packs of both worlds as test
# releases (pre-releases). linux.yml runs it once both packs have booted.
#
# Launchers for Linux that are test versions find them by their tags. MultiEQ
# for Windows and regular versions do not look at them, and the repository's
# latest release stays the one it was.
#
# Usage: publish-test.sh <launcher version> <folder with the launcher's archive>
#                        <folder with the Triptych pack> <folder with the TAKP pack>
# GITHUB_REPOSITORY, GITHUB_SHA and GITHUB_REF_NAME say where; GH_TOKEN allows it.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=../takp/pins.env
source "$here/../takp/pins.env"
version=${1:?launcher version}
launcher=${2:?folder with the launcher}
triptych=${3:?folder with the Triptych pack}
takp=${4:?folder with the TAKP pack}
hub=https://github.com
home=$hub/$GITHUB_REPOSITORY
archive=MultiEQ-linux-x86_64.tar.gz
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail() { echo "::error::$*" >&2; exit 1; }

release() { # tag, title, files...; the notes are in $work/notes.md
	local tag=$1 title=$2
	shift 2
	if gh release view "$tag" --repo "$GITHUB_REPOSITORY" > /dev/null 2>&1; then
		echo "$tag is there already" # from an earlier try of this run
		return
	fi
	# GitHub lets a workflow tag a commit that changes a workflow file only as
	# long as it is the head of a branch.
	if ! create "$tag" "$title" "$GITHUB_SHA" "$@"; then
		echo "::warning::Could not tag ${GITHUB_SHA::7}; tagging the head of $GITHUB_REF_NAME instead"
		create "$tag" "$title" "$GITHUB_REF_NAME" "$@"
	fi
	echo "Published [$tag]($home/releases/tag/$tag)" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
}

create() { # tag, title, commit or branch, files...
	gh release create "$1" "${@:4}" --repo "$GITHUB_REPOSITORY" --target "$3" \
		--prerelease --latest=false --title "$2" --notes-file "$work/notes.md"
}

pack() { # world, its name, folder
	local world=$1 name=$2 dir=$3 m=$3/manifest.json tag repo commit from files
	tag=$(jq -r .version "$m")
	[[ "$tag" == "linux-$world-"* ]] || fail "$m is not a pack of $name for Linux: $tag"
	repo=$(jq -r .source.repo "$m")
	commit=$(jq -r .source.commit "$m")
	from=$(jq -r '[.components[].release // empty] | unique | .[]' "$m")
	mapfile -t files < <(jq -r --arg d "$dir" '.components[] | select(.release | not) | "\($d)/\(.file)"' "$m")
	{
		echo "The server of the **$name** world for the Steam Deck and other 64-bit Linux computers, as a test version. MultiEQ for Linux downloads it by itself; there is nothing to download by hand."
		echo
		echo "Built from [$repo@${commit:0:7}]($hub/$repo/commit/$commit). Before it was published it ran for two minutes on Arch Linux, and the world was backed up and restored there."
		if [ -n "$from" ]; then
			echo
			echo "What is the same on every system comes from the Windows release [$from]($home/releases/tag/$from)."
		fi
		echo
		echo "| Part | Version | Size |"
		echo "| --- | --- | --- |"
		jq -r '.components[] | select(.optional | not)
			| "| \(.id) | \(.version)\(if .release then " (in the Windows release)" else "" end) | \(.size / 1048576 | ceil) MB |"' "$m"
		echo
		if [ "$world" = takp ]; then
			echo "Sources: [server and starter world]($hub/$TAKP_REPO/tree/$TAKP_COMMIT) (GPL), [quests]($hub/$TAKP_QUESTS_REPO/tree/$TAKP_QUESTS_COMMIT), [maps]($hub/$TAKP_MAPS_REPO/tree/$TAKP_MAPS_COMMIT), [game add-on]($hub/$TRASC_REPO/tree/$TRASC_COMMIT/backend/takp-client), [MariaDB](https://mariadb.org/download/) (GPL-2.0)."
		else
			echo "Sources: [server and game add-on]($hub/$repo/tree/$commit) (GPL-3.0 server, MIT add-on), [MariaDB](https://mariadb.org/download/) (GPL-2.0), [Perl](https://packages.debian.org/bookworm/perl) from Debian 12 (Artistic/GPL)."
		fi
		echo "The libraries are Debian 12's; their licenses are beside them in the files."
	} > "$work/notes.md"
	release "$tag" "$name server for Linux ${tag#"linux-$world-"} (test version)" "${files[@]}" "$m"
}

# Look at everything before anything is published.
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+-[0-9A-Za-z.]+$ ]] || fail "$version is not a test version, such as 0.4.0-test.1"
(cd "$launcher" && sha256sum -c "$archive.sha256")
tar -xzf "$launcher/$archive" -C "$work"
says=$("$work/MultiEQ/multieq" -version)
[ "$says" = "$version" ] || fail "the launcher says it is $says, not $version"
for d in "$triptych" "$takp"; do [ -f "$d/manifest.json" ] || fail "$d has no manifest.json"; done

# The servers first: the launcher looks for them as soon as somebody has it.
pack triptych Triptych "$triptych"
pack takp TAKP "$takp"

cat > "$work/notes.md" << END
MultiEQ for the **Steam Deck** and other 64-bit Linux computers with Steam, with the worlds Triptych and TAKP. This is a test version: [what has been tested]($home/blob/launcher-v$version/docs/STEAMOS.md#what-has-been-tested) says how far it got. For Windows, take the [latest release]($home/releases/latest).

In Desktop Mode, open Konsole and paste this:

\`\`\`sh
curl -fL $home/releases/download/launcher-v$version/$archive | tar -xz -C ~
~/MultiEQ/multieq
\`\`\`

Choose your EverQuest folder and press **Set up and play**. The game itself is not included: Triptych needs the Rain of Fear 2 client, TAKP its own client. **Add MultiEQ to Steam** then puts it into Game Mode, where it is used with the controller.

[The guide]($home/blob/launcher-v$version/docs/STEAMOS.md) has every step. MultiEQ finds newer versions by itself.
END
release "launcher-v$version" "MultiEQ launcher $version for Linux (test version)" "$launcher/$archive" "$launcher/$archive.sha256"

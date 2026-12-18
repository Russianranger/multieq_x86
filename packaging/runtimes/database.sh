#!/usr/bin/env bash
# The Triptych world database snapshot, byte for byte as the Triptych project
# publishes it, verified against the pinned SHA-256.
# Usage: database.sh <output folder>      (reads packaging/versions.env)
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=../versions.env
source "$here/versions.env"
out=$(mkdir -p "${1:?output folder}" && cd "$1" && pwd)
dest="$out/release-peq-${DB_TAG#release-}.zip"
curl -fsSL --retry 3 --retry-delay 5 -o "$dest" "https://github.com/$DB_REPO/releases/download/$DB_TAG/$DB_ASSET"
echo "$DB_SHA256  $dest" | sha256sum -c -
unzip -l "$dest" | grep -q '\.sql$'
ls -l "$dest"

#!/usr/bin/env bash
# Build the launcher for Linux: MultiEQ-linux-x86_64.tar.gz, which holds
# multieq and the console version multieqctl, and its checksum. A launcher that
# updates itself downloads this archive from the newest launcher release.
#
# Usage: launcher.sh <version> <out folder>
set -euo pipefail
version=${1:?version}
out=${2:?out folder}
name=MultiEQ-linux-x86_64.tar.gz
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/MultiEQ" "$out"
flags="-s -w -X github.com/Russianranger/multieq_x86/internal/buildinfo.Version=$version"
# Without cgo the programs need no libraries at all.
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$flags" -o "$work/MultiEQ/" ./cmd/multieq ./cmd/multieqctl
tar --owner=0 --group=0 --numeric-owner -C "$work" -czf "$out/$name" MultiEQ
(cd "$out" && sha256sum "$name" > "$name.sha256" && cat "$name.sha256")

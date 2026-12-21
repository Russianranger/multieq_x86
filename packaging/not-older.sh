#!/usr/bin/env bash
# Refuses a stable server pack that lacks work the current stable one has.
# Launchers install the stable pack that was published last, so one built from
# a branch that never got that work would put players back on an older server.
# A test pack only gets a note.
#
# Needs COMMIT, TRIPTYCH_REPO, CHANNEL, ALLOW_OLDER and GH_TOKEN.
set -euo pipefail
go build -o "$RUNNER_TEMP/packtool" ./cmd/packtool
code=0
out=$("$RUNNER_TEMP/packtool" not-older -release-repo "$GITHUB_REPOSITORY" \
  -source-repo "$TRIPTYCH_REPO" -source-commit "$COMMIT" 2>&1) || code=$?
out=${out#packtool: }

if [ "$code" = 0 ]; then
  echo "$out"
  echo "$out" >> "$GITHUB_STEP_SUMMARY"
elif [ "$CHANNEL" != stable ]; then
  echo "::notice title=Not fit for the stable channel::$out."
elif [ "$ALLOW_OLDER" = true ]; then
  echo "::warning title=Deliberate rollback::$out."
  echo "**Deliberate rollback:** $out." >> "$GITHUB_STEP_SUMMARY"
else
  if [ "$code" = 3 ]; then
    next="Merge that work into the branch first, with a merge commit rather than a squash. To go back on purpose, run this workflow by hand with 'allow older' ticked."
  else
    next="Nothing is published without this check: run the workflow again."
  fi
  echo "::error title=Not published::$out. $next"
  echo "**Not published:** $out. $next" >> "$GITHUB_STEP_SUMMARY"
  exit 1
fi

#!/bin/sh
# Prints the next version tag from the conventional commits since the last v* tag, or nothing if no commit asks for a
# release. feat → minor, fix/perf → patch, a breaking change (type! or BREAKING CHANGE) → major (minor while 0.x).
# Other types (docs, ci, chore, test, refactor, …) release nothing. The first release is computed from v0.0.0.
# Pre-release tags (v1.2.0-rc.1) are skipped: the commits after them still lead to the release they announced.
# Usage: scripts/next-version.sh [rev], default HEAD. Used by .github/workflows/release.yml.
set -eu
rev=${1:-HEAD}
last=$(git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' --exclude '*-*' "$rev" 2>/dev/null || true)
range=${last:+$last..}$rev
log=$(git log --format='%s%n%b' "$range")

bump=
if printf '%s\n' "$log" | grep -Eq '^[a-z]+(\([^)]*\))?!:|^BREAKING[ -]CHANGE:'; then
  bump=major
elif printf '%s\n' "$log" | grep -Eq '^feat(\([^)]*\))?:'; then
  bump=minor
elif printf '%s\n' "$log" | grep -Eq '^(fix|perf)(\([^)]*\))?:'; then
  bump=patch
fi
[ -n "$bump" ] || exit 0

version=${last:-v0.0.0}
version=${version#v}
major=${version%%.*}
rest=${version#*.}
minor=${rest%%.*}
patch=${rest#*.}
[ "$bump" = major ] && [ "$major" = 0 ] && bump=minor
case $bump in
major) echo "v$((major + 1)).0.0" ;;
minor) echo "v$major.$((minor + 1)).0" ;;
patch) echo "v$major.$minor.$((patch + 1))" ;;
esac

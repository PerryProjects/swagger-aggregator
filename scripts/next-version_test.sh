#!/bin/sh
# Checks scripts/next-version.sh against a throwaway git repository. Run: sh scripts/next-version_test.sh
set -eu
nv=$(cd "$(dirname "$0")" && pwd)/next-version.sh
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
git init -q
git config user.email test@example.com && git config user.name test
git config commit.gpgsign false && git config tag.gpgsign false
c() { git commit -q --allow-empty -m "$1" ${2:+-m "$2"}; }
check() {
  got=$(sh "$nv")
  [ "$got" = "$1" ] || { echo "FAIL ($2): want '$1', got '$got'"; exit 1; }
}
c "docs: readme";                check ""       "docs only"
c "fix(x): bug";                 check v0.0.1   "first release, fix"
c "feat(mcp): new (#3)";         check v0.1.0   "feat wins over fix"
git tag v0.1.0;                  check ""       "nothing since the tag"
c "ci: faster";                  check ""       "ci only"
c "fix: y";                      check v0.1.1   "patch"
c "feat!: drop flag";            check v0.2.0   "breaking while 0.x is minor"
git tag v0.2.0-rc.1;             check v0.2.0   "pre-release tag ignored"
c "fix: z";                      check v0.2.0   "fix after the rc"
git tag v1.4.2
c "refactor: a" "BREAKING CHANGE: api"; check v2.0.0 "breaking footer in 1.x is major"
git tag v2.0.0
c "fixup: nope"; c "feat-ish: nope"; c "feature: nope"; check "" "lookalike types"
echo "next-version: ok"

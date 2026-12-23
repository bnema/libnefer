#!/usr/bin/env bash
# Checks the import direction between the vt packages.
set -euo pipefail
cd "$(dirname "$0")/.."

module=bnema.dev/libnefer/vt

fail() {
	echo "check-imports: $*" >&2
	exit 1
}

# go list runs in its own assignment, so that its failure stops the script
# instead of looking like a missing or absent import.
imports() { go list -f '{{join .Imports "\n"}}' "$1"; }

consumes() {
	local list
	list=$(imports "$1")
	grep -qxF "$module/$2" <<<"$list" || fail "$1 must consume $module/$2"
}

root=$(go list -deps .)
if grep -qE "^$module/ansi(/|\$)" <<<"$root"; then
	fail 'the vt root must not depend on the ansi package'
fi
consumes ./ansi core
consumes ./html core
consumes ./html/browser html

deps=$(go list -deps ./html/...)
pattern='^(bnema\.dev/libnefer/vt$|bnema\.dev/vev($|/)|net/http$|.*/websocket($|/))'
rc=0
forbidden=$(grep -E "$pattern" <<<"$deps") || rc=$?
[[ $rc -le 1 ]] || exit "$rc"
[[ -z $forbidden ]] || fail "the html packages must not depend on: ${forbidden//$'\n'/ }"

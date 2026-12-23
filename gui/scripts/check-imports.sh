#!/usr/bin/env bash
# Checks the import direction of the gui module: only host and mocks, with their
# tests, may depend on the wayland module. The examples are another module.
set -euo pipefail
cd "$(dirname "$0")/.."

module=bnema.dev/libnefer/gui
forbidden='^bnema\.dev/libnefer/wayland($|/| )'

fail() {
	echo "check-imports: $*" >&2
	exit 1
}

# depends <package> <tags>: whether the package or its tests depend on wayland.
# go list runs in its own assignment, so that its failure stops the script
# instead of looking like an absent import.
depends() {
	local deps rc=0
	deps=$(go list -tags "$2" -deps -test -f '{{.ImportPath}}' "$1") || exit 1
	grep -qE "$forbidden" <<<"$deps" || rc=$?
	[[ $rc -le 1 ]] || exit "$rc"
	return "$rc"
}

# Without this, a renamed wayland module would pass every check below.
depends "$module/host" '' || fail 'host does not depend on the wayland module: update this script'

bad=()
for tags in '' nefergui_debug,race; do
	packages=$(go list -tags "$tags" "./...")
	while read -r p; do
		case $p in
		"$module/host" | "$module/mocks") continue ;;
		esac
		if depends "$p" "$tags"; then bad+=("$p"); fi
	done <<<"$packages"
done
[[ ${#bad[@]} -eq 0 ]] || fail "must not depend on the wayland module: $(printf '%s\n' "${bad[@]}" | sort -u | tr '\n' ' ')"

#!/usr/bin/env bash
# Checks the import direction of the gui module: only host and mocks, with their
# tests, may depend on Wayland code: the wayland module or the libraries under it.
# The examples are another module.
set -euo pipefail
cd "$(dirname "$0")/.."

module=bnema.dev/libnefer/gui
wayland='^bnema\.dev/libnefer/wayland($|/| )'
forbidden='^bnema\.dev/(libnefer/wayland|go-wayland-bindings|wlturbo|purego-xkbcommon)($|/| )'

fail() {
	echo "check-imports: $*" >&2
	exit 1
}

# depends <package> <tags> <pattern>: whether the package or its tests depend on
# a package matching the pattern.
# go list runs in its own assignment, so that its failure stops the script
# instead of looking like an absent import.
depends() {
	local deps rc=0
	deps=$(go list -tags "$2" -deps -test -f '{{.ImportPath}}' "$1") || exit 1
	grep -qE "$3" <<<"$deps" || rc=$?
	[[ $rc -le 1 ]] || exit "$rc"
	return "$rc"
}

# Without this, a renamed wayland module would pass every check below.
depends "$module/host" '' "$wayland" || fail 'host does not depend on the wayland module: update this script'

bad=()
for tags in '' gui_debug,race; do
	packages=$(go list -tags "$tags" "./...")
	while read -r p; do
		case $p in
		"$module/host" | "$module/mocks") continue ;;
		esac
		if depends "$p" "$tags" "$forbidden"; then bad+=("$p"); fi
	done <<<"$packages"
done
[[ ${#bad[@]} -eq 0 ]] || fail "must not depend on Wayland code: $(printf '%s\n' "${bad[@]}" | sort -u | tr '\n' ' ')"

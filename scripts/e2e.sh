#!/usr/bin/env bash
# Usage: e2e.sh <module>...
# Runs the integration tests of the given modules. It fails when none is selected,
# on a missing tool, on a module that runs none of its integration tests and on a
# skip not listed in e2e-skips.txt.
set -euo pipefail
cd "$(dirname "$0")/.."

# For each module with integration tests: the command, run from its directory,
# and how those tests are recognised: "tag <package>" for the ones that exist only
# with the e2e build tag, or "name <regex>". "with" names a directory that is run
# along with a module, for a module outside MODULES.
declare -A commands=() live=() with=()
commands[.]='CGO_ENABLED=0 go test -tags e2e -count=1 -v ./...'
live[.]='tag ./...'
commands[wayland]='CGO_ENABLED=0 go test -count=1 -v ./...'
live[wayland]='name ^TestHeadless'
# GPU tests, on the render node exported below.
commands[gui]='CGO_ENABLED=0 go test -count=1 -v ./...'
live[gui]='name ^Test(VulkanDeviceHardware|RenderNodeIoctls)$'
with[gui]=gui/examples
commands[gui/examples]='CGO_ENABLED=0 go test -count=1 -v ./...'
live[gui/examples]='name ^TestHeadless'

if [[ $# -eq 0 ]]; then
	echo "usage: e2e.sh <module>..." >&2
	exit 2
fi
# A module with e2e-tagged files must not be left out of the table.
rc=0
tagged=$(git grep -lE '^//go:build (.*[ (])?e2e([ )]|$)' -- '*.go') || rc=$?
[[ $rc -le 1 ]] || exit "$rc"
while read -r f; do
	[[ -n $f ]] || continue
	d=$(dirname "$f")
	while [[ $d != . && ! -f $d/go.mod ]]; do d=$(dirname "$d"); done
	if [[ -z ${commands[$d]-} ]]; then
		echo "e2e: module $d has e2e-tagged files ($f) but no entry in scripts/e2e.sh" >&2
		exit 1
	fi
done <<<"$tagged"

selected=()
without=()
for m in "$@"; do
	[[ -f $m/go.mod ]] || { echo "e2e: unknown module: $m" >&2; exit 2; }
	if [[ -n ${commands[$m]-} ]]; then selected+=("$m"); else without+=("$m"); fi
	if [[ -n ${with[$m]-} ]]; then selected+=("${with[$m]}"); fi
done
[[ ${#without[@]} -eq 0 ]] || echo "e2e: no integration tests in: ${without[*]}"
if [[ ${#selected[@]} -eq 0 ]]; then
	echo "e2e: nothing to run" >&2
	exit 1
fi

missing=()
neferwl=${NEFERWL_BIN:-neferwl}
if found=$(command -v "$neferwl"); then
	# The tests run from their module directory, so they get an absolute path.
	[[ $found == /* ]] || found=$PWD/$found
	export NEFERWL_BIN=$found
else
	missing+=("neferwl (NEFERWL_BIN or PATH: $neferwl)")
fi
for tool in foot nvim; do
	command -v "$tool" >/dev/null || missing+=("$tool (PATH)")
done
if [[ " ${selected[*]} " == *" gui "* ]]; then
	command -v glslc >/dev/null || missing+=("glslc (PATH)")
	# Where the Vulkan loader looks for the manifests of explicit layers.
	if [[ -n ${VK_LAYER_PATH:-} ]]; then
		IFS=: read -ra layers <<<"$VK_LAYER_PATH"
	else
		IFS=: read -ra data <<<"${XDG_CONFIG_HOME:-$HOME/.config}:${XDG_CONFIG_DIRS:-/etc/xdg}:/etc:${XDG_DATA_HOME:-$HOME/.local/share}:${XDG_DATA_DIRS:-/usr/local/share:/usr/share}"
		layers=("${data[@]/%//vulkan/explicit_layer.d}")
	fi
	IFS=: read -ra added <<<"${VK_ADD_LAYER_PATH:-}"
	layer=
	for d in "${layers[@]}" "${added[@]}"; do
		if grep -qs VK_LAYER_KHRONOS_validation "$d"/*.json; then layer=1; fi
	done
	[[ -n $layer ]] || missing+=("Vulkan validation layer VK_LAYER_KHRONOS_validation")
	node=${RENDER_NODE:-}
	nodes=()
	if [[ -z $node ]]; then
		# A default only when there is no choice to make.
		shopt -s nullglob
		nodes=(/dev/dri/renderD*)
		shopt -u nullglob
		[[ ${#nodes[@]} -ne 1 ]] || node=${nodes[0]}
	fi
	if [[ -z $node ]]; then
		missing+=("render node: set RENDER_NODE (found: ${nodes[*]:-none})")
	elif [[ ! -c $node ]]; then
		missing+=("render node: $node is not a device")
	else
		# The tests run from their module directory.
		[[ $node == /* ]] || node=$PWD/$node
		export RENDER_NODE=$node
	fi
fi
if [[ ${#missing[@]} -gt 0 ]]; then
	printf 'e2e: missing prerequisite: %s\n' "${missing[@]}" >&2
	exit 1
fi

log=$(mktemp)
trap 'rm -f "$log"' EXIT
status=0
for m in "${selected[@]}"; do
	read -ra cmd <<<"${commands[$m]}"
	rc=0
	(cd "$m" && env "${cmd[@]}") 2>&1 | tee "$log" || rc=$?

	# Markers are not anchored: output without a newline can precede them.
	ran=$(sed -nE 's/.*--- (PASS|FAIL): ([^ /]+) \(.*/\2/p' "$log")
	read -r kind arg <<<"${live[$m]}"
	case $kind in
	tag)
		list() { (cd "$m" && CGO_ENABLED=0 go test -tags "$1" -list . "$arg") | sed -n '/^\(Test\|Example\|Fuzz\)/p' | sort -u; }
		without_tag=$(list '')
		with_tag=$(list e2e)
		only=$(comm -13 <(echo "$without_tag") <(echo "$with_tag"))
		found=$(grep -xF -f <(echo "${only:-/}") <<<"$ran") || found=
		;;
	name) found=$(grep -E -- "$arg" <<<"$ran") || found= ;;
	*) echo "e2e: $m: unknown kind: $kind" >&2; exit 2 ;;
	esac
	if [[ -z $found ]]; then
		echo "e2e: $m: no integration test ran" >&2
		rc=$((rc ? rc : 1))
	fi
	skipped=$(sed -nE 's/.*--- SKIP: ([^ ]+) \(.*/\1/p' "$log")
	allowed=$(awk -v m="$m" '{ sub(/(^|[ \t])#.*/, "") } $1 == m { print $2 }' scripts/e2e-skips.txt)
	while read -r t; do
		if [[ -z $t ]] || grep -qxF -- "$t" <<<"$allowed"; then continue; fi
		echo "e2e: $m: unexpected skip: $t" >&2
		rc=$((rc ? rc : 1))
	done <<<"$skipped"
	while read -r t; do
		[[ -z $t ]] ||
		grep -qxF -- "$t" <<<"$skipped" || echo "e2e: note: $m: allowlisted test did not skip: $t"
	done <<<"$allowed"
	# Keep the first failure.
	status=$((status ? status : rc))
done
exit "$status"

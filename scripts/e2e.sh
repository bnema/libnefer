#!/usr/bin/env bash
# Usage: e2e.sh <module>...
# Runs the integration tests of the given modules. It fails on a missing tool,
# on a module that runs no test and on a skip not listed in e2e-skips.txt.
set -euo pipefail
cd "$(dirname "$0")/.."

# One line per module with integration tests, run from the module directory.
declare -A commands=(
	[.]='CGO_ENABLED=0 go test -tags e2e -count=1 -v ./internal/headless'
)

if [[ $# -eq 0 ]]; then
	echo "usage: e2e.sh <module>..." >&2
	exit 2
fi
selected=()
for m in "$@"; do
	[[ -f $m/go.mod ]] || { echo "e2e: unknown module: $m" >&2; exit 2; }
	if [[ -n ${commands[$m]-} ]]; then selected+=("$m"); fi
done
if [[ ${#selected[@]} -eq 0 ]]; then
	echo "e2e: no integration tests in: $*"
	exit
fi

missing=()
neferwl=${NEFERWL_BIN:-neferwl}
command -v "$neferwl" >/dev/null || missing+=("neferwl (NEFERWL_BIN or PATH: $neferwl)")
for tool in foot nvim; do
	command -v "$tool" >/dev/null || missing+=("$tool (PATH)")
done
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

	if ! grep -q '=== RUN' "$log"; then
		echo "e2e: $m: no test ran" >&2
		rc=$((rc ? rc : 1))
	fi
	# Not anchored: output without a newline can precede the marker.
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

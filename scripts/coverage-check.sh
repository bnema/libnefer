#!/usr/bin/env bash
# Usage: coverage-check.sh check|update <module>...
# Measures the statement coverage of each package by all the tests of its module
# and compares it with <module>/coverage.baseline, or rewrites that file.
# Generated files and examples do not count.
set -euo pipefail
export LC_ALL=C
cd "$(dirname "$0")/.."

# How far, in tenths of a point, a package may fall under its baseline.
margin=5

mode=${1-}
if [[ $mode != check && $mode != update ]] || [[ $# -lt 2 ]]; then
	echo "usage: coverage-check.sh check|update <module>..." >&2
	exit 2
fi
shift
known=$(scripts/check-modules.sh)
for m in "$@"; do
	[[ " $known " == *" $m "* ]] || { echo "coverage: unknown module: $m" >&2; exit 1; }
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -m 700 "$tmp/home" "$tmp/run"

# Tests start from an empty environment, so that they take the same paths on
# every machine: without RENDER_NODE, NEFERWL_BIN, a display or a user
# configuration, and with the same parallelism.
goenv=()
for v in GOPATH GOMODCACHE GOCACHE GOPROXY GOPRIVATE GONOPROXY GONOSUMDB GOSUMDB GOTOOLCHAIN; do
	goenv+=("$v=$(go env "$v")")
done
isolated() {
	env -i PATH="$PATH" HOME="$tmp/home" XDG_RUNTIME_DIR="$tmp/run" LANG=en_US.UTF-8 \
		CGO_ENABLED=0 GOMAXPROCS=4 GOWORK=off GOFLAGS=-mod=readonly "${goenv[@]}" "$@"
}

# The command that records the current coverage of a module.
update_command() { echo "make coverage-update MODULES=$1"; }

# Writes "<package directory> <percent>" lines for the module $1.
measure() {
	local module=$1 path file generated=()
	# A failing test or build stops the script: nothing is measured then.
	# The percentage go test prints per test binary is not the measure: drop it.
	(cd "$module" && isolated go test -count=1 -coverpkg=./... -coverprofile="$tmp/profile" ./...) |
		sed 's|\tcoverage: [^\t]* of statements in \./\.\.\.||' >&2
	path=$(cd "$module" && isolated go list -m)

	while read -r file; do
		if grep -qE '^// Code generated .* DO NOT EDIT\.$' < <(sed '/^package /q' "$module/$file"); then
			generated+=("$file")
		fi
	done < <(sed -n "s|^$path/\([^:]*\):.*|\1|p" "$tmp/profile" | sort -u)

	printf '%s\n' "${generated[@]}" >"$tmp/generated"
	awk -v module="$path/" '
		NR == FNR { generated[$0] = 1; next }
		FNR == 1 { next } # mode line
		# Each test binary lists every block again: count a block once, covered
		# when any of them ran it.
		{
			statements[$1] = $2
			if ($3 > 0) ran[$1] = 1
		}
		END {
			for (block in statements) {
				file = block
				sub(/:[^:]*$/, "", file)
				file = substr(file, length(module) + 1)
				if (file in generated || ("/" file) ~ /\/examples\//) continue
				package = file
				if (!sub(/\/[^\/]*$/, "", package)) package = "."
				total[package] += statements[block]
				if (block in ran) covered[package] += statements[block]
			}
			for (package in total)
				if (total[package] > 0) printf "%s %.1f\n", package, 100 * covered[package] / total[package]
		}
	' "$tmp/generated" "$tmp/profile" | sort
}

# Compares the measure $3 of module $1 with its baseline $2.
compare() {
	awk -v module="$1" -v margin="$margin" -v update="$(update_command "$1")" '
		function tenths(p) { return int(p * 10 + 0.5) }
		function report(message) { print "coverage: " module ": " message > "/dev/stderr"; failed = 1 }
		NR == FNR {
			if ($0 ~ /^(#|$)/) next
			# awk reads a bad number as 0, which would switch the floor off.
			if (NF != 2 || $2 !~ /^[0-9]+\.[0-9]$/ || $1 in baseline)
				report("invalid baseline line \"" $0 "\"; run: " update)
			baseline[$1] = $2
			next
		}
		{
			measured[$1] = 1
			if (!($1 in baseline))
				report($1 ": no baseline entry (measured " $2 " %); run: " update)
			else if (tenths($2) < tenths(baseline[$1]) - margin)
				report($1 ": coverage dropped, baseline " baseline[$1] " %, measured " $2 " %")
		}
		END {
			for (package in baseline)
				if (!(package in measured)) report(package ": baseline entry without a package; run: " update)
			exit failed
		}
	' "$2" "$3"
}

i=0
for m in "$@"; do
	i=$((i + 1))
	measure "$m" >"$tmp/measure$i"
done

i=0
status=0
for m in "$@"; do
	i=$((i + 1))
	baseline=$m/coverage.baseline
	if [[ $mode == update ]]; then
		{
			echo "# Statement coverage of each package by all the tests of its module, in percent."
			echo "# Written by 'make coverage-update', checked by 'make coverage-check'."
			cat "$tmp/measure$i"
		} >"$baseline"
	elif [[ ! -f $baseline ]]; then
		echo "coverage: $m: no $baseline; run: $(update_command "$m")" >&2
		status=1
	else
		compare "$m" "$baseline" "$tmp/measure$i" || status=1
	fi
done
exit "$status"

#!/usr/bin/env bash
# Usage: affected-modules.sh [<base-ref>]
# Prints, on one line, the modules to check: all of them without a base-ref,
# else those changed since its merge base with HEAD. Documentation is ignored, except under testdata/.
set -euo pipefail
cd "$(dirname "$0")/.."

# The Makefile's MODULES, checked against the tracked go.mod files.
list=$(scripts/check-modules.sh)
read -ra modules <<<"$list"

if [[ $# -eq 0 ]]; then
	echo "${modules[*]}"
	exit
fi

base=$(git merge-base "$1" HEAD)
# Without rename detection, both the old and the new path of a rename are listed.
mapfile -d '' files < <(git diff -z --name-only --no-renames "$base" HEAD)
wait "$!"

declare -A changed=()
for f in "${files[@]}"; do
	if [[ /$f != */testdata/* ]]; then
		case $f in
		AGENTS.md | */AGENTS.md | README.md | */README.md | docs/*.md | */docs/*.md) continue ;;
		esac
	fi
	case $f in
	Makefile | scripts/* | .github/*)
		echo "${modules[*]}"
		exit
		;;
	esac
	owner=
	for m in "${modules[@]}"; do
		if [[ $f == "$m"/* && ${#m} -gt ${#owner} ]]; then owner=$m; fi
	done
	changed[${owner:-.}]=1
done

out=()
for m in "${modules[@]}"; do
	if [[ -n ${changed[$m]-} ]]; then out+=("$m"); fi
done
echo "${out[*]}"

#!/usr/bin/env bash
# Usage: affected-modules.sh [<base-ref>]
# Prints, on one line, the modules to check: all of them without a base-ref,
# else those changed since its merge base with HEAD. Markdown changes are ignored.
set -euo pipefail
cd "$(dirname "$0")/.."

# The Makefile's MODULES is the source of truth, whatever the caller overrides.
list=$(env -u MODULES -u MAKEFLAGS make -s --no-print-directory print-modules)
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
	case $f in
	*.md) continue ;;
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

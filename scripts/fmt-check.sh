#!/usr/bin/env bash
# gofmt on tracked and untracked Go files, leaving out ignored ones.
set -euo pipefail
cd "$(dirname "$0")/.."

mapfile -d '' listed < <(git ls-files -z --cached --others --exclude-standard -- '*.go')
wait "$!"

files=()
for f in "${listed[@]}"; do
	if [[ -f $f ]]; then files+=("$f"); fi # skip uncommitted deletions
done
# Without arguments, gofmt would read stdin.
[[ ${#files[@]} -gt 0 ]] || exit 0

out=$(gofmt -l -- "${files[@]}")
if [[ -n $out ]]; then
	printf 'unformatted Go files:\n%s\n' "$out" >&2
	exit 1
fi

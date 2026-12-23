#!/usr/bin/env bash
# Vets and tests the modules that depend on wayland against the wayland of this
# checkout instead of the published one, with a go.work outside the repository.
set -euo pipefail
cd "$(dirname "$0")/.."

root=$(pwd -P)
dependency=bnema.dev/libnefer/wayland
consumers=(gui gui/examples)

fail() {
	echo "check-consumers: $*" >&2
	exit 1
}

for d in wayland "${consumers[@]}"; do
	[[ -f $d/go.mod ]] || fail "no module in $d: update this script"
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(cd "$tmp" && GOWORK=off go work init "$root/wayland" "${consumers[@]/#/$root/}")
export GOWORK="$tmp/go.work"

for d in "${consumers[@]}"; do
	# The consumer must really build against the checkout.
	dirs=$(cd "$d" && go list -deps -test -f "{{with .Module}}{{if eq .Path \"$dependency\"}}{{.Dir}}{{end}}{{end}}" ./...)
	dirs=$(sed '/^$/d' <<<"$dirs" | sort -u)
	[[ $dirs == "$root/wayland" ]] || fail "$d does not build against $root/wayland (found: ${dirs:-no dependency on $dependency})"
	(cd "$d" && CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./...)
done

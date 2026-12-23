#!/usr/bin/env bash
# Fails unless the Makefile's MODULES plus EXCLUDED_MODULES are exactly the
# directories of the tracked go.mod files. Prints MODULES on success.
set -euo pipefail
cd "$(dirname "$0")/.."

# The Makefile's own lists, whatever the caller overrides.
makevar() { env -u MODULES -u EXCLUDED_MODULES -u MAKEFLAGS make -s --no-print-directory "$1"; }
modules=$(makevar print-modules)
excluded=$(makevar print-excluded-modules)

mapfile -d '' gomods < <(git ls-files -z -- go.mod '*/go.mod')
wait "$!"

want=$(for f in "${gomods[@]}"; do dirname "$f"; done | sort)
# shellcheck disable=SC2086 # both lists are space-separated
have=$(printf '%s\n' $modules $excluded | sort)
if [[ $want != "$have" ]]; then
	echo "check-modules: MODULES and EXCLUDED_MODULES do not match the tracked go.mod files" >&2
	diff <(echo "$have") <(echo "$want") | sed -n 's/^< /  listed without go.mod: /p; s/^> /  go.mod not listed: /p' >&2
	exit 1
fi
echo "$modules"

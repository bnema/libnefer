#!/usr/bin/env bash
# Keeps the Markdown pages short and usable: word limits, relative links that
# resolve, and Go programs that compile. The rules are in AGENTS.md.
# Fixtures and third-party notices are left out.
set -euo pipefail
cd "$(dirname "$0")/.."

readme_words=500
page_words=1000
block_words=50

mapfile -d '' listed < <(git ls-files -z --cached --others --exclude-standard -- '*.md')
wait "$!"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rc=0

for f in "${listed[@]}"; do
	f=./$f                  # a name may start with a dash
	[[ -f $f ]] || continue # uncommitted deletion
	case $f in
	*/testdata/* | */SOURCE.md | */SOURCES.md) continue ;;
	esac
	max=$page_words
	if [[ ${f##*/} == README.md ]]; then max=$readme_words; fi

	# A block is a paragraph, a list item or a table row.
	awk -v file="$f" -v max="$max" -v block_max="$block_words" '
		function flush() {
			if (words > block_max) {
				printf "%s:%d: block of %d words, limit %d\n", file, start, words, block_max
				bad = 1
			}
			words = 0
		}
		/^[ \t]*~~~/ && !code {
			printf "%s:%d: use ``` for code blocks\n", file, NR
			bad = 1
		}
		/^[ \t]*```/ { flush(); code = !code; next }
		code { next }
		/^[ \t]*$/ || /^#/ { flush() }
		/^[ \t]*([-*+]|[0-9]+[.)])[ \t]/ || /^[ \t]*\|/ { flush() }
		{
			n = 0
			for (i = 1; i <= NF; i++) if ($i ~ /[[:alnum:]]/) n++
			if (!words) start = NR
			words += n
			total += n
		}
		END {
			flush()
			if (code) {
				printf "%s: code block without an end\n", file
				bad = 1
			}
			if (total > max) {
				printf "%s: %d words, limit %d\n", file, total, max
				bad = 1
			}
			exit bad
		}' "$f" >&2 || rc=1

	dir=$(dirname "$f")
	while IFS= read -r link; do
		if [[ ! -e $dir/${link//%20/ } ]]; then
			echo "$f: broken link: $link" >&2
			rc=1
		fi
	done < <(awk '/^[ \t]*```/ { code = !code; next } !code' "$f" |
		grep -oE '\]\([^)# ]+' | cut -c3- | grep -vE '^[a-z]+:' || true)

	module=$dir
	while [[ ! -f $module/go.mod ]]; do module=$(dirname "$module"); done
	out=$(mktemp -d -p "$tmp")
	awk -v out="$out" '
		/^[ \t]*```go[ \t]*$/ { first = 1; next }
		/^[ \t]*```/ { first = 0; if (prog) close(prog); prog = ""; next }
		first { first = 0; if (/^[ \t]*package /) prog = out "/block" NR ".go" }
		prog { print > prog }' "$f"
	for prog in "$out"/*.go; do
		[[ -f $prog ]] || continue
		if ! (cd "$module" && CGO_ENABLED=0 go vet "$prog"); then
			echo "$f: the Go program above does not compile" >&2
			rc=1
		fi
	done
done
exit "$rc"

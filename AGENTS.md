# Repository rules

## Documentation

Keep it concise. This is mandatory, and `make docs-check` enforces the limits.

- The reader is a developer who wants to use the library now. Order of a README:
  what it is (one or two sentences), install, one complete example, packages,
  pitfalls, links.
- At most 500 words per README, 1000 per other page, and 50 per paragraph, list
  item or table row. Code blocks do not count.
- Document a symbol in its Go comment, not in Markdown. Markdown only holds what
  `go doc` cannot show: the first example, choices between packages, pitfalls.
- Edit or delete before you add. A new feature rarely needs more than one line.
  Do not raise a limit or split a page to get around it.
- No marketing, history, rationale, benchmark results, internals or test
  inventories. Those belong in commit messages and merge requests.
- State each fact once and link to it.
- A change that makes a page wrong fixes that page in the same commit.
- Go blocks that start with `package` are compiled by `make docs-check`. Prefer
  them to fragments.

## Checks

- `make check`: format, vet, staticcheck, tests, coverage, mocks, docs. Use
  `MODULES=gui` to check one module.
- `make race`: the race detector.
- `make coverage-update`: after adding or removing a package or tests. Commit the
  result.
- `make mocks`: after changing a port. Mocks are generated, never written by hand.
- `make e2e`: before each tag. The Makefile lists what it needs.

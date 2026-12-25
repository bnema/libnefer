# Development

For contributors. Run everything from `vt/`. [Back to the README](../README.md).

## Benchmark

Compare the base branch with your change, using
[`benchstat`](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat):

```sh
go test ./html -run '^$' -bench '^BenchmarkRenderer$' -benchmem -count=10 > /tmp/old.txt
# apply the change, then write /tmp/new.txt the same way
benchstat /tmp/old.txt /tmp/new.txt
```

Add `-cpuprofile` or `-memprofile`, then read the file with `go tool pprof`.

## Check

```sh
go test ./...
go test -race ./...
go vet ./... && staticcheck ./...
```

`TestDifferentialOracle` compares the output of every layer with
`testdata/oracle/golden.txt`. Refactors and performance work must not change that
file. After a deliberate behavior change, update it and explain what moved:

```sh
go test -run TestDifferentialOracle -oracle.update .
```

To locate a difference, run with `-oracle.dump=DIR` on both trees and diff the
transcripts.

When you reuse a buffer, check that no returned value points into it, that its
retained size is bounded, and that stale strings and pointers are cleared.

For the HTML frontend, also run the
[browser tests](../internal/htmlharness/README.md).

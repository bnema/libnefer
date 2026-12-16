//go:build !race

package unixsock

// raceEnabled: the race detector adds allocations, so alloc gates are skipped.
const raceEnabled = false

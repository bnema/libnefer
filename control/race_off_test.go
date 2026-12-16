//go:build !race

package control_test

// raceEnabled: the race detector adds allocations, so alloc gates are skipped.
const raceEnabled = false

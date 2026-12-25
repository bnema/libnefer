//go:build race

package render

// raceEnabled: the race detector adds allocations, so alloc guards skip.
const raceEnabled = true

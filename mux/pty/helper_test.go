//go:build linux || darwin

package pty

import "os"

// HelperEnv is the environment of a process that runs this test binary again:
// that of the tests, with env added. It spares the process the second that the
// race detector sleeps before an exit.
func HelperEnv(env ...string) []string {
	return append(append(os.Environ(), "GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0"), env...)
}

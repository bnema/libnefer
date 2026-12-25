//go:build linux || darwin

package daemon

import (
	"fmt"
	"os"
	"testing"
)

// helperEnv makes this test binary act as the process a test needs.
const helperEnv = "DAEMON_TEST_HELPER"

// helpersExitAtOnce spares every process this binary starts from itself the
// second that the race detector sleeps before an exit.
func helpersExitAtOnce() error {
	return os.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
}

func TestMain(m *testing.M) {
	role := os.Getenv(helperEnv)
	if role == "" {
		if err := helpersExitAtOnce(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	if err := runHelper(role); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	os.Exit(0)
}

//go:build linux || darwin

package daemon

import (
	"fmt"
	"os"
	"testing"
)

// helperEnv makes this test binary act as the process a test needs.
const helperEnv = "DAEMON_TEST_HELPER"

func TestMain(m *testing.M) {
	role := os.Getenv(helperEnv)
	if role == "" {
		os.Exit(m.Run())
	}
	if err := runHelper(role); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	os.Exit(0)
}

package vt

import (
	"flag"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

var liveUpdate = flag.Bool("live.update", false, "rewrite testdata/live/v1.vtls")

// TestLiveScreenGolden pins the bytes of the live screen format. Once a release
// holds version 1, a change of these bytes needs a new liveVersion.
func TestLiveScreenGolden(t *testing.T) {
	const path = "testdata/live/v1.vtls"
	data, err := liveEveryFieldScreen().MarshalLive()
	require.NoError(t, err)
	if *liveUpdate {
		require.NoError(t, os.WriteFile(path, data, 0o644))
	}
	golden, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, golden, data)
	restored, err := RestoreLive(golden, HistoryConfig{})
	require.NoError(t, err)
	require.Equal(t, liveDump(liveEveryFieldScreen()), liveDump(restored))
}

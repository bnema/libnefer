package vt

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLiveScreenGolden pins the bytes of the live screen format. Once a release
// holds version 1, a change of these bytes needs a new liveVersion.
func TestLiveScreenGolden(t *testing.T) {
	data, err := liveEveryFieldScreen().MarshalLive()
	require.NoError(t, err)
	require.Len(t, data, 992)
	require.Equal(t, "fb5c338779d7655fd1cd636472679460383e389937af5b66efb051db9bf2edba", fmt.Sprintf("%x", sha256.Sum256(data)))
	restored, err := RestoreLive(data, HistoryConfig{})
	require.NoError(t, err)
	require.Equal(t, liveDump(liveEveryFieldScreen()), liveDump(restored))
}

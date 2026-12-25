package snapshot

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewIncarnationID(t *testing.T) {
	id, err := NewIncarnationID(rand.Reader)
	require.NoError(t, err)
	require.NotEqual(t, IncarnationID{}, id)
	require.Len(t, id.String(), 32)
}

func TestIncarnationIDText(t *testing.T) {
	id := IncarnationID{0: 0xab, 15: 0xcd}
	text, err := id.MarshalText()
	require.NoError(t, err)
	require.Equal(t, "ab0000000000000000000000000000cd", string(text))
	var decoded IncarnationID
	require.NoError(t, decoded.UnmarshalText(text))
	require.Equal(t, id, decoded)
	require.Error(t, decoded.UnmarshalText([]byte("AB0000000000000000000000000000CD")))

	_, err = (IncarnationID{}).MarshalText()
	require.Error(t, err)
	require.Error(t, decoded.UnmarshalText([]byte("00000000000000000000000000000000")))
	require.Equal(t, id, decoded, "rejected zero text must not mutate the receiver")
}

func TestCheckpointRefEqual(t *testing.T) {
	ref := CheckpointRef{Generation: 2, ManifestDigest: [32]byte{2}}
	same := ref
	other := CheckpointRef{Generation: 3, ManifestDigest: [32]byte{2}}
	tests := []struct {
		name        string
		left, right *CheckpointRef
		want        bool
	}{
		{name: "both nil", want: true},
		{name: "same values", left: &ref, right: &same, want: true},
		{name: "different values", left: &ref, right: &other},
		{name: "one nil", left: &ref},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.left.Equal(tt.right))
		})
	}
}

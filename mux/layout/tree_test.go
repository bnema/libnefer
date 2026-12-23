package layout

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// cells are the sizes of a terminal cell layout.
var cells = Metrics{MinWidth: 20, MinHeight: 2, Gap: 1, TitleHeight: 1}

// Callers persist these values, so they must never be renumbered.
func TestPersistedValues(t *testing.T) {
	require.Equal(t, []Kind{0, 1, 2}, []Kind{Leaf, Split, Stack})
	require.Equal(t, []SplitDir{0, 1}, []SplitDir{Horizontal, Vertical})
}

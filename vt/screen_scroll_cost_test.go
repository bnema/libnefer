package vt

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// Scrolling a line allocates the same, in number and bytes, whatever the number
// of placements, also when each line pushes one of them out of a full history.
func TestScreenScrollCostDoesNotGrowWithPlacements(t *testing.T) {
	for _, expiring := range []bool{false, true} {
		cost := func(placements int) (allocations, bytes uint64) {
			history := 10_000
			if expiring {
				history = placements
			}
			screen := NewScreenWithHistory(20, 5, HistoryConfig{MaxRows: history, ChunkRows: 1})
			screen.SetGeometry(Geometry{Cols: 20, Rows: 5, PixelWidth: 200, PixelHeight: 50})
			screen.Write([]byte("\x1b_Ga=t,i=1,f=32,s=1,v=1,q=2;AQIDBA\x1b\\"))
			line := []byte("x\r\n")
			for i := range placements {
				screen.Write([]byte(fmt.Sprintf("\x1b_Ga=p,i=1,p=%d,c=1,r=1,C=1,q=2;\x1b\\", i+1)))
				if expiring {
					screen.Write(line)
				}
			}
			// Past the first scroll and expiry, which build the indexes.
			for range 10 {
				screen.Write(line)
			}
			before := screen.GraphicsSnapshot().Usage().Placements
			// Enough to include the compactions which expiry pays for.
			lines := placements * 3 / 4
			defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
			var start, end runtime.MemStats
			runtime.ReadMemStats(&start)
			for range lines {
				screen.Write(line)
			}
			runtime.ReadMemStats(&end)
			after := screen.GraphicsSnapshot().Usage().Placements
			require.Equal(t, expiring, after < before, "placements %d -> %d", before, after)
			return (end.Mallocs - start.Mallocs) / uint64(lines), (end.TotalAlloc - start.TotalAlloc) / uint64(lines)
		}
		fewAllocations, fewBytes := cost(100)
		manyAllocations, manyBytes := cost(2000)
		require.LessOrEqual(t, manyAllocations, fewAllocations+2, "expiring=%v", expiring)
		require.LessOrEqual(t, manyBytes, fewBytes+1024, "expiring=%v", expiring)
	}
}

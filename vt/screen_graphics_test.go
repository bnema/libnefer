package vt

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	renderer "bnema.dev/libnefer/vt/core"
	"bnema.dev/libnefer/vt/graphics"
	"bnema.dev/libnefer/vt/protocol/kittygraphics"
	"github.com/stretchr/testify/require"
)

func screenKittyImageAPC(action string) []byte {
	payload := base64.RawStdEncoding.EncodeToString([]byte{1, 2, 3, 4})
	return []byte("\x1b_Ga=" + action + ",i=1,f=32,s=1,v=1,C=1;" + payload + "\x1b\\")
}

func screenKittyImageAPCWithID(action string, id uint64) []byte {
	payload := base64.RawStdEncoding.EncodeToString([]byte{1, 2, 3, 4})
	return []byte("\x1b_Ga=" + action + ",i=" + strconv.FormatUint(id, 10) + ",f=32,s=1,v=1,C=1;" + payload + "\x1b\\")
}

func screenKittyPutAPC(id uint64) []byte {
	return []byte("\x1b_Ga=p,i=" + strconv.FormatUint(id, 10) + ";\x1b\\")
}

func TestScreenKittyGraphicsFragmentedAPCAndResponse(t *testing.T) {
	screen := NewScreen(16, 3)
	var responses []string
	screen.OnResponse = func(response []byte) { responses = append(responses, string(response)) }

	input := append([]byte("before"), screenKittyImageAPC("T")...)
	input = append(input, []byte("after")...)
	for _, b := range input {
		screen.Write([]byte{b})
	}

	require.Equal(t, "beforeafter     ", rowText(screen.Snapshot().Row(0)))
	require.Equal(t, []string{"\x1b_Gi=1;OK\x1b\\"}, responses)
	snapshot := screen.GraphicsSnapshot()
	require.NotNil(t, snapshot)
	require.Equal(t, uint64(1), snapshot.Usage().Assets)
	require.Equal(t, uint64(1), snapshot.Usage().Placements)
}

func TestScreenKittyGraphicsWithoutImageIDDoesNotRespond(t *testing.T) {
	screen := NewScreen(16, 3)
	var responses []string
	screen.OnResponse = func(response []byte) { responses = append(responses, string(response)) }
	payload := base64.RawStdEncoding.EncodeToString([]byte{1, 2, 3, 4})

	screen.Write([]byte("\x1b_Ga=T,f=32,s=1,v=1,C=1;" + payload + "\x1b\\"))
	screen.Write([]byte("\x1b_Ga=T,i=0,f=32,s=1,v=1,C=1;" + payload + "\x1b\\"))
	screen.Write([]byte("\x1b_Ga=q,f=24,s=1,v=1;invalid\x1b\\"))

	require.Empty(t, responses)
	require.Equal(t, uint64(2), screen.GraphicsSnapshot().Usage().Placements)
}

func TestScreenKittyIcatDetectionResponses(t *testing.T) {
	screen := NewScreen(80, 24)
	var responses []string
	screen.OnResponse = func(response []byte) { responses = append(responses, string(response)) }

	screen.Write([]byte("\x1b_Ga=q,f=24,s=1,v=1,S=3,i=1;MTIz\x1b\\"))
	screen.Write([]byte("\x1b_Ga=q,f=24,t=t,s=1,v=1,S=47,i=2;L2Rldi9zaG0va2l0dHktdHR5LWdyYXBoaWNzLXByb3RvY29sLTMzMTU3NTkxNjc\x1b\\"))
	screen.Write([]byte("\x1b_Ga=q,f=24,t=s,s=1,v=1,S=18,i=3;aWNhdC1aQlJCWFdNQ0lIQ0ZD\x1b\\"))
	screen.Write([]byte("\x1b[c"))

	require.Equal(t, []string{
		"\x1b_Gi=1;OK\x1b\\",
		"\x1b_Gi=2;ENOTSUP\x1b\\",
		"\x1b_Gi=3;ENOTSUP\x1b\\",
		"\x1b[?62;22c",
	}, responses)
}

func TestScreenKittyGraphicsPrimaryAndAlternateState(t *testing.T) {
	screen := NewScreen(8, 3)
	screen.Write(screenKittyImageAPC("T"))
	primary := screen.GraphicsSnapshot()
	require.NotNil(t, primary)
	require.Equal(t, uint64(1), primary.Usage().Placements)

	screen.Write([]byte("\x1b[?1049halt"))
	require.True(t, screen.AltScreenActive())
	require.Nil(t, screen.GraphicsSnapshot())
	screen.Write(screenKittyImageAPCWithID("T", 2))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)

	screen.Write([]byte("\x1b[?1049l"))
	require.False(t, screen.AltScreenActive())
	require.Equal(t, primary.Usage(), screen.GraphicsSnapshot().Usage())
}

func TestScreenReenteringActiveAlternateClearsGraphicsState(t *testing.T) {
	screen := NewScreen(8, 3)
	screen.Write([]byte("\x1b[?1049h"))
	screen.Write(screenKittyImageAPC("T"))
	before := screen.GraphicsSnapshot()
	require.NotNil(t, before)
	require.Equal(t, uint64(1), before.Usage().Placements)

	screen.Write([]byte("\x1b[?1049h"))
	after := screen.GraphicsSnapshot()
	require.Nil(t, after)
	require.Equal(t, uint64(1), before.Usage().Placements)
}

func TestScreenFullClearAbortsPendingUploadAndClearsPlacements(t *testing.T) {
	screen := NewScreen(8, 3)
	screen.Write(screenKittyImageAPC("T"))
	screen.Write([]byte("\x1b_Ga=T,i=2,f=32,s=1,v=1,m=1,C=1;AQ\x1b\\"))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)

	screen.Write([]byte("\x1b[2J"))
	require.Equal(t, uint64(0), screen.GraphicsSnapshot().Usage().Placements)
	screen.Write([]byte("\x1b_Gm=0;IDBA\x1b\\"))
	graphicsSnapshot := screen.GraphicsSnapshot()
	require.NotNil(t, graphicsSnapshot)
	require.Equal(t, uint64(1), graphicsSnapshot.Usage().Assets)
	require.Equal(t, uint64(0), graphicsSnapshot.Usage().Placements)
}

func TestScreenPendingTransmitDisplayFailsClosedAcrossErrorAndResize(t *testing.T) {
	pending := []byte("\x1b_Ga=T,i=1,f=32,s=1,v=1,m=1,C=1;AQ\x1b\\")
	continuation := []byte("\x1b_Gm=0;IDBA\x1b\\")

	screen := NewScreen(4, 2)
	screen.Write(pending)
	screen.Write([]byte("\x1b_Ga=p,i=1;\x1b\\"))
	screen.Write(continuation)
	require.NotNil(t, screen.GraphicsSnapshot())
	require.Equal(t, uint64(0), screen.GraphicsSnapshot().Usage().Placements)

	screen.Write(pending)
	screen.Resize(5, 2)
	screen.Write(continuation)
	require.NotNil(t, screen.GraphicsSnapshot())
	require.Equal(t, uint64(0), screen.GraphicsSnapshot().Usage().Placements)
}

func TestScreenPendingTransmitDisplayIsScopedToScreenBuffer(t *testing.T) {
	screen := NewScreen(4, 2)
	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=1,v=1,m=1,C=1;AQ\x1b\\"))
	screen.Write([]byte("\x1b[?1049h"))
	screen.Write([]byte("\x1b_Gm=0;IDBA\x1b\\"))
	require.NotNil(t, screen.GraphicsSnapshot())
	require.Equal(t, uint64(0), screen.GraphicsSnapshot().Usage().Placements)
	screen.Write([]byte("\x1b[?1049l"))
	screen.Write([]byte("\x1b_Gm=0;IDBA\x1b\\"))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)
}

func TestScreenPartialPixelGeometryDoesNotInventPixelCoordinates(t *testing.T) {
	screen := NewScreen(10, 4)
	screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100})
	screen.Write([]byte("\x1b[2;3H"))
	screen.Write(screenKittyImageAPC("T"))
	placement := screen.GraphicsSnapshot().Placements()[0]
	require.Equal(t, graphics.PixelRect{X: 0, Y: 0, Width: 1, Height: 1}, placement.Destination())
}

func TestScreenKittyPlacementSeparatesCursorOriginCropAndPixelOffset(t *testing.T) {
	screen := NewScreen(10, 4)
	screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 40})
	screen.Write([]byte("\x1b[2;3H"))
	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 64))
	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=4,v=4,x=1,y=1,w=2,h=2,X=3,Y=4,C=1;" + payload + "\x1b\\"))

	placement := screen.GraphicsSnapshot().Placements()[0]
	require.Equal(t, graphics.PixelRect{X: 1, Y: 1, Width: 2, Height: 2}, placement.Source())
	require.Equal(t, graphics.PixelRect{X: 23, Y: 14, Width: 2, Height: 2}, placement.Destination())
}

func TestScreenKittyGraphicsOrdinaryResetClearScrollAndResize(t *testing.T) {
	screen := NewScreen(3, 2)
	screen.Write(screenKittyImageAPC("T"))

	// Printable text and a scroll do not guess at image anchoring. Existing
	// placements remain available until a graphics-aware policy is supplied.
	screen.Write([]byte("abcdefg"))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)
	screen.Resize(4, 3)
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)

	// A full ordinary erase removes visible placements while retaining the
	// protocol image mapping for a later explicit put.
	screen.Write([]byte("\x1b[2J"))
	graphicsSnapshot := screen.GraphicsSnapshot()
	require.NotNil(t, graphicsSnapshot)
	require.Equal(t, uint64(1), graphicsSnapshot.Usage().Assets)
	require.Equal(t, uint64(0), graphicsSnapshot.Usage().Placements)

	screen.Write(screenKittyPutAPC(1))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)
	screen.Write([]byte("\x1bc"))
	require.Nil(t, screen.GraphicsSnapshot())
}

func TestScreenSnapshotCapturesOwnedActiveGraphicsSnapshot(t *testing.T) {
	screen := NewScreen(4, 2)
	screen.Write(screenKittyImageAPC("T"))
	captured := screen.Snapshot()
	require.NotNil(t, captured.Graphics())
	require.Equal(t, uint64(1), captured.Graphics().Usage().Placements)
	require.Equal(t, captured.Graphics().Usage(), screen.GraphicsSnapshot().Usage(), "screen graphics snapshot returns the immutable active-scene reference")

	screen.Write([]byte("\x1b[2J"))
	require.Equal(t, uint64(1), captured.Graphics().Usage().Placements)
	require.Equal(t, uint64(0), screen.Snapshot().Graphics().Usage().Placements)

	// Graphics snapshots are independent of the text frame and have no Cell or
	// VTH3 representation to invalidate.
	require.Equal(t, graphics.Usage{Assets: 1, Placements: 1, EncodedBytes: 4, DecodedPixels: 1}, captured.Graphics().Usage())
}

func TestScreenOrdinaryTextPathDoesNotAllocateGraphicsState(t *testing.T) {
	screen := NewScreen(4, 2)
	screen.Write([]byte("text"))
	require.Nil(t, screen.GraphicsSnapshot())
	require.Nil(t, screen.Snapshot().Graphics())
	require.Equal(t, "text", rowText(screen.Snapshot().Row(0)))
}

func TestScreenKittyDiscardRetainsTerminatorFraming(t *testing.T) {
	screen := NewScreen(16, 2)
	screen.discard = 'G'
	screen.Write([]byte("discarded body"))
	screen.Write([]byte("\x1b"))
	screen.Write([]byte("\\after"))
	require.Equal(t, "after           ", rowText(screen.Snapshot().Row(0)))
}

func TestScreenKittyPlacementUsesCursorAndCControlsMovement(t *testing.T) {
	screen := NewScreen(10, 4)
	screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 40})
	screen.Write([]byte("\x1b[2;3H"))
	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 16))
	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=2,v=2,c=2,r=1,C=1;" + payload + "\x1b\\"))

	snapshot := screen.GraphicsSnapshot()
	require.NotNil(t, snapshot)
	placements := snapshot.Placements()
	require.Len(t, placements, 1)
	require.Equal(t, graphics.PixelRect{X: 20, Y: 10, Width: 20, Height: 10}, placements[0].Destination())
	require.Equal(t, 1, screen.CursorRow())
	require.Equal(t, 2, screen.CursorCol())

	screen.Write([]byte("\x1b_Ga=T,i=2,f=32,s=2,v=2,C=0;" + payload + "\x1b\\"))
	require.Equal(t, 1, screen.CursorRow())
	require.Equal(t, 3, screen.CursorCol())

	screen.Write([]byte("\x1b[3;4H\x1b_Ga=T,i=3,f=32,s=1,v=1,m=1,C=1;AQ\x1b\\"))
	screen.Write([]byte("\x1b_Gm=0;IDBA\x1b\\"))
	placements = screen.GraphicsSnapshot().Placements()
	require.Len(t, placements, 3)
	require.Equal(t, graphics.PixelRect{X: 30, Y: 20, Width: 1, Height: 1}, placements[2].Destination())
	require.Equal(t, 2, screen.CursorRow())
	require.Equal(t, 3, screen.CursorCol())
}

func TestScreenKittyPlacementNormalizesDeferredWrapCursor(t *testing.T) {
	screen := NewScreen(3, 3)
	screen.SetGeometry(Geometry{Cols: 3, Rows: 3, PixelWidth: 30, PixelHeight: 30})
	screen.Write([]byte("abc"))
	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 4))

	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=1,v=1,C=1;" + payload + "\x1b\\"))

	placement := screen.GraphicsSnapshot().Placements()[0]
	require.Equal(t, graphics.PixelRect{X: 20, Width: 1, Height: 1}, placement.Destination())
}

func TestScreenKittyNaturalImageHeightMovesCursorBelowPlacement(t *testing.T) {
	screen := NewScreen(10, 5)
	screen.SetGeometry(Geometry{Cols: 10, Rows: 5, PixelWidth: 100, PixelHeight: 50})
	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 15*25*4))

	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=15,v=25;" + payload + "\x1b\\"))

	// A 15x25 image occupies 2x3 cells. Kitty leaves the cursor immediately to
	// the right of the placement and on its final occupied row.
	require.Equal(t, 2, screen.CursorRow())
	require.Equal(t, 2, screen.CursorCol())
}

func TestScreenKittyPlacementScrollsWithTallImageCursorAdvance(t *testing.T) {
	screen := NewScreen(10, 5)
	screen.SetGeometry(Geometry{Cols: 10, Rows: 5, PixelWidth: 100, PixelHeight: 50})
	screen.Write([]byte("\x1b[2;1H"))
	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 15*45*4))

	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=15,v=45;" + payload + "\x1b\\"))

	placement := screen.GraphicsSnapshot().Placements()[0]
	require.Equal(t, graphics.PixelRect{X: 0, Y: 0, Width: 15, Height: 45}, placement.Destination(), "the placement must scroll with the text buffer")
	require.Equal(t, 4, screen.CursorRow())
	require.Equal(t, 2, screen.CursorCol())
}

func TestScreenKittyPlacementScrollsOnlyWhenContainedInRegion(t *testing.T) {
	screen := NewScreen(10, 6)
	screen.SetGeometry(Geometry{Cols: 10, Rows: 6, PixelWidth: 100, PixelHeight: 60})
	screen.Write([]byte("\x1b[2;5r"))

	insidePayload := base64.RawStdEncoding.EncodeToString(make([]byte, 1*10*4))
	screen.Write([]byte("\x1b[3;1H\x1b_Ga=T,i=1,f=32,s=1,v=10,C=1;" + insidePayload + "\x1b\\"))
	straddlingPayload := base64.RawStdEncoding.EncodeToString(make([]byte, 1*20*4))
	screen.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=2,f=32,s=1,v=20,Y=5,C=1;" + straddlingPayload + "\x1b\\"))

	screen.Write([]byte("\x1b[S"))

	placements := screen.GraphicsSnapshot().Placements()
	require.Len(t, placements, 2)
	require.Equal(t, graphics.PixelRect{X: 0, Y: 10, Width: 1, Height: 10}, placements[0].Destination(), "a placement contained in the margin must scroll")
	require.Equal(t, graphics.PixelRect{X: 0, Y: 5, Width: 1, Height: 20}, placements[1].Destination(), "a placement crossing the margin must remain fixed")
}

func TestScreenKittyPlacementScrollSkipsBottomEdgeOverflow(t *testing.T) {
	screen := NewScreen(1, 2)
	screen.SetGeometry(Geometry{Cols: 1, Rows: 2, PixelWidth: 10, PixelHeight: 20})
	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 1*10*4))
	screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=1,v=10,C=1;" + payload + "\x1b\\"))
	placement := screen.GraphicsSnapshot().Placements()[0]
	nearLimit := graphics.PixelRect{X: 0, Y: math.MaxInt64 - 11, Width: 1, Height: 10}
	require.NoError(t, screen.graphics.scene.UpdatePlacement(placement.ID(), graphics.PlacementSpec{Destination: nearLimit}))

	require.NotPanics(t, func() { screen.Write([]byte("\x1b[T")) })

	placement = screen.GraphicsSnapshot().Placements()[0]
	require.Equal(t, nearLimit, placement.Destination())
}

// Fragmented APCs reuse the Screen's escape buffer, so retained graphics state
// (assets and pending chunked uploads) must not alias it.
func TestScreenKittyFragmentedAPCsDoNotAliasEscapeBuffer(t *testing.T) {
	screen := NewScreen(16, 3)
	writeByteWise := func(data []byte) {
		for i := range data {
			screen.Write(data[i : i+1])
		}
	}
	enc := func(b ...byte) string { return base64.StdEncoding.EncodeToString(b) }
	writeByteWise([]byte("\x1b_Ga=t,i=1,f=32,s=1,v=1;" + enc(1, 2, 3, 4) + "\x1b\\"))
	// Chunked upload interleaved with other escape sequences reusing the buffer.
	writeByteWise([]byte("\x1b_Ga=t,i=2,f=32,s=1,v=1,m=1;" + enc(9, 9, 9, 9)[:4] + "\x1b\\"))
	writeByteWise([]byte("\x1b[1mtext\x1b[0m"))
	writeByteWise([]byte("\x1b_Gm=0;" + enc(9, 9, 9, 9)[4:] + "\x1b\\"))

	snapshot := screen.GraphicsSnapshot()
	require.NotNil(t, snapshot)
	var got [][]byte
	for _, asset := range snapshot.Assets() {
		got = append(got, asset.Bytes())
	}
	require.ElementsMatch(t, [][]byte{{1, 2, 3, 4}, {9, 9, 9, 9}}, got)
}

func screenAssetBytes(t *testing.T, screen *Screen) [][]byte {
	t.Helper()
	snapshot := screen.GraphicsSnapshot()
	require.NotNil(t, snapshot)
	var got [][]byte
	for _, asset := range snapshot.Assets() {
		got = append(got, asset.Bytes())
	}
	return got
}

// A callback may call Write re-entrantly; the inner Write must not clobber the
// reusable combine buffer the outer Write is still parsing.
func TestScreenWriteReentrantFromCallbackKeepsOuterStreamIntact(t *testing.T) {
	t.Run("split CSI then DA reply writes text", func(t *testing.T) {
		screen := NewScreen(40, 3)
		fired := 0
		screen.OnResponse = func([]byte) {
			fired++
			// Leave a partial escape, then complete it: the second inner
			// Write takes the combine path while the outer Write is mid-parse.
			screen.Write([]byte("\x1b["))
			screen.Write([]byte("1mZZZZZZZZZZ"))
		}
		screen.Write([]byte("\x1b[1"))
		screen.Write([]byte("m\x1b[cBCDEFGH"))
		require.Equal(t, 1, fired)
		require.Equal(t, "ZZZZZZZZZZBCDEFGH", strings.TrimRight(rowText(screen.Snapshot().Row(0)), " "))
	})
	t.Run("split APC response writes upload", func(t *testing.T) {
		screen := NewScreen(40, 3)
		inner := false
		screen.OnResponse = func([]byte) {
			if inner {
				return
			}
			inner = true
			for _, b := range []byte("\x1b_Ga=t,f=32,s=1,v=1;CQkJCQ==\x1b\\") {
				screen.Write([]byte{b})
			}
		}
		screen.Write([]byte("\x1b_Ga=t,i=1,f=32,s=1,v=1;AQID"))
		screen.Write([]byte("BA==\x1b\\XYZ"))
		require.Equal(t, "XYZ", strings.TrimRight(rowText(screen.Snapshot().Row(0)), " "))
		require.ElementsMatch(t, [][]byte{{1, 2, 3, 4}, {9, 9, 9, 9}}, screenAssetBytes(t, screen))
	})
}

// Base64 payloads padded with CR/LF decode into a buffer sized for the raw
// input. The scene must not retain that slack beyond its accounted bytes,
// otherwise untrusted output could hold memory past MaxEncodedBytes.
func TestScreenKittyNewlinePaddedPayloadRetainsOnlyAccountedBytes(t *testing.T) {
	const uploads, padding = 16, 1 << 20
	screen := NewScreen(16, 3)
	pad := strings.Repeat("\n", padding)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range uploads {
		screen.Write([]byte("\x1b_Ga=t,i=" + strconv.Itoa(i+1) + ",f=32,s=1,v=1;AQID" + pad + "BA==\x1b\\"))
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	require.Equal(t, uint64(4*uploads), screen.graphics.scene.Usage().EncodedBytes)
	for _, asset := range screenAssetBytes(t, screen) {
		require.Equal(t, []byte{1, 2, 3, 4}, asset)
	}
	// Untrimmed decode buffers would retain about 0.75 MiB per upload.
	growth := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	require.Less(t, growth, int64(4<<20), "heap retained by %d padded uploads", uploads)
	runtime.KeepAlive(screen)
}

// The Screen borrows the caller's Write buffer while parsing; nothing it
// retains may alias that buffer once Write returns.
func TestScreenKittyGraphicsDoesNotAliasCallerWriteBuffer(t *testing.T) {
	scribble := func(b []byte) {
		for i := range b {
			b[i] = 0xff
		}
	}
	t.Run("single-shot transmit and display", func(t *testing.T) {
		screen := NewScreen(16, 3)
		buf := []byte("\x1b_Ga=T,i=1,f=32,s=1,v=1;AQIDBA==\x1b\\")
		screen.Write(buf)
		scribble(buf)
		require.Equal(t, [][]byte{{1, 2, 3, 4}}, screenAssetBytes(t, screen))
	})
	t.Run("first and final chunk in one write", func(t *testing.T) {
		screen := NewScreen(16, 3)
		buf := []byte("\x1b_Ga=t,i=1,f=32,s=1,v=1,m=1;AQID\x1b\\\x1b_Gm=0;BA==\x1b\\")
		screen.Write(buf)
		scribble(buf)
		require.Equal(t, [][]byte{{1, 2, 3, 4}}, screenAssetBytes(t, screen))
	})
	t.Run("first chunk write then buffer reuse before final chunk", func(t *testing.T) {
		screen := NewScreen(16, 3)
		buf := []byte("\x1b_Ga=t,i=1,f=32,s=1,v=1,m=1;AQID\x1b\\")
		screen.Write(buf)
		scribble(buf)
		screen.Write([]byte("\x1b_Gm=0;BA==\x1b\\"))
		require.Equal(t, [][]byte{{1, 2, 3, 4}}, screenAssetBytes(t, screen))
	})
}

func TestScreenKittySingleColumnOrRowPlacement(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	payload := base64.StdEncoding.EncodeToString(buf.Bytes())
	// 4x4 image. Unknown pixel size uses a 1:2 cell; the 10x20 cell geometry
	// comes from SetGeometry. Without C=1 the cursor moves past the placement.
	tests := []struct {
		name             string
		geometry         bool
		commands         string
		cols, rows       int64
		wantCol, wantRow int
	}{
		{"columns only", false, "a=T,f=100,c=5;" + payload, 5, 3, 5, 2},
		{"rows only", false, "a=T,f=100,r=3;" + payload, 6, 3, 6, 2},
		{"zero rows is unset", false, "a=T,f=100,c=5,r=0;" + payload, 5, 3, 5, 2},
		{"zero columns is unset", false, "a=T,f=100,c=0,r=3;" + payload, 6, 3, 6, 2},
		{"known cell pixels", true, "a=T,f=100,c=4;" + payload, 4, 2, 4, 1},
		{"put existing image", false, "a=t,i=7,f=100;" + payload + "\x1b\\\x1b_Ga=p,i=7,q=2,c=5", 5, 3, 5, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen(100, 30)
			if tt.geometry {
				screen.SetGeometry(Geometry{Cols: 100, Rows: 30, PixelWidth: 1000, PixelHeight: 600})
			}
			screen.Write([]byte("\x1b_G" + tt.commands + "\x1b\\"))
			usage := screen.GraphicsSnapshot().Usage()
			require.Equal(t, uint64(1), usage.Assets)
			require.Equal(t, uint64(1), usage.Placements)
			cells := screen.GraphicsSnapshot().Placements()[0].Cells()
			require.Equal(t, tt.cols, cells.Width)
			require.Equal(t, tt.rows, cells.Height)
			require.Equal(t, tt.wantCol, screen.Col)
			require.Equal(t, tt.wantRow, screen.Row)
		})
	}
}

func TestScreenKittyCellScaledPlacementScrollsWithRegion(t *testing.T) {
	tests := []struct {
		name                 string
		control              string
		wantY                int64
		wantH                int64
		explicitC, explicitR bool
	}{
		// A 2x40 source natively spans rows 2-5 and would leave the 1-4
		// region; scaled to one 10px row it stays inside and scrolls.
		{"rows only scrolls inside region", "r=1", 10, 10, false, true},
		{"both scrolls inside region", "c=1,r=1", 10, 10, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen(10, 6)
			screen.SetGeometry(Geometry{Cols: 10, Rows: 6, PixelWidth: 100, PixelHeight: 60})
			payload := base64.RawStdEncoding.EncodeToString(make([]byte, 2*40*4))
			screen.Write([]byte("\x1b[2;5r\x1b[3;1H\x1b_Ga=T,i=1,f=32,s=2,v=40,C=1," + tt.control + ";" + payload + "\x1b\\"))
			before := screen.GraphicsSnapshot().Placements()
			require.Len(t, before, 1)
			require.Equal(t, int64(20), before[0].Destination().Y)
			require.Equal(t, tt.wantH, before[0].Destination().Height)

			// Scroll the region up by one line (SU).
			screen.Write([]byte("\x1b[1S"))
			after := screen.GraphicsSnapshot().Placements()
			require.Len(t, after, 1)
			require.Equal(t, tt.wantY, after[0].Destination().Y)
			require.Equal(t, tt.wantH, after[0].Destination().Height)
			require.Equal(t, tt.explicitC, after[0].ExplicitColumns())
			require.Equal(t, tt.explicitR, after[0].ExplicitRows())
		})
	}
}

func TestScreenKittyScrollbackPrunesGraphicsPastHistoryLimit(t *testing.T) {
	tests := []struct {
		name           string
		historyMaxRows int
		scrollLines    int
		wantAssets     uint64
		wantPlacements uint64
	}{
		{
			name:           "retained while still inside history window",
			historyMaxRows: 10,
			scrollLines:    6,
			wantAssets:     1,
			wantPlacements: 1,
		},
		{
			name:           "pruned once scrolled past history window",
			historyMaxRows: 10,
			scrollLines:    15,
			wantAssets:     0,
			wantPlacements: 0,
		},
		{
			name:           "pruned immediately on screen without history",
			historyMaxRows: 0,
			scrollLines:    4,
			wantAssets:     0,
			wantPlacements: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var screen *Screen
			if tt.historyMaxRows > 0 {
				screen = NewScreenWithHistory(10, 4, HistoryConfig{MaxRows: tt.historyMaxRows, ChunkRows: 4})
			} else {
				screen = NewScreen(10, 4)
			}
			screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 80})
			// Place a 1x1-cell image on row 1 (Y=0..20).
			screen.Write([]byte("\x1b[1;1H\x1b_Ga=T,i=1,f=24,s=1,v=1,c=1,r=1,C=1;AAAA\x1b\\"))
			require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)

			screen.Write([]byte("\x1b[4;1H" + strings.Repeat("\n", tt.scrollLines)))
			usage := screen.GraphicsSnapshot().Usage()
			require.Equal(t, tt.wantAssets, usage.Assets)
			require.Equal(t, tt.wantPlacements, usage.Placements)
		})
	}
}

func TestScreenKittyScrollbackEvictsOffscreenAssetsOnBudgetPressure(t *testing.T) {
	screen := NewScreenWithHistory(10, 4, HistoryConfig{MaxRows: 1000, ChunkRows: 16})
	screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 80})

	// Seed a tight graphics scene budget so we can test eviction without large allocations.
	screen.graphics = &screenGraphicsState{
		scene: graphics.NewScene(graphics.Limits{
			MaxAssets:                4,
			MaxEncodedBytes:          24,
			MaxDecodedPixels:         8,
			MaxEncodedBytesPerAsset:  12,
			MaxDecodedPixelsPerAsset: 4,
		}),
	}
	screen.graphics.kitty = kittygraphics.NewSession(screen.graphics.scene)

	var responses []string
	screen.OnResponse = func(b []byte) { responses = append(responses, string(b)) }

	payload := base64.RawStdEncoding.EncodeToString(make([]byte, 2*2*3)) // 12 bytes, 4 pixels
	// Upload 3 images (each 12 bytes, 4 pixels) scrolling each off-screen into history (Y < 0).
	// Total budget fits only 2 images (24 bytes, 8 pixels), so image #3 must evict #1, and #4 evicts #2.
	for i := 1; i <= 4; i++ {
		cmd := fmt.Sprintf("\x1b[1;1H\x1b_Ga=T,i=%d,f=24,s=2,v=2,c=1,r=1,C=1;%s\x1b\\", i, payload)
		screen.Write([]byte(cmd))
		if i < 4 {
			screen.Write([]byte("\x1b[4;1H\n\n"))
		}
	}

	require.Equal(t, []string{
		"\x1b_Gi=1;OK\x1b\\",
		"\x1b_Gi=2;OK\x1b\\",
		"\x1b_Gi=3;OK\x1b\\",
		"\x1b_Gi=4;OK\x1b\\",
	}, responses)
	visible := screen.GraphicsSnapshot().VisiblePixelFragments(graphics.PixelRect{Width: 100, Height: 80})
	require.Len(t, visible, 1, "newest live screenshot must remain visible after evicting scrolled-off history")
}

func TestScreenKittyAnswersRejectedKeys(t *testing.T) {
	screen := NewScreen(8, 3)
	var responses []string
	screen.OnResponse = func(response []byte) { responses = append(responses, string(response)) }

	screen.Write([]byte("\x1b_Ga=t,i=1,I=2;\x1b\\"))
	screen.Write([]byte("\x1b_Ga=t,f=8,i=3;AAAA\x1b\\"))
	screen.Write([]byte("\x1b_Ga=t,i=4,s=x;AAAA\x1b\\"))

	require.Equal(t, []string{"\x1b_Gi=1,I=2;EINVAL\x1b\\", "\x1b_Gi=3;EINVAL\x1b\\"}, responses)
}

// scrollbackGraphicsScreen returns a 10x4 screen with 10x10 pixel cells holding
// one image per z value: 1 entirely in scrollback (ending exactly at the top
// edge), 2 straddling the top edge and 3 on the screen.
func scrollbackGraphicsScreen(t *testing.T) *Screen {
	t.Helper()
	screen := NewScreenWithHistory(10, 4, HistoryConfig{MaxRows: 100})
	screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 40})
	screen.Write([]byte("\x1b_Ga=t,i=1,f=32,s=1,v=1;AQIDBA\x1b\\"))
	screen.Write([]byte("\x1b_Ga=p,i=1,p=1,c=1,r=1,z=1,C=1;\x1b\\\r\n"))
	screen.Write([]byte("\x1b_Ga=p,i=1,p=2,c=1,r=2,z=2,C=1;\x1b\\"))
	screen.Write([]byte("\x1b[4;1H\n\n")) // scroll two rows into history
	screen.Write([]byte("\x1b_Ga=p,i=1,p=3,c=1,r=1,z=3,C=1;\x1b\\"))
	require.Equal(t, map[int64]int64{1: -20, 2: -10, 3: 30}, placementTops(screen))
	return screen
}

// placementTops maps each placement's z to its top pixel row.
func placementTops(screen *Screen) map[int64]int64 {
	tops := map[int64]int64{}
	for _, placement := range screen.GraphicsSnapshot().Placements() {
		tops[placement.Layer()] = placement.Destination().Y
	}
	return tops
}

func TestScreenEraseKeepsScrollbackImages(t *testing.T) {
	for name, sequence := range map[string]string{
		"delete default": "\x1b_Ga=d\x1b\\",
		"delete d=a":     "\x1b_Ga=d,d=a\x1b\\",
		"delete d=A":     "\x1b_Ga=d,d=A\x1b\\",
		"ED 2":           "\x1b[2J",
	} {
		t.Run(name, func(t *testing.T) {
			screen := scrollbackGraphicsScreen(t)
			screen.Write([]byte(sequence))
			require.Equal(t, map[int64]int64{1: -20}, placementTops(screen))
			require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Assets)
			// The image id still resolves for a later put.
			screen.Write(screenKittyPutAPC(1))
			require.Equal(t, uint64(2), screen.GraphicsSnapshot().Usage().Placements)
		})
	}
}

func TestScreenEraseOnAlternateScreenKeepsPrimaryImages(t *testing.T) {
	for _, sequence := range []string{"\x1b_Ga=d,d=A\x1b\\", "\x1b[2J"} {
		screen := scrollbackGraphicsScreen(t)
		screen.Write([]byte("\x1b[?1049h\x1b[H"))
		screen.Write(screenKittyImageAPC("T"))
		screen.Write([]byte(sequence))
		require.Zero(t, screen.GraphicsSnapshot().Usage().Placements, "%q", sequence)
		screen.Write([]byte("\x1b[?1049l"))
		require.Equal(t, map[int64]int64{1: -20, 2: -10, 3: 30}, placementTops(screen), "%q", sequence)
	}
}

// Without a pixel size every placement sits at the origin, even after scrolling.
func TestScreenEraseWithoutPixelGeometryDeletesPlacements(t *testing.T) {
	for _, sequence := range []string{"\x1b_Ga=d\x1b\\", "\x1b_Ga=d,d=A\x1b\\", "\x1b[2J"} {
		screen := NewScreenWithHistory(10, 4, HistoryConfig{MaxRows: 100})
		screen.Write(screenKittyImageAPC("T"))
		screen.Write([]byte("\x1b[4;1H\n\n\n\n\n"))
		screen.Write([]byte(sequence))
		require.Zero(t, screen.GraphicsSnapshot().Usage().Placements, "%q", sequence)
	}
}

// ED 3 removes the images which are entirely in scrollback, and only their
// placements: the data stays and the placement ids are free again.
func TestScreenEraseScrollbackImages(t *testing.T) {
	screen := scrollbackGraphicsScreen(t)
	screen.Write([]byte("\x1b[?1049h\x1b[3J\x1b[?1049l"))
	require.Equal(t, map[int64]int64{1: -20, 2: -10, 3: 30}, placementTops(screen))
	screen.Write([]byte("\x1b[3J"))
	require.Equal(t, map[int64]int64{2: -10, 3: 30}, placementTops(screen))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Assets)
	screen.Write([]byte("\x1b_Ga=p,i=1,p=1,z=4,C=1;\x1b\\"))
	require.Equal(t, map[int64]int64{2: -10, 3: 30, 4: 30}, placementTops(screen))
}

func TestScreenEraseScrollbackKeepsPendingUpload(t *testing.T) {
	screen := NewScreen(8, 3)
	screen.Write([]byte("\x1b_Ga=T,i=2,f=32,s=1,v=1,m=1,C=1;AQ\x1b\\"))
	screen.Write([]byte("\x1b[3J"))
	screen.Write([]byte("\x1b_Gm=0;IDBA\x1b\\"))
	require.Equal(t, uint64(1), screen.GraphicsSnapshot().Usage().Placements)
}

// An application repainting its whole transcript deletes the images, clears the
// screen and the scrollback, then writes everything again.
func TestScreenRepaintAfterEraseScrollbackKeepsOneCopy(t *testing.T) {
	const lines, every = 100, 20
	screen := NewScreenWithHistory(20, 5, HistoryConfig{MaxRows: 1000})
	screen.SetGeometry(Geometry{Cols: 20, Rows: 5, PixelWidth: 200, PixelHeight: 50})
	paint := func() {
		for k := range lines {
			screen.Write([]byte(fmt.Sprintf("\r\nL%03d ", k)))
			if k%every == 0 {
				screen.Write([]byte(fmt.Sprintf("\x1b_Ga=T,f=32,s=1,v=1,c=1,r=1,z=%d,C=1;AQIDBA\x1b\\", k)))
			}
		}
	}
	paint()
	var newest RowID
	for range 3 {
		screen.Write([]byte("\x1b_Ga=d\x1b\\\x1b[2J\x1b[3J\x1b[H"))
		paint()

		view := screen.History().View()
		var text []string
		require.NoError(t, view.Range(func(row []renderer.Cell) bool {
			text = append(text, strings.TrimSpace(rowText(row)))
			return true
		}))
		for y := range screen.Rows() {
			text = append(text, strings.TrimSpace(rowText(screen.RowCells(y))))
		}
		// The first row of the paint is the blank one its leading CR LF left.
		require.Len(t, text, lines+1)
		for k := range lines {
			require.Equal(t, fmt.Sprintf("L%03d", k), text[k+1])
		}
		tops := placementTops(screen)
		require.Len(t, tops, lines/every)
		require.Equal(t, uint64(lines/every), screen.GraphicsSnapshot().Usage().Placements)
		for z, top := range tops {
			require.Equal(t, int64(z+1), int64(view.Len())+top/10, "image of line %d", z)
		}

		require.Greater(t, view.RowID(0), newest)
		for y := 1; y < view.Len(); y++ {
			require.Greater(t, view.RowID(y), view.RowID(y-1))
		}
		newest = slices.Max(screen.RowIDs())
	}
}

// A repaint leaves the images it deleted behind, unreachable without an image id.
// They go first when the budget fills, so every picture of the new copy stays.
func TestScreenRepaintsKeepAllImagesUnderBudget(t *testing.T) {
	for name, tt := range map[string]struct {
		images, repaints int
		maxAssets        uint64 // 0 is the default budget
	}{
		"one repaint, tight budget":    {images: 30, repaints: 1, maxAssets: 45},
		"ten repaints, default budget": {images: 100, repaints: 10},
	} {
		t.Run(name, func(t *testing.T) {
			screen := NewScreenWithHistory(20, 5, HistoryConfig{MaxRows: 1000})
			screen.SetGeometry(Geometry{Cols: 20, Rows: 5, PixelWidth: 200, PixelHeight: 50})
			scene := graphics.NewScene(graphics.Limits{MaxAssets: tt.maxAssets})
			screen.graphics = &screenGraphicsState{scene: scene, kitty: kittygraphics.NewSession(scene)}
			paint := func() {
				for range tt.images {
					screen.Write([]byte("\x1b_Ga=T,f=32,s=1,v=1,c=1,r=1,C=1;AQIDBA\x1b\\\r\n\r\n"))
				}
			}
			paint()
			for range tt.repaints {
				screen.Write([]byte("\x1b_Ga=d\x1b\\\x1b[2J\x1b[3J\x1b[H"))
				paint()
			}
			require.Equal(t, uint64(tt.images), screen.GraphicsSnapshot().Usage().Placements)
		})
	}
}

// Images move no further than the text: a count above the region height, the
// largest included, acts as that height.
func TestScreenOversizedScrollMovesImagesByRegionHeight(t *testing.T) {
	const huge = "9223372036854775807"
	for _, tt := range []struct {
		setup, final string
		height       int
	}{
		{"", "S", 4},
		{"", "T", 4},
		{"\x1b[2;3r", "S", 2},
		{"\x1b[2;3r", "T", 2},
		{"\x1b[2;1H", "L", 3},
		{"\x1b[2;1H", "M", 3},
	} {
		run := func(count string) (map[int64]int64, []string) {
			screen := scrollbackGraphicsScreen(t)
			// z=5 lies inside every region above.
			screen.Write([]byte("\x1b[2;1H\x1b_Ga=p,i=1,p=5,c=1,r=1,z=5,C=1;\x1b\\" + tt.setup))
			screen.Write([]byte("\x1b[" + count + tt.final))
			var text []string
			for y := range screen.Rows() {
				text = append(text, rowText(screen.RowCells(y)))
			}
			return placementTops(screen), text
		}
		wantTops, wantText := run(strconv.Itoa(tt.height))
		for _, count := range []string{"100", huge} {
			tops, text := run(count)
			require.Equal(t, wantTops, tops, "%q CSI %s %s", tt.setup, count, tt.final)
			require.Equal(t, wantText, text)
		}
	}
}

// An image keeps its line when the line goes to history, also when the scroll is
// asked for more rows than there are, by CSI S or by an image taller than the
// screen.
func TestScreenOversizedScrollKeepsImagesOnTheirLine(t *testing.T) {
	for name, sequence := range map[string]string{
		"CSI S":      "\x1b[100S",
		"tall image": "\x1b[4;1H\x1b_Ga=T,f=32,s=1,v=1,c=1,r=60,z=99;AQIDBA\x1b\\",
	} {
		t.Run(name, func(t *testing.T) {
			screen := NewScreenWithHistory(10, 4, HistoryConfig{MaxRows: 100})
			screen.SetGeometry(Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 40})
			for k := range 8 {
				screen.Write([]byte(fmt.Sprintf("\r\nL%d ", k)))
				screen.Write([]byte(fmt.Sprintf("\x1b_Ga=T,f=32,s=1,v=1,c=1,r=1,z=%d,C=1;AQIDBA\x1b\\", k)))
			}
			screen.Write([]byte(sequence))
			view := screen.History().View()
			tops := placementTops(screen)
			if top, tall := tops[99]; tall { // drawn on the last line
				require.Equal(t, "L7", strings.TrimSpace(rowText(view.Row(view.Len()+int(top/10)))))
				delete(tops, 99)
			}
			require.Len(t, tops, 8)
			for z, top := range tops {
				row := view.Len() + int(top/10)
				require.Less(t, row, view.Len(), "image %d is in history", z)
				require.Equal(t, fmt.Sprintf("L%d", z), strings.TrimSpace(rowText(view.Row(row))), "image %d", z)
			}
		})
	}
}

// Rows which a resize moves to history take the primary screen's images along.
func TestScreenResizeMovesImagesWithHistoryRows(t *testing.T) {
	setGeometry := func(cols, rows, width, height int) func(*Screen) {
		return func(s *Screen) {
			s.SetGeometry(Geometry{Cols: cols, Rows: rows, PixelWidth: width, PixelHeight: height})
		}
	}
	resize := func(cols, rows int) func(*Screen) {
		return func(s *Screen) { s.Resize(cols, rows) }
	}
	moved := map[int64]int64{1: -40, 2: -30, 3: 10}
	unmoved := map[int64]int64{1: -20, 2: -10, 3: 30}
	for name, tt := range map[string]struct {
		limits    *HistoryConfig
		text      string // written on the cursor's row before the resize
		alternate bool
		resize    func(*Screen)
		want      map[int64]int64
	}{
		"SetGeometry shorter":   {resize: setGeometry(10, 2, 100, 20), want: moved},
		"Resize shorter":        {resize: resize(10, 2), want: moved},
		"SetGeometry alternate": {alternate: true, resize: setGeometry(10, 2, 100, 20), want: moved},
		"Resize alternate":      {alternate: true, resize: resize(10, 2), want: moved},
		// Images are not rescaled: they move by the rows they were placed with.
		"cell size changes":    {resize: setGeometry(10, 2, 100, 40), want: moved},
		"pixel size dropped":   {resize: setGeometry(10, 2, 0, 0), want: moved},
		"SetGeometry reflow":   {text: "abcdefgh", resize: setGeometry(5, 4, 50, 40), want: map[int64]int64{1: -30, 2: -20, 3: 20}},
		"Resize reflow":        {text: "abcdefgh", resize: resize(5, 4), want: map[int64]int64{1: -30, 2: -20, 3: 20}},
		"SetGeometry taller":   {resize: setGeometry(10, 6, 100, 60), want: unmoved},
		"Resize taller":        {resize: resize(10, 6), want: unmoved},
		"history row limit":    {limits: &HistoryConfig{MaxRows: 2}, resize: resize(10, 2), want: map[int64]int64{2: -30, 3: 10}},
		"history disabled":     {limits: &HistoryConfig{}, resize: resize(10, 2), want: map[int64]int64{3: 10}},
		"no history row limit": {limits: &HistoryConfig{MaxBytes: 1 << 20}, resize: resize(10, 2), want: moved},
	} {
		t.Run(name, func(t *testing.T) {
			screen := scrollbackGraphicsScreen(t)
			if tt.limits != nil {
				require.NoError(t, screen.History().SetLimits(*tt.limits))
			}
			screen.Write([]byte(tt.text))
			if tt.alternate {
				screen.Write([]byte("\x1b[?1049h\x1b[4;1H"))
				screen.Write(screenKittyImageAPC("T"))
			}
			tt.resize(screen)
			if tt.alternate {
				require.Equal(t, map[int64]int64{0: 30}, placementTops(screen), "alternate images")
				screen.Write([]byte("\x1b[?1049l"))
			}
			require.Equal(t, tt.want, placementTops(screen))
		})
	}
}

// An image whose top row is on the screen follows that row through the reflow.
func TestScreenResizeReflowImagesFollowTheirRow(t *testing.T) {
	// The image is placed on the row of IMG.
	const image = "IMG\x1b_Ga=T,f=32,s=1,v=1,c=1,r=1,z=1,C=1;AQIDBA\x1b\\"
	const above = "abcdefghi\r\n" + image + "\r\nx\r\n$"
	const around = "abcdefghi\r\n" + image + "\r\nklmnopqrs\r\n$"
	const continued = "abcdefghij" + image + "\r\n$"
	for name, tt := range map[string]struct {
		cols, toCols, rows int
		history, alternate bool
		text               string
		want               map[int64]int64
	}{
		"wraps above":                    {cols: 10, toCols: 3, rows: 4, history: true, text: above, want: map[int64]int64{1: 10}},
		"wraps above, no history":        {cols: 10, toCols: 3, rows: 4, text: above, want: map[int64]int64{1: 10}},
		"wraps above, alternate":         {cols: 10, toCols: 3, rows: 4, history: true, alternate: true, text: above, want: map[int64]int64{1: 10}},
		"wraps above and below":          {cols: 10, toCols: 3, rows: 8, history: true, text: around, want: map[int64]int64{1: 30}},
		"row goes to history":            {cols: 10, toCols: 3, rows: 4, history: true, text: around, want: map[int64]int64{1: -10}},
		"row leaves without history":     {cols: 10, toCols: 3, rows: 4, text: around, want: map[int64]int64{}},
		"join above":                     {cols: 3, toCols: 10, rows: 6, history: true, text: "abcdefghi\r\n" + image + "\r\n$", want: map[int64]int64{1: 10}},
		"continuation row wraps further": {cols: 10, toCols: 5, rows: 4, history: true, text: continued, want: map[int64]int64{1: 20}},
		"end of the line cut off":        {cols: 10, toCols: 5, rows: 2, history: true, text: continued[:len(continued)-3] + "\x1b[H", want: map[int64]int64{1: 10}},
		// Each wide character which does not fit leaves a blank cell at the edge.
		"wide characters wrap":   {cols: 5, toCols: 2, rows: 8, text: "abcd界cd界x\x1b[3;1H" + image[3:], want: map[int64]int64{1: 40}},
		"continuation row joins": {cols: 10, toCols: 20, rows: 4, history: true, text: continued, want: map[int64]int64{1: 0}},
	} {
		t.Run(name, func(t *testing.T) {
			screen := NewScreen(tt.cols, tt.rows)
			if tt.history {
				screen = NewScreenWithHistory(tt.cols, tt.rows, HistoryConfig{MaxRows: 100})
			}
			geometry := func(cols int) Geometry {
				return Geometry{Cols: cols, Rows: tt.rows, PixelWidth: cols * 10, PixelHeight: tt.rows * 10}
			}
			screen.SetGeometry(geometry(tt.cols))
			screen.Write([]byte(tt.text))
			if tt.alternate {
				screen.Write([]byte("\x1b[?1049h"))
			}
			screen.SetGeometry(geometry(tt.toCols))
			if tt.alternate {
				screen.Write([]byte("\x1b[?1049l"))
			}
			require.Equal(t, tt.want, placementTops(screen))
		})
	}
}

// Rows scrolled off the alternate screen take their images with them, whatever
// the primary screen holds in history.
func TestScreenAlternateScrollDropsImages(t *testing.T) {
	screen := scrollbackGraphicsScreen(t)
	screen.Write([]byte("\x1b[?1049h\x1b[H"))
	screen.Write(screenKittyImageAPC("T"))
	screen.Write([]byte("\x1b[4;1H\n"))
	require.Empty(t, placementTops(screen))
}

// Without a history, images leave with their rows; without a pixel size they
// stay at the origin.
func TestScreenResizeImagesWithoutHistoryOrPixels(t *testing.T) {
	for name, tt := range map[string]struct {
		geometry Geometry
		want     map[int64]int64
	}{
		"no history": {Geometry{Cols: 10, Rows: 4, PixelWidth: 100, PixelHeight: 40}, map[int64]int64{2: 10}},
		"no pixels":  {Geometry{Cols: 10, Rows: 4}, map[int64]int64{1: 0, 2: 0}},
	} {
		t.Run(name, func(t *testing.T) {
			screen := NewScreen(10, 4)
			screen.SetGeometry(tt.geometry)
			screen.Write([]byte("\x1b_Ga=T,i=1,f=32,s=1,v=1,c=1,r=1,z=1,C=1;AQIDBA\x1b\\"))
			screen.Write([]byte("\x1b[4;1H\x1b_Ga=T,i=2,f=32,s=1,v=1,c=1,r=1,z=2,C=1;AQIDBA\x1b\\"))
			screen.Resize(10, 2)
			require.Equal(t, tt.want, placementTops(screen))
		})
	}
}

package kittygraphics

import (
	"encoding/base64"
	"errors"
	"slices"
	"testing"

	"bnema.dev/libnefer/vt/graphics"
)

// rgba is the base64 payload of a blank RGBA image of the given pixel count.
func rgba(pixels int) string {
	return base64.StdEncoding.EncodeToString(make([]byte, 4*pixels))
}

// send feeds one APC and returns the response bytes and the error.
func send(s *Session, header, payload string) (string, error) {
	result, err := s.Feed(apc(header, payload))
	return string(result.Bytes()), err
}

func mustSend(t *testing.T, s *Session, header, payload string) {
	t.Helper()
	if _, err := send(s, header, payload); err != nil {
		t.Fatalf("%s: %v", header, err)
	}
}

// A put with the same i and p replaces the placement; an omitted z is 0.
func TestRePutWithoutZResetsLayer(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=p,i=1,p=1,z=5", "")
	mustSend(t, s, "a=p,i=1,p=1", "")
	got := scene.Snapshot().Placements()
	if len(got) != 1 || got[0].Layer() != 0 {
		t.Fatalf("placements = %#v, want one at z=0", got)
	}
}

// x, y, w and h default to 0, and a zero w or h selects the rest of the image.
func TestSourceRectDefaultsToRestOfImage(t *testing.T) {
	for _, tt := range []struct {
		keys string
		want graphics.PixelRect
	}{
		{"x=1", graphics.PixelRect{X: 1, Width: 3, Height: 2}},
		{"y=1", graphics.PixelRect{Y: 1, Width: 4, Height: 1}},
		{"w=0,h=0", graphics.PixelRect{Width: 4, Height: 2}},
		{"x=3,y=1,w=0,h=0", graphics.PixelRect{X: 3, Y: 1, Width: 1, Height: 1}},
		{"x=1,w=2", graphics.PixelRect{X: 1, Width: 2, Height: 2}},
	} {
		t.Run(tt.keys, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=T,i=1,f=32,s=4,v=2,"+tt.keys, rgba(8))
			got := scene.Snapshot().Placements()
			if len(got) != 1 || got[0].Source() != tt.want {
				t.Fatalf("placements = %#v, want source %#v", got, tt.want)
			}
		})
	}
}

// d=I with p removes that placement only; the data goes with the last one.
func TestDeleteImageDataKeepsOtherPlacements(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=p,i=1,p=1", "")
	mustSend(t, s, "a=p,i=1,p=2", "")

	mustSend(t, s, "a=d,d=I,i=1,p=2", "")
	if got := scene.Usage(); got.Assets != 1 || got.Placements != 1 {
		t.Fatalf("after first delete: %#v", got)
	}
	if _, ok := s.Placement(1, 1); !ok {
		t.Fatal("other placement was deleted")
	}
	mustSend(t, s, "a=d,d=I,i=1,p=1", "")
	if got := scene.Usage(); got != (graphics.Usage{}) {
		t.Fatalf("after last delete: %#v", got)
	}
	if _, ok := s.Image(1); ok {
		t.Fatal("image mapping survived its data")
	}
}

// Continuation chunks carry only m and q, so a rejection is answered for the
// image named by the first chunk, subject to the latest q.
func TestRejectedContinuationAnswersTheUpload(t *testing.T) {
	for _, tt := range []struct {
		name   string
		limits Limits
		first  string
		next   string
		want   string
	}{
		{"too many chunks", Limits{MaxChunks: 1}, "i=3", "m=1", "\x1b_Gi=3;EINVAL\x1b\\"},
		{"too many bytes", Limits{MaxUploadBytes: 6}, "i=3", "m=0", "\x1b_Gi=3;E2BIG\x1b\\"},
		{"image number", Limits{MaxChunks: 1}, "I=8", "m=0", "\x1b_Gi=1,I=8;EINVAL\x1b\\"},
		{"quiet on first chunk", Limits{MaxChunks: 1}, "i=3,q=2", "m=0", ""},
		{"quiet on last chunk", Limits{MaxChunks: 1}, "i=3", "m=0,q=2", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := NewSession(graphics.NewScene(graphics.Limits{}), tt.limits)
			mustSend(t, s, "a=t,f=32,s=1,v=1,m=1,"+tt.first, "AAAA")
			got, err := send(s, tt.next, "AAAA")
			if err == nil || got != tt.want {
				t.Fatalf("response = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// I= refers to the newest image with that number, so an older one is reachable
// again once the newer one is gone.
func TestImageNumberFallsBackToOlderImage(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	for range 3 {
		mustSend(t, s, "a=t,I=9,f=32,s=1,v=1", rgba(1))
	}
	for _, want := range []string{"\x1b_Gi=3,I=9;OK\x1b\\", "\x1b_Gi=2,I=9;OK\x1b\\", "\x1b_Gi=1,I=9;OK\x1b\\"} {
		if got, err := send(s, "a=p,I=9", ""); got != want {
			t.Fatalf("put = %q, %v; want %q", got, err, want)
		}
		mustSend(t, s, "a=d,d=N,I=9", "")
	}
	if _, err := send(s, "a=p,I=9", ""); err == nil {
		t.Fatal("put of a deleted image number succeeded")
	}
}

// A response names the placement id when the command gave one.
func TestResponseCarriesPlacementID(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	mustSend(t, s, "a=t,i=99,f=32,s=1,v=1", rgba(1))
	for _, tt := range []struct{ header, payload, want string }{
		{"a=p,i=99,p=17", "", "\x1b_Gi=99,p=17;OK\x1b\\"},
		{"a=p,i=99,p=18,x=5", "", "\x1b_Gi=99,p=18;EINVAL\x1b\\"},
		{"a=p,i=99,p=0", "", "\x1b_Gi=99;OK\x1b\\"},
		{"a=T,I=13,p=4,f=32,s=1,v=1", rgba(1), "\x1b_Gi=1,I=13,p=4;OK\x1b\\"},
	} {
		if got, _ := send(s, tt.header, tt.payload); got != tt.want {
			t.Errorf("%s: response = %q, want %q", tt.header, got, tt.want)
		}
	}
}

// A placement without p is separate from every placement with one, even when
// its session-local id matches.
func TestExplicitPlacementDoesNotReplaceUnnamedOne(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=T,i=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=p,i=1,p=1", "")
	if got := scene.Usage().Placements; got != 2 {
		t.Fatalf("placements = %d, want 2", got)
	}
	mustSend(t, s, "a=d,d=i,i=1,p=1", "")
	if got := scene.Usage().Placements; got != 1 {
		t.Fatalf("placements after deleting p=1 = %d, want the unnamed one", got)
	}
	mustSend(t, s, "a=d,d=i,i=1,p=1", "")
	if got := scene.Usage().Placements; got != 1 {
		t.Fatalf("p=1 deleted the unnamed placement")
	}
}

// A rejected a=T must not cost the client the image it meant to replace.
func TestUnsupportedReplacementKeepsOldImage(t *testing.T) {
	for _, key := range []string{"P=2", "H=1", "V=1"} {
		t.Run(key, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
			before := scene.Snapshot()
			got, _ := send(s, "a=T,i=1,f=32,s=1,v=1,"+key, rgba(1))
			if got != "\x1b_Gi=1;ENOTSUP\x1b\\" {
				t.Fatalf("response = %q", got)
			}
			if scene.Snapshot().Generation() != before.Generation() {
				t.Fatalf("scene changed: %#v", scene.Usage())
			}
			if _, ok := s.Placement(1, 1); !ok {
				t.Fatal("old placement is gone")
			}
		})
	}
}

// A source rectangle which passes the image edge shows the part inside it.
func TestSourceRectIsClampedToTheImage(t *testing.T) {
	for _, tt := range []struct {
		keys string
		want graphics.PixelRect
	}{
		{"w=9", graphics.PixelRect{Width: 4, Height: 2}},
		{"x=3,y=1,w=9,h=9", graphics.PixelRect{X: 3, Y: 1, Width: 1, Height: 1}},
	} {
		scene := graphics.NewScene(graphics.Limits{})
		s := NewSession(scene)
		mustSend(t, s, "a=T,i=1,f=32,s=4,v=2,"+tt.keys, rgba(8))
		got := scene.Snapshot().Placements()[0]
		if got.Source() != tt.want || got.Destination().Width != tt.want.Width || got.Destination().Height != tt.want.Height {
			t.Errorf("%s: placement = %#v, want source %#v", tt.keys, got, tt.want)
		}
	}
	for _, keys := range []string{"x=4", "y=2", "x=9,w=1"} {
		s := NewSession(graphics.NewScene(graphics.Limits{}))
		if _, err := send(s, "a=T,i=1,f=32,s=4,v=2,"+keys, rgba(8)); !errors.Is(err, graphics.ErrInvalidPlacement) {
			t.Errorf("%s: error = %v", keys, err)
		}
	}
}

// Sending an image again by id keeps its number and its age among that number.
func TestRetransmissionKeepsImageNumber(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	mustSend(t, s, "a=t,I=9,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=t,I=9,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=t,i=2,f=32,s=1,v=1", rgba(1))
	if got, err := send(s, "a=p,I=9", ""); got != "\x1b_Gi=2,I=9;OK\x1b\\" {
		t.Fatalf("put = %q, %v", got, err)
	}
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	if got, err := send(s, "a=p,I=9", ""); got != "\x1b_Gi=2,I=9;OK\x1b\\" {
		t.Fatalf("put after resending the older one = %q, %v", got, err)
	}
}

// The byte limit, not the chunk count, decides how large an image may be.
func TestFullHDImageInProtocolSizedChunks(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	payload := rgba(1920 * 1080)
	header := "a=T,i=1,f=32,s=1920,v=1080,"
	for len(payload) > 4096 {
		mustSend(t, s, header+"m=1", payload[:4096])
		payload, header = payload[4096:], ""
	}
	mustSend(t, s, "m=0", payload)
	if got := scene.Usage(); got.Assets != 1 || got.EncodedBytes != 1920*1080*4 {
		t.Fatalf("usage = %#v", got)
	}
}

// A pending transfer keeps its bytes and nothing per chunk, and a flood of
// tiny chunks still ends.
func TestTinyChunksKeepOnlyTheirBytes(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1,m=1", "")
	chunks := uint64(1)
	for range 10000 {
		mustSend(t, s, "m=1", "")
		mustSend(t, s, "m=1", "A")
		chunks += 2
	}
	if len(s.upload.payload) != 10000 || cap(s.upload.payload) > 20000 {
		t.Fatalf("kept %d/%d bytes", len(s.upload.payload), cap(s.upload.payload))
	}
	for ; chunks < DefaultMaxChunks; chunks++ {
		mustSend(t, s, "m=1", "")
	}
	if _, err := send(s, "m=1", ""); !errors.Is(err, ErrTooManyChunks) || s.upload != nil {
		t.Fatalf("error = %v", err)
	}
}

// Delete commands are never answered, whether they succeed or not.
func TestDeleteIsNeverAnswered(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	for _, header := range []string{"a=d,i=1", "a=d,d=i,i=1", "a=d,d=I,i=1", "a=d,d=i,i=5", "a=d,d=p,i=1", "a=d,d=A,i=1", "a=d,i=1,t=f"} {
		if got, _ := send(s, header, ""); got != "" {
			t.Errorf("%s: response = %q", header, got)
		}
	}
}

// P, H and V at their default of 0 ask for nothing relative.
func TestZeroRelativeKeysAreAccepted(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=T,i=1,f=32,s=1,v=1,P=0,H=0,V=0", rgba(1))
	mustSend(t, s, "a=p,i=1,p=2,P=0,H=0,V=0", "")
	mustSend(t, s, "a=T,i=1,f=32,s=1,v=1,P=0,H=0,V=0", rgba(1))
	if got := scene.Usage().Placements; got != 1 {
		t.Fatalf("placements = %d", got)
	}
}

// d=n and d=N select the newest image with the number I; d=i and d=I select by
// the i key alone.
func TestDeleteByImageNumber(t *testing.T) {
	for _, tt := range []struct {
		keys               string
		assets, placements uint64
	}{
		{"d=n,I=9", 2, 1},
		{"d=N,I=9", 1, 1},
		{"d=n,I=9,p=2", 2, 2},
		{"d=N,I=9,p=2", 2, 2},
		{"d=n,I=9,p=7", 2, 3},
		{"d=N,I=9,p=7", 2, 3},
		{"d=n,I=4", 2, 3},
		{"d=n,i=2", 2, 3},
		{"d=N,i=2", 2, 3},
		{"d=i,I=9", 2, 3},
		{"d=I,I=9", 2, 3},
	} {
		t.Run(tt.keys, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=t,I=9,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=t,I=9,f=32,s=1,v=1", rgba(1))
			for _, put := range []string{"i=1,p=1", "i=2,p=1", "i=2,p=2"} {
				mustSend(t, s, "a=p,"+put, "")
			}
			_, _ = send(s, "a=d,"+tt.keys, "")
			if got := scene.Usage(); got.Assets != tt.assets || got.Placements != tt.placements {
				t.Fatalf("usage = %#v", got)
			}
		})
	}
}

// d=I with a placement which does not exist frees nothing.
func TestDeleteDataOfMissingPlacement(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	before := scene.Generation()
	result, err := s.Feed(apc("a=d,d=I,i=1,p=5", ""))
	if err != nil || len(result.Mutations) != 0 || scene.Generation() != before {
		t.Fatalf("result = %#v, %v", result, err)
	}
	if _, ok := s.Image(1); !ok {
		t.Fatal("image was freed")
	}
}

// i with I, and an unknown format, are answered; other malformed keys are not.
func TestRejectedKeysAreAnswered(t *testing.T) {
	for _, tt := range []struct{ header, want string }{
		{"a=t,i=1,I=2", "\x1b_Gi=1,I=2;EINVAL\x1b\\"},
		{"a=d,i=1,I=2", "\x1b_Gi=1,I=2;EINVAL\x1b\\"},
		{"a=t,i=1,I=2,q=2", ""},
		{"a=t,f=8,i=1", "\x1b_Gi=1;EINVAL\x1b\\"},
		{"a=q,i=1,f=8", "\x1b_Gi=1;EINVAL\x1b\\"},
		{"a=t,f=8,i=1,q=2", ""},
		{"a=t,f=8", ""},
		{"a=t,i=1,f=x", ""},
		{"a=t,i=1,q=7", ""},
		{"a=t,i=1,f=8,s=x", ""},
	} {
		scene := graphics.NewScene(graphics.Limits{})
		got, err := send(NewSession(scene), tt.header, rgba(1))
		if err == nil || got != tt.want || scene.Usage() != (graphics.Usage{}) {
			t.Errorf("%s: response = %q, %v; want %q", tt.header, got, err, tt.want)
		}
	}
}

// d=a and d=A select the placements reaching below the top edge. d=A also frees
// the data no remaining placement uses, and only that.
func TestDeleteAllKeepsPlacementsAboveScreen(t *testing.T) {
	for _, header := range []string{"a=d", "a=d,d=a", "a=d,d=A"} {
		t.Run(header, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			// 1: shared by a placement above and one on screen.
			// 2: on screen only. 3: above only. 4: never placed.
			for _, image := range []string{"i=1", "i=2", "i=3", "i=4"} {
				mustSend(t, s, "a=t,f=32,s=1,v=1,"+image, rgba(1))
			}
			mustSend(t, s, "a=p,i=1,p=1,z=1", "")
			mustSend(t, s, "a=p,i=3,p=1,z=3", "")
			// Move what exists so far just above the top edge.
			for _, placement := range scene.Snapshot().Placements() {
				destination := placement.Destination()
				destination.Y = -destination.Height
				if err := scene.MovePlacement(placement.ID(), destination); err != nil {
					t.Fatal(err)
				}
			}
			mustSend(t, s, "a=p,i=1,p=2,z=12", "")
			mustSend(t, s, "a=p,i=2,p=1,z=2", "")

			result, err := s.Feed(apc(header, ""))
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Mutations) != 1 || result.Mutations[0].Kind != MutationDeletePlacements {
				t.Fatalf("mutations = %+v", result.Mutations)
			}
			var layers []int64
			for _, placement := range scene.Snapshot().Placements() {
				layers = append(layers, placement.Layer())
			}
			if !slices.Equal(layers, []int64{1, 3}) {
				t.Fatalf("remaining placements = %v", layers)
			}
			freed := header == "a=d,d=A"
			want := uint64(4)
			if freed {
				want = 2
			}
			if got := scene.Snapshot().Usage().Assets; got != want {
				t.Fatalf("assets = %d, want %d", got, want)
			}
			for _, image := range []string{"i=1", "i=2", "i=3", "i=4"} {
				_, err := send(s, "a=p,p=9,"+image, "")
				gone := freed && (image == "i=2" || image == "i=4")
				if gone != errors.Is(err, ErrImageNotFound) || !gone && err != nil {
					t.Errorf("put %s: error = %v, freed = %v", image, err, gone)
				}
			}
		})
	}
}

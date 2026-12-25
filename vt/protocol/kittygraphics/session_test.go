package kittygraphics

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"slices"
	"testing"

	"bnema.dev/libnefer/vt/graphics"
)

func ok(keys string) string          { return "\x1b_G" + keys + ";OK\x1b\\" }
func reply(keys, code string) string { return "\x1b_G" + keys + ";" + code + "\x1b\\" }

// q=1 silences success, q=2 silences success and errors, and a command without
// an image id or number is never answered.
func TestResponsesAndQuietModes(t *testing.T) {
	for _, tt := range []struct {
		header  string
		success bool
		want    string
	}{
		{"i=5", true, ok("i=5")},
		{"i=5,q=0", true, ok("i=5")},
		{"i=5,q=1", true, ""},
		{"i=5,q=2", true, ""},
		{"i=5", false, reply("i=5", "EINVAL")},
		{"i=5,q=1", false, reply("i=5", "EINVAL")},
		{"i=5,q=2", false, ""},
		{"I=5", true, ok("i=1,I=5")},
		{"q=0", true, ""},
		{"q=0", false, ""},
		{"i=0", false, ""},
	} {
		s := NewSession(graphics.NewScene(graphics.Limits{}))
		payload := rgba(1)
		if !tt.success {
			payload = rgba(2)
		}
		got, err := send(s, "a=t,f=32,s=1,v=1,"+tt.header, payload)
		if got != tt.want || (err == nil) != tt.success {
			t.Errorf("%s success=%v: response = %q, %v; want %q", tt.header, tt.success, got, err, tt.want)
		}
	}
}

func TestRejectedCommands(t *testing.T) {
	for _, tt := range []struct {
		name, header, payload, code string
		want                        error
	}{
		{"file transport", "a=t,t=f", "AAAA", "ENOTSUP", ErrUnsupported},
		{"unknown compression", "a=t,o=x", "AAAA", "ENOTSUP", ErrUnsupported},
		{"animation frame", "a=f", "", "ENOTSUP", ErrUnsupported},
		{"animation control", "a=a", "", "ENOTSUP", ErrUnsupported},
		{"put with payload", "a=p", "AAAA", "EINVAL", ErrInvalidCommand},
		{"delete with payload", "a=d", "AAAA", "", ErrInvalidCommand},
		{"put of unknown image", "a=p", "", "ENOENT", ErrImageNotFound},
		{"delete of unknown image", "a=d,d=i", "", "", ErrImageNotFound},
		{"delete data of unknown image", "a=d,d=I", "", "", ErrImageNotFound},
		{"query without data", "a=q", "", "EINVAL", ErrInvalidCommand},
		{"query with short data", "a=q,f=24,s=2,v=1", "AAAA", "EINVAL", ErrInvalidCommand},
		{"query with bad base64", "a=q,f=24,s=1,v=1", "!!!!", "EINVAL", ErrInvalidBase64},
		{"bad base64", "a=t,f=24,s=1,v=1", "AA=A", "EINVAL", ErrInvalidBase64},
		{"bad zlib header", "a=t,f=24,o=z,s=1,v=1", "AAAA", "EINVAL", ErrInvalidCommand},
		{"truncated zlib", "a=t,f=24,o=z,s=1,v=1", "eJw=", "EINVAL", ErrInvalidCommand},
		{"raw without size", "a=t,f=24", "AAAA", "EINVAL", ErrInvalidCommand},
		{"raw with zero width", "a=t,f=24,s=0,v=1", "AAAA", "EINVAL", ErrInvalidCommand},
		{"not a PNG", "a=t,f=100", "AAAA", "EINVAL", ErrInvalidPNG},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			got, err := send(s, tt.header+",i=7", tt.payload)
			want := reply("i=7", tt.code)
			if tt.code == "" {
				want = ""
			}
			if !errors.Is(err, tt.want) || got != want {
				t.Fatalf("response = %q, %v", got, err)
			}
			if scene.Usage() != (graphics.Usage{}) || s.upload != nil {
				t.Fatalf("rejected command left state: %#v", scene.Usage())
			}
		})
	}
}

// The size of a PNG comes from the file; s and v are ignored, and do not get a
// large file past a limit.
func TestPNGSizeComesFromTheFile(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(pngBytes(t, 2, 3))
	for _, keys := range []string{"s=3", "v=2", "s=9,v=9"} {
		scene := graphics.NewScene(graphics.Limits{})
		mustSend(t, NewSession(scene), "a=t,f=100,"+keys, data)
		asset := scene.Snapshot().Assets()[0]
		if asset.Width() != 2 || asset.Height() != 3 {
			t.Errorf("%s: size = %dx%d", keys, asset.Width(), asset.Height())
		}
		for _, limits := range []Limits{{MaxDimension: 2}, {MaxDecodedPixels: 5}, {MaxDecodedBytes: 23}} {
			s := NewSession(graphics.NewScene(graphics.Limits{}), limits)
			// Only the header is whole, so a limit checked after decoding
			// would report a broken PNG instead.
			cut := base64.StdEncoding.EncodeToString(pngBytes(t, 3, 3)[:33])
			if _, err := send(s, "a=t,f=100,s=1,v=1", cut); !errors.Is(err, ErrPayloadTooLarge) {
				t.Errorf("%#v: error = %v", limits, err)
			}
		}
	}
}

// A transfer may be cut into any number of chunks; only the final m=0 chunk
// acts, using the keys of the first.
func TestChunkedTransfer(t *testing.T) {
	pixels := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	payload := base64.StdEncoding.EncodeToString(pixels)
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	for i := 0; i < len(payload); i += 4 {
		header := "m=1"
		switch i {
		case 0:
			header = "a=T,i=4,f=32,s=2,v=2,z=-3,m=1"
		case len(payload) - 4:
			header = "m=0"
		}
		got, err := send(s, header, payload[i:i+4])
		if err != nil {
			t.Fatal(err)
		}
		last := i == len(payload)-4
		if (got != "") != last || (scene.Usage().Assets == 1) != last {
			t.Fatalf("chunk %d: response = %q, usage = %#v", i/4, got, scene.Usage())
		}
	}
	snapshot := scene.Snapshot()
	if !bytes.Equal(snapshot.Assets()[0].Encoded(), pixels) || snapshot.Placements()[0].Layer() != -3 {
		t.Fatalf("asset = %v, placements = %#v", snapshot.Assets()[0].Encoded(), snapshot.Placements())
	}
}

// Other commands in the middle of a transfer are refused and the transfer
// survives them.
func TestCommandInsideTransfer(t *testing.T) {
	for _, header := range []string{
		"a=p,i=1", "a=q,i=1", "a=t,i=2,f=32,s=1,v=1", "i=2", "I=2", "f=32", "s=1", "z=1",
		"a=T,m=1", "o=z", "t=d",
	} {
		t.Run(header, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=t,i=1,f=32,s=1,v=1,m=1", "AQID")
			if _, err := send(s, header, ""); !errors.Is(err, ErrInterleavedUpload) {
				t.Fatalf("error = %v", err)
			}
			got, err := send(s, "m=0", "BA==")
			if got != ok("i=1") || scene.Usage().Assets != 1 {
				t.Fatalf("response = %q, %v, usage = %#v", got, err, scene.Usage())
			}
		})
	}
}

func TestTransferIsAborted(t *testing.T) {
	for _, tt := range []struct {
		name  string
		abort func(*Session)
	}{
		{"delete", func(s *Session) { _, _ = send(s, "a=d", "") }},
		{"explicit abort", func(s *Session) { s.AbortPendingUpload() }},
		{"malformed command", func(s *Session) { _, _ = send(s, "m=9", "") }},
		{"end of stream", func(s *Session) { _, _ = s.Finish() }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=t,i=1,f=32,s=1,v=1,m=1", "AQID")
			tt.abort(s)
			if s.upload != nil {
				t.Fatal("pending payload retained")
			}
			// The leftover chunk is not an image on its own.
			if _, err := send(s, "m=0", "BA=="); err == nil || scene.Usage() != (graphics.Usage{}) {
				t.Fatalf("leftover chunk: %v, %#v", err, scene.Usage())
			}
		})
	}
}

func TestFinishReportsAnUnterminatedCommand(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	if _, err := s.Feed([]byte("\x1b_Ga=t,i=1;AAAA")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish(); !errors.Is(err, ErrAPCTruncated) {
		t.Fatalf("error = %v", err)
	}
}

// Feed reports the first error but still applies the commands after it.
func TestFeedContinuesAfterAnError(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	input := append(apc("a=p,i=9", ""), apc("a=t,i=2,f=32,s=1,v=1", rgba(1))...)
	input = append(input, apc("broken", "")...)
	result, err := s.Feed(input)
	if !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("error = %v", err)
	}
	if want := reply("i=9", "ENOENT") + ok("i=2"); string(result.Bytes()) != want {
		t.Fatalf("responses = %q", result.Bytes())
	}
	if len(result.Mutations) != 1 || result.Events[2].Kind != EventError {
		t.Fatalf("result = %#v", result)
	}
}

// layers lists the z-index of each placement in drawing order.
func layers(scene *graphics.Scene) []int64 {
	var out []int64
	for _, p := range scene.Snapshot().Placements() {
		out = append(out, p.Layer())
	}
	return out
}

func TestPlacementsAreOrderedByZ(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	for _, keys := range []string{"p=1,z=3", "p=2,z=-1073741825", "p=3", "p=4,z=-1", "p=5,z=3"} {
		mustSend(t, s, "a=p,i=1,"+keys, "")
	}
	if got := layers(scene); !slices.Equal(got, []int64{-1073741825, -1, 0, 3, 3}) {
		t.Fatalf("layers = %v", got)
	}
	mustSend(t, s, "a=p,i=1,p=2,z=9", "")
	if got := layers(scene); !slices.Equal(got, []int64{-1, 0, 3, 3, 9}) {
		t.Fatalf("layers after move = %v", got)
	}
}

func TestDeleteSelectors(t *testing.T) {
	for _, tt := range []struct {
		keys               string
		assets, placements uint64
	}{
		{"", 2, 0},
		{"d=a", 2, 0},
		{"d=A", 0, 0},
		{"d=i,i=1", 2, 1},
		{"d=i,i=1,p=2", 2, 2},
		{"d=i,i=1,p=77", 2, 3},
		{"d=I,i=1", 1, 1},
		{"d=I,i=2", 1, 2},
	} {
		t.Run(tt.keys, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene)
			mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=t,i=2,f=32,s=1,v=1", rgba(1))
			for _, put := range []string{"i=1,p=1", "i=1,p=2", "i=2,p=1"} {
				mustSend(t, s, "a=p,"+put, "")
			}
			header := "a=d"
			if tt.keys != "" {
				header += "," + tt.keys
			}
			result, err := s.Feed(apc(header, ""))
			if err != nil {
				t.Fatal(err)
			}
			if tt.keys == "d=A" && (len(result.Mutations) != 1 || result.Mutations[0].Kind != MutationClear) {
				t.Fatalf("mutations = %+v", result.Mutations)
			}
			if got := scene.Usage(); got.Assets != tt.assets || got.Placements != tt.placements {
				t.Fatalf("usage = %#v", got)
			}
			// The session agrees with the scene about what is left.
			if uint64(len(s.images)) != tt.assets || uint64(len(s.placements)) != tt.placements || uint64(len(s.Children())) != tt.assets {
				t.Fatalf("session: images=%d placements=%d children=%d", len(s.images), len(s.placements), len(s.Children()))
			}
		})
	}
}

// Sending an existing id again replaces the image and drops its placements.
func TestReplacingAnImage(t *testing.T) {
	for _, action := range []string{"t", "T"} {
		scene := graphics.NewScene(graphics.Limits{})
		s := NewSession(scene)
		mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
		mustSend(t, s, "a=p,i=1,p=2", "")
		old, _ := s.Image(1)
		mustSend(t, s, "a="+action+",i=1,f=32,s=2,v=1", rgba(2))
		id, found := s.Image(1)
		wantPlacements := uint64(0)
		if action == "T" {
			wantPlacements = 1
		}
		if got := scene.Usage(); !found || id == old || got.Assets != 1 || got.Placements != wantPlacements || got.DecodedPixels != 2 {
			t.Fatalf("a=%s: usage = %#v", action, got)
		}
		if _, stale := s.Placement(1, 2); stale {
			t.Fatalf("a=%s: old placement still mapped", action)
		}
		child, found := s.Child(1)
		byID, _ := s.ChildByID(child.ID)
		childID, _ := s.ChildID(1)
		if !found || child.AssetID != id || byID != child || childID != child.ID || len(s.Children()) != 1 {
			t.Fatalf("a=%s: child = %#v", action, child)
		}
	}
}

// Rows which scroll away take their placements, and an image which nothing
// shows any more is freed with them.
func TestSessionScrollPlacements(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=p,i=1,p=2", "")
	mustSend(t, s, "a=t,i=2,f=32,s=1,v=1", rgba(1))
	second, _ := s.Placement(1, 2)
	if err := scene.MovePlacement(second, graphics.PixelRect{Y: 10, Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
	scroll := func() {
		if err := s.ScrollPlacements(-2, 0); err != nil {
			t.Fatal(err)
		}
	}

	scroll()
	if got := scene.Usage(); got.Assets != 2 || got.Placements != 1 {
		t.Fatalf("after first prune: %#v", got)
	}
	if _, found := s.Placement(1, 1); found {
		t.Fatal("pruned placement still mapped")
	}
	for range 5 {
		scroll()
	}
	if got := scene.Usage(); got.Assets != 1 || got.Placements != 0 {
		t.Fatalf("after last prune: %#v", got)
	}
	if _, found := s.Image(1); found {
		t.Fatal("freed image still mapped")
	}
	if _, found := s.Image(2); !found {
		t.Fatal("unplaced image was pruned")
	}
}

// The cursor position and cell size which a transfer lands on are the latest
// ones given before its last chunk.
func TestPendingTransferFollowsTheCursor(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	s.SetPendingPlacement(1, 1)
	mustSend(t, s, "a=T,i=1,f=32,s=1,v=1,c=2,r=1,m=1", "AQID")
	s.SetPendingPlacement(30, 40)
	s.SetCellPixels(10, 20)
	mustSend(t, s, "m=0", "BA==")
	got := scene.Snapshot().Placements()[0].Destination()
	if got != (graphics.PixelRect{X: 30, Y: 40, Width: 20, Height: 20}) {
		t.Fatalf("destination = %#v", got)
	}
}

func TestSessionWithoutSceneRefusesImages(t *testing.T) {
	s := NewSession(nil)
	got, err := send(s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	if !errors.Is(err, ErrNoScene) || got != reply("i=1", "EINVAL") {
		t.Fatalf("response = %q, %v", got, err)
	}
	for _, header := range []string{"a=d", "a=d,d=A"} {
		if _, err := send(s, header, ""); !errors.Is(err, ErrNoScene) {
			t.Errorf("%s: error = %v", header, err)
		}
	}
	var none *Session
	if _, err := none.Feed(apc("a=d", "")); !errors.Is(err, ErrNoScene) {
		t.Errorf("nil session: %v", err)
	}
}

func deflate(t *testing.T, data []byte) string {
	t.Helper()
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

// Each limit answers with its documented error and keeps nothing.
func TestSessionLimits(t *testing.T) {
	bomb := deflate(t, make([]byte, 1<<20))
	huge := base64.StdEncoding.EncodeToString(pngBytes(t, 200, 1))
	for _, tt := range []struct {
		name, header, payload, code string
		limits                      Limits
		want                        error
	}{
		{"declared width", "a=t,f=32,s=4294967295,v=1", "AAAA", "E2BIG", Limits{}, ErrPayloadTooLarge},
		{"declared pixels", "a=t,f=32,s=1048576,v=1048576", "AAAA", "E2BIG", Limits{}, ErrPayloadTooLarge},
		{"declared pixel limit", "a=t,f=32,s=3,v=1", rgba(3), "E2BIG", Limits{MaxDecodedPixels: 2}, ErrPayloadTooLarge},
		{"PNG width", "a=t,f=100", huge, "E2BIG", Limits{MaxDimension: 100}, ErrPayloadTooLarge},
		{"PNG pixels", "a=t,f=100", huge, "E2BIG", Limits{MaxDecodedPixels: 100}, ErrPayloadTooLarge},
		{"zlib bomb", "a=t,f=32,s=1,v=1,o=z", bomb, "E2BIG", Limits{MaxDecodedBytes: 1024}, ErrPayloadTooLarge},
		{"single payload", "a=t,f=32,s=2,v=1", rgba(2), "E2BIG", Limits{MaxUploadBytes: 8}, ErrPayloadTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scene := graphics.NewScene(graphics.Limits{})
			s := NewSession(scene, tt.limits)
			got, err := send(s, tt.header+",i=1", tt.payload)
			if !errors.Is(err, tt.want) || got != reply("i=1", tt.code) {
				t.Fatalf("response = %q, %v", got, err)
			}
			if scene.Usage() != (graphics.Usage{}) || s.upload != nil || len(s.images) != 0 {
				t.Fatalf("rejected image left state: %#v", scene.Usage())
			}
		})
	}
}

// A transfer which never ends is dropped as soon as it passes a limit.
func TestEndlessTransferIsDropped(t *testing.T) {
	for _, tt := range []struct {
		name   string
		limits Limits
		chunks int // accepted, the first included
		want   error
	}{
		{"chunk count", Limits{MaxChunks: 3}, 3, ErrTooManyChunks},
		{"total bytes", Limits{MaxUploadBytes: 16}, 4, ErrPayloadTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := NewSession(graphics.NewScene(graphics.Limits{}), tt.limits)
			mustSend(t, s, "a=t,i=1,f=32,s=1,v=1,m=1", "AAAA")
			for range tt.chunks - 1 {
				mustSend(t, s, "m=1", "AAAA")
			}
			if _, err := send(s, "m=1", "AAAA"); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v", err)
			}
			if s.upload != nil {
				t.Fatal("pending payload retained")
			}
		})
	}
}

func TestImageAndPlacementQuotas(t *testing.T) {
	for _, tt := range []struct {
		name    string
		session Limits
		scene   graphics.Limits
	}{
		{"session", Limits{MaxImages: 2, MaxPlacements: 2}, graphics.Limits{}},
		{"scene", Limits{}, graphics.Limits{MaxAssets: 2, MaxPlacements: 2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scene := graphics.NewScene(tt.scene)
			s := NewSession(scene, tt.session)
			mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
			mustSend(t, s, "a=T,i=2,p=1,f=32,s=1,v=1", rgba(1))
			// Both images are on screen, so neither can make room.
			if _, err := send(s, "a=t,i=3,f=32,s=1,v=1", rgba(1)); !errors.Is(err, graphics.ErrTooManyAssets) {
				t.Fatalf("third image: %v", err)
			}
			if _, err := send(s, "a=p,i=1,p=2", ""); !errors.Is(err, graphics.ErrTooManyPlacements) {
				t.Fatalf("third placement: %v", err)
			}
			// Moving a placement and replacing an image need no new slot.
			mustSend(t, s, "a=p,i=1,p=1,z=1", "")
			mustSend(t, s, "a=T,i=2,p=1,f=32,s=1,v=1", rgba(1))
			// A full table must not let a=T leave its image behind.
			if got := scene.Usage(); got.Assets != 2 || got.Placements != 2 || len(s.images) != 2 {
				t.Fatalf("usage = %#v", got)
			}
		})
	}
}

func TestRejectedTransmitAndDisplayKeepsNothing(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{MaxPlacements: 1})
	s := NewSession(scene)
	mustSend(t, s, "a=T,i=1,f=32,s=1,v=1", rgba(1))
	if _, err := send(s, "a=T,I=3,f=32,s=1,v=1", rgba(1)); !errors.Is(err, graphics.ErrTooManyPlacements) {
		t.Fatalf("error = %v", err)
	}
	if scene.Usage().Assets != 1 || len(s.images) != 1 || len(s.imageNumbers) != 0 || len(s.Children()) != 1 {
		t.Fatalf("usage = %#v, session = %v %v", scene.Usage(), s.images, s.imageNumbers)
	}
}

// Memory budgets are totals: images nothing shows give way to new ones.
func TestTotalMemoryBudgets(t *testing.T) {
	for _, limits := range []graphics.Limits{{MaxEncodedBytes: 8}, {MaxDecodedPixels: 2}} {
		scene := graphics.NewScene(limits)
		s := NewSession(scene)
		for _, header := range []string{"i=1", "i=2", "i=3", "i=4"} {
			mustSend(t, s, "a=t,f=32,s=1,v=1,"+header, rgba(1))
			if got := scene.Usage(); got.EncodedBytes > 8 || got.Assets > 2 {
				t.Fatalf("over budget: %#v", got)
			}
		}
		if len(s.images) != 2 || len(s.Children()) != 2 {
			t.Fatalf("evicted images still mapped: %v", s.images)
		}
		before := scene.Usage()
		if _, err := send(s, "a=t,i=9,f=32,s=3,v=1", rgba(3)); err == nil {
			t.Fatal("image larger than the whole budget accepted")
		}
		if scene.Usage() != before {
			t.Fatalf("an image which can never fit evicted others: %#v", scene.Usage())
		}
	}
}

// d=A forgets every key without a placement left, one removed behind the
// session's back included.
func TestDeleteAllImagesDropsStaleKeys(t *testing.T) {
	scene := graphics.NewScene(graphics.Limits{})
	s := NewSession(scene)
	mustSend(t, s, "a=T,i=1,p=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=p,i=1,p=2", "")
	id, _ := s.Placement(1, 1)
	if err := scene.RemovePlacement(id); err != nil {
		t.Fatal(err)
	}
	other, _ := s.Placement(1, 2)
	if err := scene.MovePlacement(other, graphics.PixelRect{Y: -5, Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
	mustSend(t, s, "a=d,d=A", "")
	if _, found := s.Placement(1, 1); found {
		t.Fatal("key of a removed placement kept")
	}
	if _, found := s.Placement(1, 2); !found {
		t.Fatal("placement in scrollback forgotten")
	}
}

// d=A forgets the number of a freed image, so that reusing its id does not bring
// the number back.
func TestDeleteAllImagesDropsImageNumbers(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{}))
	mustSend(t, s, "a=T,I=7,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=d,d=A", "")
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	if _, err := send(s, "a=p,I=7", ""); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("put by number: %v", err)
	}
}

// An upload displayed at once does not end the wait of an earlier one for its
// placement.
func TestDisplayedUploadKeepsAwaitingOneProtected(t *testing.T) {
	s := NewSession(graphics.NewScene(graphics.Limits{MaxAssets: 2}))
	mustSend(t, s, "a=t,i=1,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=T,i=2,f=32,s=1,v=1", rgba(1))
	mustSend(t, s, "a=d,d=i,i=2", "")
	mustSend(t, s, "a=T,i=3,f=32,s=1,v=1", rgba(1))
	if _, found := s.Image(1); !found {
		t.Fatal("awaiting image evicted")
	}
	if _, found := s.Image(2); found {
		t.Fatal("deleted image kept")
	}
}

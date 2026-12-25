package snapshot

import (
	"fmt"
	"sync"
	"weak"

	vt "bnema.dev/libnefer/vt"
)

// PaneCapture is a copy of what a checkpoint keeps of one pane. The terminal may
// go on while it is encoded, on any goroutine.
type PaneCapture struct {
	History vt.HistorySnapshotView
	Screen  vt.RecoveryTranscriptSnapshot
}

// CapturePane copies the history and the screen of s, which no other goroutine
// may use during the call. Sealed history is shared, not copied, so the call is
// short enough for the goroutine that owns the terminal.
func CapturePane(s *vt.Screen) PaneCapture {
	return PaneCapture{History: s.History().SnapshotView(), Screen: s.RecoveryTranscriptSnapshot()}
}

// Encoder turns the captures of one incarnation into manifest panes and
// objects. It remembers the history chunks of the last committed generation, so
// that the next one neither encodes nor supplies them again. It keeps no chunk
// alive and no encoded bytes. The zero value is ready to use.
//
// Keep one Encoder per incarnation: a Build for another incarnation reuses
// nothing, and its Commit replaces what was remembered. If Publish reports
// store.ErrCorrupt for a remembered object that is no longer stored, go on with
// a new Encoder. After the incarnation was removed, or collected with a zero
// reference, only generation 1 without a parent can follow, from a new Encoder:
// Publish answers a later generation with store.ErrConflict.
//
// An Encoder is safe for concurrent use and must not be copied.
type Encoder struct {
	mu          sync.Mutex
	incarnation IncarnationID
	// stored is replaced by Commit and never written again: Builds read it.
	stored map[weak.Pointer[vt.HistoryChunk]]ObjectRef
}

// Build is one generation being encoded. It is for one goroutine. To give it
// up, as when its publication fails, drop it: the Encoder has not changed, and
// a retry encodes again.
//
// Two Builds of one Encoder are independent: each reuses what was committed
// when it began, and the last Commit wins. Publish and commit them in the order
// of their captures.
type Build struct {
	encoder *Encoder
	stored  map[weak.Pointer[vt.HistoryChunk]]ObjectRef
	chunks  map[*vt.HistoryChunk]ObjectRef // every sealed chunk of the panes
	objects map[Digest]Object              // the objects encoded by this Build
}

// Begin starts a generation of the incarnation id, the one of the manifest.
func (e *Encoder) Begin(id IncarnationID) *Build {
	e.mu.Lock()
	defer e.mu.Unlock()
	b := &Build{encoder: e, chunks: make(map[*vt.HistoryChunk]ObjectRef), objects: make(map[Digest]Object)}
	if id == e.incarnation {
		b.stored = e.stored
	}
	return b
}

// Pane encodes c and sets the Sealed, Tail and Transcript of p. p is unchanged
// on error.
func (b *Build) Pane(p *ManifestPane, c PaneCapture) error {
	payload, err := c.Screen.Marshal()
	if err != nil {
		return fmt.Errorf("snapshot recovery transcript: %w", err)
	}
	var sealed []ObjectRef
	for i := range c.History.ChunkCount() {
		ref, err := b.chunk(c.History.Chunk(i))
		if err != nil {
			return fmt.Errorf("snapshot history chunk: %w", err)
		}
		sealed = append(sealed, ref)
	}
	tail, err := vt.MarshalHistoryTail(c.History)
	if err != nil {
		return fmt.Errorf("snapshot history tail: %w", err)
	}
	tailRef, err := b.encode(HistoryTail, tail)
	if err != nil {
		return err
	}
	transcriptRef, err := b.encode(RecoveryTranscript, payload)
	if err != nil {
		return err
	}
	p.Sealed, p.Tail, p.Transcript = sealed, tailRef, transcriptRef
	return nil
}

func (b *Build) chunk(chunk *vt.HistoryChunk) (ObjectRef, error) {
	if ref, ok := b.chunks[chunk]; ok {
		return ref, nil
	}
	ref, ok := b.stored[weak.Make(chunk)]
	if !ok {
		payload, err := vt.MarshalHistoryChunk(chunk)
		if err != nil {
			return ObjectRef{}, err
		}
		if ref, err = b.encode(HistoryChunk, payload); err != nil {
			return ObjectRef{}, err
		}
	}
	b.chunks[chunk] = ref
	return ref, nil
}

func (b *Build) encode(kind ObjectKind, payload []byte) (ObjectRef, error) {
	object, err := MarshalObject(kind, payload)
	if err != nil {
		return ObjectRef{}, err
	}
	b.objects[object.Digest] = object
	return ObjectRef{Kind: kind, Digest: object.Digest, Size: uint32(len(object.Data))}, nil
}

// Objects returns what the publication of m must supply, in the order m
// references it. m holds panes set by Pane, and may leave some out.
func (b *Build) Objects(m Manifest) []Object {
	var objects []Object
	for _, ref := range m.refs() {
		if object, ok := b.objects[ref.Digest]; ok {
			objects = append(objects, object)
		}
	}
	return objects
}

// Commit makes the Encoder remember the history of m. Call it once m is
// published and its CheckpointRef recorded. The Build is then done.
func (b *Build) Commit(m Manifest) {
	referenced := make(map[Digest]bool)
	for _, ref := range m.refs() {
		referenced[ref.Digest] = true
	}
	stored := make(map[weak.Pointer[vt.HistoryChunk]]ObjectRef, len(b.chunks))
	for chunk, ref := range b.chunks {
		if referenced[ref.Digest] {
			stored[weak.Make(chunk)] = ref
		}
	}
	clear(b.chunks)
	clear(b.objects)
	b.encoder.mu.Lock()
	defer b.encoder.mu.Unlock()
	b.encoder.incarnation, b.encoder.stored = m.IncarnationID, stored
}

// refs lists the references of m in order, pane by pane.
func (m Manifest) refs() []ObjectRef {
	var refs []ObjectRef
	for _, tab := range m.Tabs {
		for _, pane := range tab.Panes {
			refs = append(refs, pane.Sealed...)
			refs = append(refs, pane.Tail, pane.Transcript)
		}
	}
	return refs
}

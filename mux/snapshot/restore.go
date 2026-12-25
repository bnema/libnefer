package snapshot

import "fmt"

// PaneHistory is the saved history and screen of a pane, as
// vt.NewScreenWithRecoveryTranscript takes them.
type PaneHistory struct {
	Sealed           [][]byte
	Tail, Transcript []byte
}

// OpenManifest decodes the manifest of a loaded generation and checks that it
// has the incarnation, name and generation of g.
func OpenManifest(g Generation) (Manifest, error) {
	m, err := UnmarshalManifest(g.Manifest)
	if err != nil {
		return Manifest{}, err
	}
	if m.IncarnationID != g.IncarnationID || m.Name != g.Name || m.Generation != g.Generation {
		return Manifest{}, fmt.Errorf("snapshot: generation identity mismatch")
	}
	return m, nil
}

// History inflates the objects of p, a pane of the manifest of g. budget is what
// remains for the payloads of the generation: start with
// MaxGenerationPayloadBytes and give the same one for every pane. Each payload
// is taken from it, also by a call that then fails.
func (g Generation) History(p ManifestPane, budget *int) (PaneHistory, error) {
	var history PaneHistory
	for _, ref := range p.Sealed {
		payload, err := g.payload(ref, HistoryChunk, budget)
		if err != nil {
			return PaneHistory{}, err
		}
		history.Sealed = append(history.Sealed, payload)
	}
	var err error
	if history.Tail, err = g.payload(p.Tail, HistoryTail, budget); err != nil {
		return PaneHistory{}, err
	}
	if history.Transcript, err = g.payload(p.Transcript, RecoveryTranscript, budget); err != nil {
		return PaneHistory{}, err
	}
	return history, nil
}

func (g Generation) payload(ref ObjectRef, kind ObjectKind, budget *int) ([]byte, error) {
	if ref.Kind != kind {
		return nil, fmt.Errorf("snapshot: object kind mismatch")
	}
	// Objects match their digest key, so the content is not hashed again.
	data, ok := g.Objects[ref.Digest]
	if !ok {
		return nil, fmt.Errorf("snapshot: missing object")
	}
	if uint32(len(data)) != ref.Size {
		return nil, fmt.Errorf("snapshot: object size mismatch")
	}
	gotKind, size, compressed, err := preflightObject(data)
	if err != nil || gotKind != kind {
		return nil, fmt.Errorf("snapshot: invalid object")
	}
	// The declared length, which inflating then verifies: nothing over the
	// budget is allocated.
	if int(size) > *budget {
		return nil, fmt.Errorf("snapshot: generation payload too large")
	}
	payload, err := inflateObjectPayload(compressed, size)
	if err != nil {
		return nil, fmt.Errorf("snapshot: invalid object")
	}
	*budget -= len(payload)
	return payload, nil
}

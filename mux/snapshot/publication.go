package snapshot

import "crypto/sha256"

// Digest is the SHA-256 content address of a complete snapshot object.
type Digest [sha256.Size]byte

// Object is one encoded VEVO object and its content address.
type Object struct {
	Digest Digest
	Data   []byte
}

// Publication is one checkpoint generation to store: an encoded manifest and
// the objects it references that may not be stored yet.
type Publication struct {
	IncarnationID    IncarnationID
	Name             string
	Generation       uint64
	ParentCheckpoint *CheckpointRef
	Manifest         []byte
	Objects          []Object
}

// Generation is one loaded checkpoint generation.
type Generation struct {
	IncarnationID    IncarnationID
	Name             string
	Generation       uint64
	ParentCheckpoint *CheckpointRef
	Manifest         []byte
	// Objects maps each object digest to its bytes. A repository must only
	// return objects whose SHA-256 equals their key, so that consumers need
	// not hash them again.
	Objects map[Digest][]byte
}

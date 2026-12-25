package snapshot

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// IncarnationID permanently distinguishes uses of the same session name.
type IncarnationID [16]byte

// CheckpointRef identifies one immutable snapshot manifest.
type CheckpointRef struct {
	Generation     uint64
	ManifestDigest [32]byte
}

// Equal reports canonical value equality between checkpoint references.
func (r *CheckpointRef) Equal(other *CheckpointRef) bool {
	if r == nil || other == nil {
		return r == nil && other == nil
	}
	return *r == *other
}

// NewIncarnationID reads a new non-zero identity from r.
func NewIncarnationID(r io.Reader) (IncarnationID, error) {
	var id IncarnationID
	if _, err := io.ReadFull(r, id[:]); err != nil {
		return id, err
	}
	if id == (IncarnationID{}) {
		return id, errors.New("zero incarnation ID")
	}
	return id, nil
}

// String returns the lowercase hexadecimal identity.
func (id IncarnationID) String() string {
	return hex.EncodeToString(id[:])
}

// MarshalText emits the canonical lowercase hexadecimal identity.
func (id IncarnationID) MarshalText() ([]byte, error) {
	if id == (IncarnationID{}) {
		return nil, errors.New("zero incarnation ID")
	}
	return []byte(id.String()), nil
}

// UnmarshalText accepts only a canonical lowercase non-zero identity.
func (id *IncarnationID) UnmarshalText(text []byte) error {
	if len(text) != 32 || strings.ToLower(string(text)) != string(text) {
		return errors.New("invalid incarnation ID")
	}
	var decoded IncarnationID
	if _, err := hex.Decode(decoded[:], text); err != nil {
		return fmt.Errorf("invalid incarnation ID: %w", err)
	}
	if decoded == (IncarnationID{}) {
		return errors.New("zero incarnation ID")
	}
	*id = decoded
	return nil
}

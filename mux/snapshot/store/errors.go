package store

import (
	"errors"

	"bnema.dev/libnefer/mux/snapshot"
)

// The errors of a Repository match these with errors.Is, besides their cause.
var (
	// ErrConflict reports a publication of a generation that exists with another
	// content, or of a generation out of order.
	ErrConflict = errors.New("snapshot generation conflict")
	// ErrParentMismatch reports a publication whose parent is not the current
	// checkpoint.
	ErrParentMismatch = errors.New("snapshot parent mismatch")
	// ErrCorrupt reports a checkpoint that is damaged or incomplete: an object it
	// references is missing or invalid, or its manifest has another digest or an
	// invalid content. A missing manifest matches os.ErrNotExist instead, and a
	// manifest of another format version snapshot.ErrBadVersion.
	ErrCorrupt = errors.New("corrupt snapshot checkpoint")
	// ErrInvalidHEAD reports a damaged HEAD. It does not match ErrCorrupt:
	// HEAD only points to a checkpoint, and ReconcileCheckpoint rewrites it from
	// the reference of the caller.
	ErrInvalidHEAD = errors.New("invalid snapshot HEAD")
)

// kindError makes err match kind. It keeps the text of err and adds a single
// link to its chain.
type kindError struct{ kind, err error }

func (e kindError) Error() string        { return e.err.Error() }
func (e kindError) Unwrap() error        { return e.err }
func (e kindError) Is(target error) bool { return target == e.kind }

func withKind(kind, err error) error { return kindError{kind: kind, err: err} }

// manifestError classifies the failure to decode a stored manifest.
func manifestError(err error) error {
	if errors.Is(err, snapshot.ErrBadVersion) {
		return err
	}
	return withKind(ErrCorrupt, err)
}

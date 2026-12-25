// Package snapshot is the durable format of terminal session checkpoints.
//
// A checkpoint generation is a manifest (VEVM) describing the tabs, layouts and
// panes, and content-addressed objects (VEVO) holding terminal history encoded
// by package vt. To save one, CapturePane copies each terminal, a Build of an
// Encoder turns the copies into objects and the references of a manifest, and
// MarshalManifest encodes it. To restore one, OpenManifest decodes it and
// Generation.History returns what each pane needs. Package snapshot/store saves
// generations on disk and has an example. Decoders bound what a hostile input
// can make them allocate.
//
// # Contents of a manifest
//
// Generation starts at 1, and ParentCheckpoint, when set, has a lower one.
// IncarnationID is not zero. Name is the session name: it is not empty, and a
// publication carries the same one. Active is the index of a tab, 0 without
// tabs. Pane IDs are not empty and are unique in their tab, and the tree and
// Focus of a tab name only its panes. Node weights are finite and not negative.
// CreatedAt is only stored: its unit is the choice of the program. A Process has
// at least one argument. Its Strategy and Opts.AgentSessionID are opaque
// strings, for the program to interpret and to check before it runs anything.
//
// # Contents of a pane
//
// The payload of each referenced object is a history blob of package vt, which
// Build.Pane writes. MarshalObject does not check it: it takes any non-empty
// bytes. vt.NewScreenWithRecoveryTranscript restores a pane from them:
//
//   - Sealed lists HistoryChunk objects, oldest first, each the
//     vt.MarshalHistoryChunk of one chunk.
//   - Tail is a HistoryTail object: the vt.MarshalHistoryTail of the rows not
//     yet sealed. It is required even without such rows.
//   - Transcript is a RecoveryTranscript object: the marshalled
//     vt.Screen.RecoveryTranscriptSnapshot, the rows on screen. It is required
//     too.
//
// Row IDs must be distinct across the three, as they are when all come from one
// screen.
//
// # Limits
//
//   - The columns times the rows of a tab: not zero, at most 16 Mi cells.
//   - A layout tree: at most 64 levels below its root.
//   - A string: at most 65535 bytes. So are the number of tabs, of panes in a
//     tab, of Sealed references in a pane, of arguments and of children of a
//     node.
//   - A manifest body, and an object payload with its 5-byte prefix: at most
//     256 MiB. UnmarshalManifest also bounds what it allocates to 256 MiB.
//   - A history blob: at most 12,000 rows and 1,920,000 cells, a limit of vt.
//
// The store bounds a generation by the size of its manifest and of its distinct
// objects as encoded, that is compressed, to 256 MiB and 16 bytes.
// Generation.History bounds what a reader inflates by a budget, for which
// MaxGenerationPayloadBytes is the value to start with.
//
// # Encoding
//
// MarshalManifest is deterministic. MarshalObject is deterministic for one Go
// version only, as compression may change between versions. Do not encode again
// what the current generation holds to compare or find it: keep its ObjectRef
// and reuse it, as an Encoder does. Publish does not need the bytes of an object
// that the current generation references.
//
// Concurrency: the functions are safe for concurrent use, as long as no one
// modifies their arguments meanwhile. CapturePane needs the screen for itself,
// and a Build is for one goroutine. Durability: the package does no file I/O.
package snapshot

// Process captures restorable foreground process metadata.
type Process struct {
	Argv     []string
	Strategy string
	Opts     ProcessOpts
}

// ProcessOpts captures strategy-specific process restore options.
type ProcessOpts struct {
	AgentSessionID string
}

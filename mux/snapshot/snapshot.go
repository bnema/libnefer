// Package snapshot is the durable format of terminal session checkpoints.
//
// A checkpoint generation is a manifest (VEVM) describing the tabs, layouts and
// panes, and content-addressed objects (VEVO) holding terminal history encoded
// by package vt. MarshalObject makes the objects, MarshalManifest the manifest
// that references them, and UnmarshalManifest and UnmarshalObject read them
// back. Package snapshot/store saves generations on disk. Unmarshal decodes the
// self-contained session format (VEVS); the package has no encoder for it.
// Decoders bound what a hostile input can make them allocate.
//
// Concurrency: the functions are safe for concurrent use, as long as no one
// modifies their arguments meanwhile. Durability: the package does no file I/O.
package snapshot

import "bnema.dev/libnefer/mux/layout"

// Session is the durable transfer representation for a named session.
type Session struct {
	Name      string
	CreatedAt uint64
	Active    uint16
	Tabs      []Tab
}

// Tab captures one tab's layout, dimensions, and pane snapshots.
type Tab struct {
	StableID   string
	Cols       uint16
	Rows       uint16
	NextPaneID uint64
	Focus      layout.PaneID
	Tree       *layout.Tree
	Panes      []Pane
}

// Pane captures terminal state as opaque, canonical VT blobs. Snapshot owns
// their length framing and order; package vt owns their contents and validation.
type Pane struct {
	ID           layout.PaneID
	StableID     string
	Cwd          string
	SealedChunks [][]byte // oldest-first, each a self-contained canonical history blob
	Tail         []byte   // mandatory nonempty canonical history blob
	Transcript   []byte   // mandatory nonempty canonical history blob
	Process      *Process
}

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

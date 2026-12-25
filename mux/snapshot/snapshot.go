// Package snapshot is the durable format of terminal session checkpoints.
//
// A checkpoint generation is a manifest (VEVM) describing the tabs, layouts and
// panes, and content-addressed objects (VEVO) holding terminal history encoded
// by package vt. MarshalObject makes the objects, MarshalManifest the manifest
// that references them, and UnmarshalManifest and UnmarshalObject read them
// back. Package snapshot/store saves generations on disk.
// Decoders bound what a hostile input can make them allocate.
//
// Concurrency: the functions are safe for concurrent use, as long as no one
// modifies their arguments meanwhile. Durability: the package does no file I/O.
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

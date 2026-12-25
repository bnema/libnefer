// Package copymode searches, selects, navigates and extracts text over a
// terminal's history and screen.
//
// A Snapshot freezes the history and the visible screen. A Document reads it in
// terms of display cells, and a Mode adds a cursor, a viewport, a selection and
// search matches, and renders them as rows of cells. TextSnapshot is a lighter
// capture that only holds text.
//
// The caller owns each snapshot and may keep it as long as it needs. Capturing
// one reads, and may reorganize, the History, so it must be serialized with
// every other use of the History and the screen. Afterwards later output,
// eviction or resizing does not change the snapshot: its positions refer to the
// captured rows, not to the live terminal. Use a RowID to find a row again in a
// newer snapshot. A snapshot keeps rows that CSI 3J erases later; compare
// vt.History.Erasures to learn that positions and matches from it are obsolete.
//
// Snapshot, Document and TextSnapshot do not change after construction and are
// safe for concurrent reads. Mode, Navigator and Selection are mutable and must
// not be used by several goroutines without synchronization.
package copymode

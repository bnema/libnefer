# History

History holds the lines that left the top of the primary screen. Each `Screen`
has its own. [Back to the README](../README.md).

## Limits

Set at least one limit in `HistoryConfig`; there is no default.

| Config | Result |
|---|---|
| `MaxRows` only | Limits lines |
| `MaxBytes` only | Limits uncompressed history data, not process memory |
| Both | The first limit reached drops the oldest lines |
| Neither | History disabled |

Constructors panic on an invalid config, so call `Validate` on user input.
`History().SetLimits` changes the limits later.

## Read

`History().View()` is a stable copy of the current contents: use `Len`, `Row`,
`Cell`, `CopyRow`, `Range` or `RangeText`. Rows keep the width they had, so they
can differ.

## Save and restore

To continue a running terminal in another process, use `Screen.MarshalLive`
and `RestoreLive`.

Save sealed chunks, the unfinished tail, and a transcript of the visible screen.
A chunk never changes: write each `*HistoryChunk` once.

```go
package main

import (
	"log"

	"bnema.dev/libnefer/vt"
)

func main() {
	config := vt.HistoryConfig{MaxRows: 5000}
	screen := vt.NewScreenWithHistory(80, 24, config)
	screen.Write([]byte("hello\r\n"))

	snapshot := screen.History().SnapshotView()
	var sealed [][]byte
	for i := range snapshot.ChunkCount() {
		blob, err := vt.MarshalHistoryChunk(snapshot.Chunk(i))
		if err != nil {
			log.Fatal(err)
		}
		sealed = append(sealed, blob)
	}
	tail, err := vt.MarshalHistoryTail(snapshot)
	if err != nil {
		log.Fatal(err)
	}
	transcript, err := screen.RecoveryTranscriptSnapshot().Marshal()
	if err != nil {
		log.Fatal(err)
	}

	// Blank screen; the saved lines are in its history.
	screen, err = vt.NewScreenWithRecoveryTranscript(80, 24, config, sealed, tail, transcript)
	if err != nil {
		log.Fatal(err) // keep the saved data
	}
	log.Println(screen.History().Len(), "lines restored")
}
```

To show the last rows above a new program, use `NewScreenWithRestoredView`.

To load history without a screen, use `HistoryFromBlobs`. Older VTH3 data is
rejected.

## Compress when idle

Call `History().CompressIdle(1)` from an idle timer, under the same lock as
`Write`. Each call visits one old page; a page left unread between two visits is
compressed. Reads restore it, and the line limits do not change.

package copymode_test

import (
	"fmt"

	vt "bnema.dev/libnefer/vt"
	"bnema.dev/libnefer/vt/copymode"
)

func Example() {
	screen := vt.NewScreenWithHistory(40, 2, vt.HistoryConfig{MaxRows: 100})
	screen.Write([]byte("build ok\r\ntest error: timeout\r\ndone"))

	snapshot := copymode.NewSnapshotFromScreen(screen.History(), screen)
	mode := copymode.NewMode(copymode.NewDocument(snapshot, " -_@"))
	if mode.Search("error") {
		mode.ToggleLineSelection()
		fmt.Println(mode.SelectedText())
	}
	// Output: test error: timeout
}

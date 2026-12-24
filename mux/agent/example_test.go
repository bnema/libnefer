package agent_test

import (
	"fmt"
	"time"

	"bnema.dev/libnefer/mux/agent"
)

func ExamplePane() {
	screen := []string{"● Reading files", "", "✻ Thinking… (3s · esc to interrupt)", ""}
	now := time.Unix(0, 0)

	var pane agent.Pane
	pane.Output(now) // the pane printed something
	now = pane.Deadline()

	step := pane.Scan(now)
	for step.Need != agent.NeedNothing {
		switch step.Need {
		case agent.NeedForeground:
			step = pane.Foreground(200, 100) // the terminal's group, the shell's
		case agent.NeedProcess:
			step = pane.Process(step.Group, []string{"claude"}, "")
		case agent.NeedScreen:
			rows := pane.Rows()
			start, end := agent.Window(len(screen), func(y int) bool { return screen[y] == "" })
			for _, row := range screen[start:end] {
				rows.BeginRow()
				for _, r := range row {
					rows.WriteCell(r, false)
				}
				rows.EndRow()
			}
			step = pane.Screen("")
		}
	}
	if step.Finished { // not the case when no scan was due
		fmt.Println(step.Update.Agent, step.Update.To, pane.Deadline().IsZero())
	}
	// Output: claude working true
}

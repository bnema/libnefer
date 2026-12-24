package agent

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	shellGroup = 100
	jobGroup   = 200
)

var (
	paneWorking = []string{"● Reading files", "", "✻ Thinking… (3s · esc to interrupt)"}
	paneIdle    = []string{"● Done.", "", "❯ "}
	paneStart   = time.Unix(1_000, 0)
)

// terminal holds what a scan reads, and counts the reads.
type terminal struct {
	group int
	argv  []string
	comm  string
	rows  []string
	title string

	groups, processes, screens int
}

func claudeTerminal(rows []string) *terminal {
	return &terminal{group: jobGroup, argv: []string{"claude"}, rows: rows}
}

// scan runs the scan due at now, if any.
func (term *terminal) scan(p *Pane, now time.Time) Update {
	step := p.Scan(now)
	for {
		switch step.Need {
		case NeedForeground:
			term.groups++
			step = p.Foreground(term.group, shellGroup)
		case NeedProcess:
			term.processes++
			step = p.Process(step.Group, term.argv, term.comm)
		case NeedScreen:
			term.screens++
			for _, row := range term.rows {
				addLine(p.Rows(), row)
			}
			step = p.Screen(term.title)
		default:
			return step.Update
		}
	}
}

// print makes p receive output at now and runs the scan it causes.
func (term *terminal) print(p *Pane, now time.Time) Update {
	p.Output(now)
	return term.scan(p, now.Add(OutputQuiet))
}

func at(d time.Duration) time.Time { return paneStart.Add(d) }

func TestPaneCoalescesOutput(t *testing.T) {
	tests := []struct {
		name    string
		outputs []time.Duration
		want    time.Duration
	}{
		{"one output", []time.Duration{0}, 40 * ms},
		{"a burst waits for quiet", []time.Duration{0, 30 * ms, 60 * ms}, 100 * ms},
		{"continuous output is bounded", []time.Duration{0, 30 * ms, 60 * ms, 90 * ms, 119 * ms}, 120 * ms},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p Pane
			assert.True(t, p.Deadline().IsZero())
			for _, o := range tt.outputs {
				p.Output(at(o))
			}
			require.Equal(t, at(tt.want), p.Deadline())
			assert.Equal(t, NeedNothing, p.Scan(at(tt.want-ms)).Need)
			assert.Equal(t, NeedForeground, p.Scan(at(tt.want)).Need)
			assert.True(t, p.Deadline().IsZero())
		})
	}
}

func TestPaneOutputDuringScanIsNotLost(t *testing.T) {
	var p Pane
	p.Output(at(0))
	require.Equal(t, NeedForeground, p.Scan(at(40*ms)).Need)
	p.Output(at(50 * ms))
	p.Foreground(shellGroup, shellGroup)
	assert.Equal(t, at(90*ms), p.Deadline())
}

func TestPaneIgnoresUnaskedCalls(t *testing.T) {
	var p Pane
	assert.Equal(t, Step{}, p.Foreground(jobGroup, shellGroup))
	assert.Equal(t, Step{}, p.Process(jobGroup, []string{"claude"}, ""))
	p.Cancel(at(0))
	assert.True(t, p.Deadline().IsZero())
	assert.Equal(t, Step{}, p.Screen(""))
	assert.Equal(t, None, p.Agent())
}

func TestPaneReadsProcessWhenNeeded(t *testing.T) {
	// Each entry is the time of an output and whether its scan must read the
	// process.
	type output struct {
		at   time.Duration
		read bool
	}
	s := time.Second
	tests := []struct {
		name    string
		argv    []string
		outputs []output
	}{
		{"agent", []string{"claude"}, []output{{0, true}, {4 * s, false}, {5 * s, true}, {9 * s, false}, {10 * s, true}}},
		{"no agent backs off", []string{"vim"}, []output{
			{0, true}, {500 * ms, false}, {s, true}, {5 * s, false}, {6 * s, true}, {15 * s, false},
			{16 * s, true}, {35 * s, false}, {36 * s, true}, {75 * s, false}, {76 * s, true}, {116 * s, true},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p Pane
			term := &terminal{group: jobGroup, argv: tt.argv}
			for _, o := range tt.outputs {
				before := term.processes
				term.print(&p, at(o.at))
				assert.Equal(t, o.read, term.processes > before, "output at %v", o.at)
			}
		})
	}
}

func TestPaneGroupChanges(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	u := term.print(&p, at(0))
	assert.True(t, u.AgentChanged)
	assert.Equal(t, Working, u.To)

	term.group = jobGroup + 1
	term.print(&p, at(100*ms))
	assert.Equal(t, 2, term.processes, "a new group is read at once")

	term.group = shellGroup
	u = term.print(&p, at(200*ms))
	assert.Equal(t, 2, term.processes, "the shell is not read")
	assert.Equal(t, None, u.Agent)
	assert.True(t, u.AgentChanged)
	assert.False(t, u.Done)

	term.group = 0
	term.print(&p, at(300*ms))
	term.group = jobGroup + 1
	term.print(&p, at(400*ms))
	assert.Equal(t, 3, term.processes, "an unreadable group drops the cache")
}

func TestPaneUnreadableProcess(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))

	term.argv = nil
	term.group = jobGroup + 1
	term.print(&p, at(100*ms))
	assert.Equal(t, Claude, p.Agent(), "one miss keeps the identity")
	term.print(&p, at(200*ms))
	assert.Equal(t, None, p.Agent())

	term.comm = "codex"
	term.print(&p, at(2*time.Second))
	assert.Equal(t, Codex, p.Agent(), "the name serves without arguments")
}

func TestPaneTitle(t *testing.T) {
	var p Pane
	// A spinner title means working only once the agent has set it.
	term := &terminal{group: jobGroup, argv: []string{"claude"}, title: "⠋ busy"}
	term.print(&p, at(0))
	assert.Equal(t, Unknown, p.State(), "the title predates the agent")
	term.title = "⠙ busy"
	term.print(&p, at(time.Second))
	assert.Equal(t, Working, p.State())

	term.argv, term.group = []string{"claude"}, shellGroup
	term.print(&p, at(2*time.Second))
	term.group = jobGroup
	term.print(&p, at(3*time.Second))
	assert.Equal(t, Unknown, p.State(), "a new identification forgets the title")
}

func TestPaneUnchangedScreen(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))
	u := term.print(&p, at(time.Second))
	assert.False(t, u.Changed())
	assert.Equal(t, 2, term.screens)

	// The idle hold resolves by its deadline although the screen is unchanged
	// and keeps its length although it was read again.
	term.rows = paneIdle
	term.print(&p, at(3*time.Second))
	hold := at(3*time.Second + OutputQuiet + DefaultIdleHold)
	require.Equal(t, hold, p.Deadline())
	term.print(&p, at(3*time.Second+100*ms))
	require.Equal(t, hold, p.Deadline())
	assert.False(t, term.scan(&p, hold.Add(-ms)).Changed())
	u = term.scan(&p, hold)
	assert.Equal(t, Idle, u.To)
	assert.True(t, u.Done)
	assert.True(t, p.Deadline().IsZero())
}

func TestPaneNoDeadline(t *testing.T) {
	tests := []struct {
		name string
		term *terminal
		want State
	}{
		{"shell", &terminal{group: shellGroup}, Unknown},
		{"other program", &terminal{group: jobGroup, argv: []string{"vim"}}, Unknown},
		{"unreadable", &terminal{}, Unknown},
		{"working agent with a still screen", claudeTerminal(paneWorking), Working},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p Pane
			tt.term.print(&p, at(0))
			tt.term.print(&p, at(time.Minute))
			assert.Equal(t, tt.want, p.State())
			assert.True(t, p.Deadline().IsZero())
		})
	}
}

func TestPaneStartupGrace(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneIdle)
	term.print(&p, at(0))
	grace := at(OutputQuiet + DefaultStartupGrace)
	require.Equal(t, grace, p.Deadline())
	term.scan(&p, grace)
	assert.Equal(t, Idle, p.State())
	assert.True(t, p.Deadline().IsZero())
}

func TestPaneOneScanAtATime(t *testing.T) {
	var p Pane
	p.Output(at(0))
	require.Equal(t, NeedForeground, p.Scan(at(40*ms)).Need)
	step := p.Foreground(jobGroup, shellGroup)
	require.Equal(t, Step{Need: NeedProcess, Group: jobGroup}, step)

	p.Output(at(50 * ms))
	assert.True(t, p.Deadline().IsZero())
	assert.Equal(t, Step{}, p.Scan(at(time.Second)))
	assert.Equal(t, Step{}, p.Process(jobGroup+1, []string{"codex"}, ""), "an answer about another group")

	require.Equal(t, NeedScreen, p.Process(jobGroup, []string{"claude"}, "").Need)
	assert.True(t, p.Screen("").Finished)
	assert.Equal(t, Claude, p.Agent())
	assert.Equal(t, at(90*ms), p.Deadline(), "the output is kept")
}

func TestPaneCancelledScanIsDueLater(t *testing.T) {
	var p Pane
	p.Output(at(0))
	p.Scan(at(40 * ms))
	p.Foreground(jobGroup, shellGroup)
	p.Cancel(at(50 * ms))

	due := at(50*ms + CancelDelay)
	require.Equal(t, due, p.Deadline())
	assert.Equal(t, Step{}, p.Process(jobGroup, []string{"claude"}, ""), "a late answer")
	p.Output(at(60 * ms))
	assert.Equal(t, due, p.Deadline(), "output does not bring it forward")
	assert.Equal(t, Step{}, p.Scan(due.Add(-ms)))
	term := claudeTerminal(paneWorking)
	assert.Equal(t, Working, term.scan(&p, due).To)
	assert.True(t, p.Deadline().IsZero())
}

// cancelAtScreen abandons the scan due at now once it asks for the screen.
func cancelAtScreen(t *testing.T, p *Pane, group int, argv string, now time.Time) {
	t.Helper()
	step := p.Scan(now)
	require.Equal(t, NeedForeground, step.Need)
	step = p.Foreground(group, shellGroup)
	if step.Need == NeedProcess {
		step = p.Process(step.Group, []string{argv}, "")
	}
	require.Equal(t, NeedScreen, step.Need)
	p.Cancel(now)
}

func TestPaneCancelKeepsIdentification(t *testing.T) {
	var p Pane
	p.Output(at(0))
	cancelAtScreen(t, &p, jobGroup, "claude", at(40*ms))

	term := claudeTerminal(paneWorking)
	u := term.scan(&p, p.Deadline())
	assert.True(t, u.AgentChanged)
	assert.Equal(t, Claude, u.Agent)
	assert.Equal(t, Working, u.To)
	assert.False(t, term.print(&p, at(2*time.Second)).AgentChanged, "reported once")
}

func TestPaneCancelAtEndOfIdleHold(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))
	term.rows = paneIdle
	term.print(&p, at(3*time.Second))
	hold := p.Deadline()
	require.False(t, hold.IsZero())

	cancelAtScreen(t, &p, jobGroup, "claude", hold)
	require.Equal(t, hold.Add(CancelDelay), p.Deadline())
	u := term.scan(&p, p.Deadline())
	assert.Equal(t, Idle, u.To)
	assert.True(t, u.Done)
}

func TestPaneCancelKeepsDecisionDeadline(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))
	term.rows = paneIdle
	term.print(&p, at(3*time.Second))
	hold := p.Deadline()

	p.Output(at(3*time.Second + 100*ms))
	cancelAtScreen(t, &p, jobGroup, "claude", at(3*time.Second+140*ms))
	require.Equal(t, hold, p.Deadline())
	assert.True(t, term.scan(&p, hold).Done)
}

func TestPaneTimeGoingBackwards(t *testing.T) {
	t.Run("identification expires", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneWorking)
		term.print(&p, at(time.Hour))
		term.print(&p, at(0))
		assert.Equal(t, 2, term.processes)
	})
	t.Run("startup grace", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneIdle)
		term.print(&p, at(time.Hour))
		p.Output(at(0))
		term.scan(&p, at(OutputQuiet))
		require.False(t, p.Deadline().After(at(DefaultStartupGrace+OutputQuiet)), "deadline %v", p.Deadline())
		term.scan(&p, p.Deadline())
		assert.Equal(t, Idle, p.State())
	})
	t.Run("cancelled scan", func(t *testing.T) {
		var p Pane
		p.Output(at(time.Hour))
		p.Scan(at(time.Hour + OutputQuiet))
		p.Cancel(at(time.Hour + OutputQuiet))
		p.Output(at(0))
		assert.Equal(t, at(CancelDelay), p.Deadline())
	})
	t.Run("pending output", func(t *testing.T) {
		var p Pane
		p.Output(at(time.Hour))
		assert.Equal(t, Step{}, p.Scan(at(0)))
		assert.Equal(t, at(OutputQuiet), p.Deadline())
	})
}

func TestPaneUnreadableDoesNotBringAnAgentBack(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))
	term.group = 0
	term.print(&p, at(100*ms))
	require.Equal(t, None, p.Agent())
	term.group, term.argv = jobGroup+1, nil
	u := term.print(&p, at(200*ms))
	assert.Equal(t, None, p.Agent())
	assert.False(t, u.AgentChanged)
}

func TestPaneAgentReplaced(t *testing.T) {
	both := []string{"• Working (3s • esc to interrupt)", "✻ Thinking… (3s · esc to interrupt)"}
	tests := []struct {
		name string
		rows []string
		to   State
		rule string
	}{
		{"same screen is classified again", both, Working, Classify(Codex, linesInput(both)).Rule},
		{"no rule matches", paneWorking, Unknown, "identify"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p Pane
			term := claudeTerminal(tt.rows)
			require.Equal(t, Working, term.print(&p, at(0)).To)
			term.group, term.argv = jobGroup+1, []string{"codex"}
			u := term.print(&p, at(time.Second))
			assert.True(t, u.AgentChanged)
			assert.Equal(t, Codex, u.Agent)
			assert.Equal(t, Working, u.From)
			assert.Equal(t, tt.to, u.To)
			assert.Equal(t, tt.rule, u.Rule)
		})
	}
}

func linesInput(rows []string) Input {
	var e Extractor
	for _, row := range rows {
		addLine(&e, row)
	}
	return e.Input("", false)
}

func TestPaneMisses(t *testing.T) {
	const s = time.Second
	t.Run("a successful read ends a miss", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneWorking)
		term.print(&p, at(0))
		term.argv, term.group = nil, jobGroup+1
		term.print(&p, at(s))
		term.argv = []string{"claude"}
		term.print(&p, at(2*s))
		term.argv, term.group = nil, jobGroup+2
		term.print(&p, at(3*s))
		assert.Equal(t, Claude, p.Agent())
	})
	t.Run("the shell ends a miss", func(t *testing.T) {
		var p Pane
		term := &terminal{group: jobGroup}
		term.print(&p, at(0))
		term.group = shellGroup
		term.print(&p, at(100*ms))
		term.group = jobGroup + 1
		term.print(&p, at(200*ms))
		before := term.processes
		term.print(&p, at(300*ms))
		assert.Greater(t, term.processes, before, "a first miss is not cached")
	})
	t.Run("a miss drops the cached group", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneWorking)
		term.print(&p, at(0))
		term.argv, term.group = nil, jobGroup+1
		term.print(&p, at(s))
		term.argv, term.group = []string{"claude"}, jobGroup
		term.print(&p, at(2*s))
		assert.Equal(t, 3, term.processes)
	})
}

func TestPaneScanNotDueEndsTheCallerLoop(t *testing.T) {
	var p Pane
	p.Output(at(0))
	timer := p.Deadline()
	p.Output(at(30 * ms)) // moves the deadline after the timer is set
	step := p.Scan(timer)
	for calls := 0; step.Need != NeedNothing; calls++ {
		require.Less(t, calls, 3)
		step = p.Foreground(shellGroup, shellGroup)
	}
	assert.False(t, step.Finished)
	assert.Equal(t, at(70*ms), p.Deadline())
}

func TestPaneCancelDoesNotLengthenTheTurn(t *testing.T) {
	strong := []string{"Interrupted", "", "❯ "}
	for _, tt := range []struct {
		name    string
		idleAt  time.Duration
		after   []string
		cancels int
		done    bool
	}{
		{"short turn", time.Second, paneIdle, 1, false},
		{"short turn cancelled twice", time.Second, paneIdle, 2, false},
		{"short turn then other text", time.Second, strong, 1, false},
		{"long turn", 3 * time.Second, paneIdle, 1, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var p Pane
			term := claudeTerminal(paneWorking)
			term.print(&p, at(0))
			term.rows = paneIdle
			term.print(&p, at(tt.idleAt))
			for range tt.cancels {
				cancelAtScreen(t, &p, jobGroup, "claude", p.Deadline())
			}
			term.rows = tt.after
			u := term.scan(&p, p.Deadline())
			require.Equal(t, Idle, u.To)
			assert.Equal(t, tt.done, u.Done)
		})
	}
}

// An idle screen that turns out to be a pause leaves nothing behind: the turn
// goes on and is measured up to its real end.
func TestPaneWorkAfterCancelledIdleHold(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))
	term.rows = paneIdle
	term.print(&p, at(time.Second))
	cancelAtScreen(t, &p, jobGroup, "claude", p.Deadline())

	term.rows = paneWorking
	require.Equal(t, Working, term.scan(&p, p.Deadline()).To)
	term.rows = paneIdle
	term.print(&p, at(5*time.Second))
	u := term.scan(&p, p.Deadline())
	require.Equal(t, Idle, u.To)
	assert.True(t, u.Done)
}

func TestPaneSmallStepBack(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(time.Minute))
	p.Output(at(time.Minute - 900*ms))
	now := time.Minute + OutputQuiet
	assert.Equal(t, at(now+OutputQuiet), p.Deadline(), "as if no time had passed")
	term.scan(&p, p.Deadline())
	assert.Equal(t, 1, term.processes, "the identification holds")

	p.Output(at(now + OutputQuiet - smallStepBack))
	term.scan(&p, p.Deadline())
	assert.Equal(t, 2, term.processes, "a second back is a step")
}

// A Cancel before the hold ends delays nothing, so the turn is measured as
// without it, also when new text extends the hold.
func TestPaneCancelDuringHold(t *testing.T) {
	var p Pane
	term := claudeTerminal(paneWorking)
	term.print(&p, at(0))
	term.rows = paneIdle
	idle := 1600 * ms
	term.print(&p, at(idle)) // the hold ends before the turn lasted 2 s
	p.Output(at(idle + 100*ms))
	cancelAtScreen(t, &p, jobGroup, "claude", at(idle+140*ms))
	term.rows = []string{"● Done, at last.", "", "❯ "}
	term.print(&p, at(idle+200*ms)) // not scanned: the retry keeps its time
	require.Equal(t, at(idle+OutputQuiet+DefaultIdleHold), p.Deadline())
	term.scan(&p, p.Deadline())
	require.Equal(t, Working, p.State(), "the new text extends the hold")
	assert.True(t, term.scan(&p, p.Deadline()).Done)
}

// The shell's group is taken for no agent without a read. After an agent, a
// caller that stops naming that group gets it read at once.
func TestPaneShellGroupNoLongerNamed(t *testing.T) {
	var p Pane
	term := &terminal{group: jobGroup, argv: []string{"vim"}}
	term.print(&p, at(0))
	term.group, term.argv = jobGroup+1, []string{"claude"}
	term.print(&p, at(100*ms))
	term.group = shellGroup
	term.print(&p, at(200*ms))

	p.Output(at(300 * ms))
	p.Scan(at(340 * ms))
	assert.Equal(t, NeedProcess, p.Foreground(shellGroup, 0).Need)
}

// One case for each stored time that a step back moves.
func TestPaneStepBackMovesStoredTimes(t *testing.T) {
	const hour = time.Hour
	// holding returns a pane whose idle hold started at hour+turn+OutputQuiet.
	holding := func(turn time.Duration) (*Pane, *terminal) {
		p := &Pane{}
		term := claudeTerminal(paneWorking)
		term.print(p, at(hour))
		term.rows = paneIdle
		term.print(p, at(hour+turn))
		return p, term
	}
	t.Run("first output", func(t *testing.T) {
		var p Pane
		p.Output(at(hour))
		for _, o := range []time.Duration{0, 30 * ms, 60 * ms, 90 * ms, 110 * ms} {
			p.Output(at(o))
		}
		assert.Equal(t, at(OutputMaxLatency), p.Deadline())
	})
	t.Run("last output", func(t *testing.T) {
		var p Pane
		p.Output(at(hour))
		p.Scan(at(0))
		assert.Equal(t, at(OutputQuiet), p.Deadline())
	})
	t.Run("decision deadline and end of hold", func(t *testing.T) {
		p, term := holding(3 * time.Second)
		p.Scan(at(0))
		require.Equal(t, at(DefaultIdleHold), p.Deadline())
		assert.Equal(t, Idle, term.scan(p, p.Deadline()).To)
	})
	t.Run("start of hold", func(t *testing.T) {
		p, term := holding(3 * time.Second)
		p.Scan(at(0))
		for i, o := range []time.Duration{160 * ms, 410 * ms} {
			term.rows = []string{fmt.Sprintf("● Done %d.", i), "", "❯ "}
			term.print(p, at(o))
		}
		assert.Equal(t, at(DefaultIdleHoldCap), p.Deadline())
	})
	t.Run("retry", func(t *testing.T) {
		var p Pane
		p.Output(at(hour))
		p.Scan(at(hour + OutputQuiet))
		p.Cancel(at(hour + OutputQuiet))
		p.Scan(at(0))
		assert.Equal(t, at(CancelDelay), p.Deadline())
	})
	t.Run("time of the scan", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneIdle)
		p.Output(at(hour))
		step := p.Scan(at(hour + OutputQuiet))
		require.Equal(t, NeedForeground, step.Need)
		p.Output(at(0))
		p.Foreground(term.group, shellGroup)
		p.Process(term.group, term.argv, "")
		for _, row := range term.rows {
			addLine(p.Rows(), row)
		}
		assert.Equal(t, at(DefaultStartupGrace), p.Screen("").Update.Deadline)
	})
	t.Run("identification time", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneIdle)
		term.print(&p, at(hour))
		p.Output(at(0))
		assert.False(t, term.scan(&p, at(OutputQuiet)).Deadline.After(at(DefaultStartupGrace)))
	})
	t.Run("start of turn", func(t *testing.T) {
		var p Pane
		term := claudeTerminal(paneWorking)
		term.print(&p, at(hour))
		p.Scan(at(0))
		term.rows = paneIdle
		term.print(&p, at(3*time.Second))
		assert.True(t, term.scan(&p, p.Deadline()).Done)
	})
	t.Run("end of turn", func(t *testing.T) {
		p, term := holding(time.Second)
		cancelAtScreen(t, p, jobGroup, "claude", p.Deadline())
		p.Scan(at(0))
		assert.False(t, term.scan(p, at(5*time.Second)).Done)
	})
}

func TestPaneAgentChangesAroundCancel(t *testing.T) {
	for _, tt := range []struct {
		name  string
		group int
		argv  string
		agent Kind
	}{
		{"a third agent", jobGroup + 2, "opencode", OpenCode},
		{"the first one again", jobGroup, "claude", Claude},
		{"no agent", shellGroup, "", None},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var p Pane
			term := claudeTerminal(paneWorking)
			term.print(&p, at(0))
			p.Output(at(time.Second))
			cancelAtScreen(t, &p, jobGroup+1, "codex", at(time.Second+OutputQuiet))

			term.group, term.argv, term.rows = tt.group, []string{tt.argv}, nil
			u := term.scan(&p, p.Deadline())
			assert.True(t, u.AgentChanged)
			assert.Equal(t, tt.agent, u.Agent)
			assert.Equal(t, Working, u.From, "the state last reported")
			assert.Equal(t, Unknown, u.To)
			assert.Equal(t, "identify", u.Rule)
		})
	}
}

// TestPaneRandom compares the deadline after output and the process reads
// with a reference that keeps every output and every read.
func TestPaneRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for run := range 200 {
		var p Pane
		term := &terminal{group: jobGroup}
		var outputs []time.Duration
		var now, readAt, valid time.Duration
		readGroup := 0 // 0: nothing cached
		for step := range 300 {
			now += time.Duration(r.IntN(60)) * ms
			if r.IntN(20) == 0 {
				now += time.Duration(r.IntN(50)) * time.Second
			}
			if r.IntN(30) == 0 {
				term.group = []int{shellGroup, jobGroup, jobGroup + 1}[r.IntN(3)]
			}
			term.argv = []string{"vim"}
			if term.group == jobGroup+1 {
				term.argv = []string{"claude"}
			}
			if r.IntN(2) == 0 {
				p.Output(at(now))
				outputs = append(outputs, now)
			}
			due := len(outputs) > 0 && now >= min(outputs[len(outputs)-1]+OutputQuiet, outputs[0]+OutputMaxLatency)
			read := due && term.group != shellGroup && (term.group != readGroup || now-readAt >= valid)
			groups, processes := term.groups, term.processes
			term.scan(&p, at(now))
			require.Equal(t, due, term.groups > groups, "run %d step %d: scan", run, step)
			require.Equal(t, read, term.processes > processes, "run %d step %d: read", run, step)
			if !due {
				continue
			}
			outputs = outputs[:0]
			switch {
			case term.group == shellGroup:
				readGroup = shellGroup
				// The shell is no agent and was not read: whatever follows
				// it is another group.
			case read:
				switch {
				case term.argv[0] == "claude":
					valid = AgentRecheck
				case term.group != readGroup || valid == 0:
					valid = NoneRecheckFirst
				default:
					valid = min(max(2*valid, AgentRecheck), NoneRecheckMax)
				}
				readGroup, readAt = term.group, now
			}
		}
	}
}

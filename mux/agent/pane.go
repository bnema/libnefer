package agent

import "time"

// Pane timing.
const (
	// OutputQuiet is how long output must pause before the pane is scanned.
	OutputQuiet = 40 * time.Millisecond
	// OutputMaxLatency bounds the wait for a scan under continuous output.
	OutputMaxLatency = 120 * time.Millisecond
	// AgentRecheck is how long the identification of an agent stays valid
	// while the foreground process group does not change.
	AgentRecheck = 5 * time.Second
	// NoneRecheckFirst is how long "no agent" stays valid the first time. It
	// then lasts AgentRecheck, doubling up to NoneRecheckMax, so that a
	// process that execs an agent is still detected.
	NoneRecheckFirst = time.Second
	// NoneRecheckMax is the longest "no agent" stays valid.
	NoneRecheckMax = 8 * AgentRecheck
)

// Need is what a [Pane] asks its caller for next in a scan.
type Need uint8

const (
	// NeedNothing means no scan is due, or the scan is over.
	NeedNothing Need = iota
	// NeedForeground asks for [Pane.Foreground].
	NeedForeground
	// NeedProcess asks for [Pane.Process] about the process group Step.Group.
	NeedProcess
	// NeedScreen asks for the rows in [Pane.Rows], then [Pane.Screen].
	NeedScreen
)

// Step is the progress of one scan.
type Step struct {
	Need Need
	// Group is the foreground process group to describe, for NeedProcess.
	Group int
	// Update is the outcome of the scan. It is set on the step that ends it.
	// Schedule with [Pane.Deadline], which also counts pending output, rather
	// than with Update.Deadline.
	Update Update
}

// Pane follows the agent CLI of one pane: it tells when to scan, what a scan
// has to read, and what changed. The zero value is ready to use; replace it
// with the zero value to forget the pane. It is not safe for concurrent use.
//
// A scan starts with [Pane.Scan] and goes on as long as the returned Step
// asks for something. A call the last Step did not ask for does nothing. A
// scan left unfinished is lost, with its deadline: a caller that cannot answer
// because the pane is gone replaces the Pane with the zero value.
type Pane struct {
	tracker   Tracker
	extractor Extractor

	// pending is set by output until the next scan.
	pending     bool
	firstOutput time.Time
	lastOutput  time.Time
	// deadline is the tracker's pending decision time.
	deadline time.Time

	// The scan in progress.
	need      Need
	now       time.Time
	group     int
	sameGroup bool

	// Identification cache.
	readGroup  int
	groupKnown bool
	found      Kind
	readAt     time.Time
	noneRetry  time.Duration
	missed     bool

	identified Update

	// titleAtIdentify is the title seen when the agent was identified; the
	// title counts as agent-set once it differs.
	titleAtIdentify string
	titleKnown      bool
	titleFromAgent  bool
}

// Agent returns the agent identified by the last scan.
func (p *Pane) Agent() Kind { return p.tracker.Agent() }

// State returns the state published by the last scan.
func (p *Pane) State() State { return p.tracker.State() }

// Output records that the pane received output at now. Also call it once to
// have a screen read that will print nothing more, such as a dialog that was
// waiting before the pane was followed.
func (p *Pane) Output(now time.Time) {
	if !p.pending {
		p.pending = true
		p.firstOutput = now
	}
	p.lastOutput = now
}

// Deadline returns when the next scan is due, or the zero time when only new
// output can make one due.
func (p *Pane) Deadline() time.Time {
	if p.pending {
		return minTime(p.lastOutput.Add(OutputQuiet), p.firstOutput.Add(OutputMaxLatency))
	}
	return p.deadline
}

// Scan starts a scan when one is due at now. Output recorded after it, even
// during the scan, makes a new scan due.
func (p *Pane) Scan(now time.Time) Step {
	at := p.Deadline()
	if at.IsZero() || now.Before(at) {
		return Step{}
	}
	p.pending = false
	p.deadline = time.Time{}
	p.now = now
	return p.ask(NeedForeground)
}

// Foreground gives the foreground process group of the pane's terminal, or 0
// when it cannot be read. shellGroup is the group of the pane's shell, which
// is never an agent and is not described; pass 0 when the pane has no shell.
func (p *Pane) Foreground(group, shellGroup int) Step {
	if p.need != NeedForeground {
		return Step{}
	}
	if group <= 0 {
		p.groupKnown = false
		return p.identify(None)
	}
	if group == shellGroup {
		p.readGroup, p.groupKnown, p.found, p.missed = group, true, None, false
		return p.identify(None)
	}
	p.group = group
	p.sameGroup = p.groupKnown && group == p.readGroup
	if p.sameGroup {
		valid := AgentRecheck
		if p.found == None {
			valid = p.noneRetry
		}
		if p.now.Sub(p.readAt) < valid {
			return p.identify(p.found)
		}
	}
	step := p.ask(NeedProcess)
	step.Group = group
	return step
}

// Process describes the leader of the process group asked for, or another
// member when the leader is gone, as for [Identify]: its arguments or, only
// when they cannot be read, its name. Pass nil and "" when neither can.
func (p *Pane) Process(argv []string, comm string) Step {
	if p.need != NeedProcess {
		return Step{}
	}
	if len(argv) == 0 && comm == "" && !p.missed {
		// The group may be exiting: keep the previous identity for one scan
		// and read again at the next.
		p.missed = true
		p.groupKnown = false
		return p.identify(p.found)
	}
	found := Identify(argv, comm)
	switch {
	case found != None:
		p.noneRetry = 0
	case p.sameGroup && p.found == None && p.noneRetry > 0:
		p.noneRetry = min(max(2*p.noneRetry, AgentRecheck), NoneRecheckMax)
	default:
		p.noneRetry = NoneRecheckFirst
	}
	p.readGroup, p.groupKnown, p.found, p.readAt, p.missed = p.group, true, found, p.now, false
	return p.identify(found)
}

// Rows receives the screen when a Step asks for it: for each row of
// [Window], in screen order, BeginRow, WriteCell for every cell, and EndRow.
// The Pane does the rest; do not call the other methods.
func (p *Pane) Rows() *Extractor { return &p.extractor }

// Screen ends the scan, with the pane's terminal title, once the rows are
// written. An unchanged screen is not classified again.
func (p *Pane) Screen(title string) Step {
	if p.need != NeedScreen {
		return Step{}
	}
	if !p.titleKnown {
		p.titleAtIdentify, p.titleKnown = title, true
	} else if title != p.titleAtIdentify {
		p.titleFromAgent = true
	}
	var observed Update
	if p.extractor.Commit(title) {
		observed = p.tracker.Observe(Classify(p.tracker.Agent(), p.extractor.Input(title, p.titleFromAgent)), p.now)
	} else {
		observed = p.tracker.Tick(p.now)
	}
	return p.finish(mergeUpdates(p.identified, observed))
}

func (p *Pane) ask(need Need) Step {
	p.need = need
	return Step{Need: need}
}

// identify applies the identification of this scan.
func (p *Pane) identify(a Kind) Step {
	u := p.tracker.Identify(a, p.now)
	if u.AgentChanged {
		p.extractor.Forget()
		p.titleKnown = false
		p.titleFromAgent = false
	}
	if a == None {
		return p.finish(u)
	}
	p.identified = u
	p.extractor.Reset()
	return p.ask(NeedScreen)
}

func (p *Pane) finish(u Update) Step {
	p.need = NeedNothing
	p.deadline = u.Deadline
	return Step{Update: u}
}

// mergeUpdates folds an identification and the observation that followed it
// in the same scan into one transition.
func mergeUpdates(identified, observed Update) Update {
	if !identified.AgentChanged {
		return observed
	}
	out := observed
	out.AgentChanged = true
	out.From = identified.From
	if out.Rule == "" {
		out.Rule = identified.Rule
	}
	return out
}

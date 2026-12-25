package agent

import "time"

// Pane timing.
const (
	// OutputQuiet is how long output must pause before the pane is scanned. Each
	// output starts the pause again, unlike in vev, which scans up to 40 ms later:
	// a turn of about 2 s can end with Done in one and not in the other.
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
	// CancelDelay is how long after [Pane.Cancel] the scan is due again.
	CancelDelay = time.Second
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

// Step is the progress of one scan. A caller answers as long as Need is not
// NeedNothing. Finished alone cannot end that loop: the zero Step does not
// have it set.
type Step struct {
	Need Need
	// Group is the foreground process group to describe, for NeedProcess.
	Group int
	// Finished reports that this step ends a scan. The zero Step, returned
	// when no scan is due and for a call that was not asked for, does not.
	Finished bool
	// Update is the outcome of the scan. It is set on the finished step.
	// Schedule with [Pane.Deadline], which also counts pending output, rather
	// than with Update.Deadline.
	Update Update
}

// Pane follows the agent CLI of one pane: it tells when to scan, what a scan
// has to read, and what changed. The zero value is ready to use; replace it
// with the zero value to forget the pane. It is not safe for concurrent use.
//
// A scan starts with [Pane.Scan] and goes on until a Step is Finished. Only
// one runs at a time, and a call the last Step did not ask for does nothing. A
// caller that cannot answer calls [Pane.Cancel]. One whose pane is gone
// replaces the Pane with the zero value.
//
// The times given to a Pane must not go backwards: take them all in one place.
// A step back of less than a second counts as no time having passed. After a
// larger one, the next scan reads the foreground process again, and what was
// pending stays as far ahead of the new time as it was of the previous one.
type Pane struct {
	tracker   Tracker
	extractor Extractor

	// pending is set by output until the next scan.
	pending     bool
	firstOutput time.Time
	lastOutput  time.Time
	// deadline is the tracker's pending decision time.
	deadline time.Time
	// retryAt, when set, is when a cancelled scan is due again.
	retryAt time.Time

	// latest is the last time given.
	latest time.Time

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

	// unreported is the change of agent no finished scan has reported yet.
	unreported Update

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
	now = p.advance(now)
	if !p.pending {
		p.pending = true
		p.firstOutput = now
	}
	p.lastOutput = now
}

// Deadline returns when the next scan is due, or the zero time when only new
// output can make one due, and while a scan is unfinished.
func (p *Pane) Deadline() time.Time {
	if p.need != NeedNothing {
		return time.Time{}
	}
	if !p.retryAt.IsZero() {
		return p.retryAt
	}
	if p.pending {
		return minTime(p.lastOutput.Add(OutputQuiet), p.firstOutput.Add(OutputMaxLatency))
	}
	return p.deadline
}

// Scan starts a scan when one is due at now, and otherwise returns the zero
// Step, which asks for nothing and is not Finished. That is normal: output
// moves the Deadline, so a timer set for the previous one fires too early. Use
// the Update of a step only when it is Finished.
//
// Output recorded after Scan, even during the scan, makes a new scan due once
// this one ends.
func (p *Pane) Scan(now time.Time) Step {
	now = p.advance(now)
	at := p.Deadline()
	if at.IsZero() || now.Before(at) {
		return Step{}
	}
	p.pending = false
	p.retryAt = time.Time{}
	p.now = now
	return p.ask(NeedForeground)
}

// Cancel drops the unfinished scan, if any, because what it asks for cannot be
// read. A scan is due again [CancelDelay] after now, or at the time of a
// pending decision when that comes first, and new output does not bring it
// forward. A change of agent already found is reported by the next finished
// scan.
//
// The caller drops the answers asked for before a Cancel: the next scan may
// ask about the same process group, and a Pane cannot tell a late answer from
// a new one. A read that is only slow is better waited for than cancelled: a
// scan that waits costs nothing.
//
// Cancelling a scan at the end of an idle hold does not lengthen the turn.
// Before the hold starts, the Pane does not know yet that the screen is idle,
// and the delay counts as part of the turn.
func (p *Pane) Cancel(now time.Time) {
	now = p.advance(now)
	if p.need == NeedNothing {
		return
	}
	p.need = NeedNothing
	p.tracker.interrupt(now)
	p.retryAt = now.Add(CancelDelay)
	if p.deadline.After(now) {
		p.retryAt = minTime(p.retryAt, p.deadline)
	}
}

// smallStepBack is how far the time of a call can go back and still count as
// no time having passed.
const smallStepBack = time.Second

// advance records the time of a call and returns the time to use for it. After
// a small step back, that is the latest time given. After a larger one, the
// identification expires and every stored time moves back with it, so that no
// deadline is put off.
func (p *Pane) advance(now time.Time) time.Time {
	back := now.Sub(p.latest)
	if back < 0 && back > -smallStepBack {
		return p.latest
	}
	if back < 0 {
		for _, at := range [...]*time.Time{&p.firstOutput, &p.lastOutput, &p.deadline, &p.retryAt, &p.now} {
			shift(at, back)
		}
		p.tracker.shift(back)
		p.readAt = time.Time{}
	}
	p.latest = now
	return now
}

// Foreground gives the foreground process group of the pane's terminal, or 0
// when it cannot be read.
//
// shellGroup is the group of the shell the pane runs, or 0. That group is taken
// for no agent without being described, which spares a read each time the shell
// is back in the foreground. An agent the shell replaces itself with, as in
// "exec claude", keeps its group and is then not seen. Pass 0 to have it seen,
// and when the program of the pane is not a shell, for instance the agent
// itself: the group is then described like any other, with the same back-off.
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

// Process describes the leader of group, the one asked for, or another
// member when the leader is gone, as for [Identify]: its arguments or, only
// when they cannot be read, its name. Pass nil and "" when neither can. Do not
// call it with an answer asked for before a [Pane.Cancel].
func (p *Pane) Process(group int, argv []string, comm string) Step {
	if p.need != NeedProcess || group != p.group {
		return Step{}
	}
	if len(argv) == 0 && comm == "" && !p.missed {
		// The group may be exiting: keep the previous identity for one scan
		// and read again at the next.
		p.missed = true
		p.groupKnown = false
		return p.identify(p.tracker.Agent())
	}
	found := Identify(argv, comm)
	switch {
	case found != None:
		// The shell's group sets found to None without a read: reset, so that
		// it is read if the caller stops naming it.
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
// The rows are those of the live screen, not of a view the user scrolled back.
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
	return p.finish(observed)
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
	if u.AgentChanged && !p.unreported.AgentChanged {
		p.unreported = u
	}
	if a == None {
		return p.finish(u)
	}
	p.extractor.Reset()
	return p.ask(NeedScreen)
}

func (p *Pane) finish(u Update) Step {
	u = mergeUpdates(p.unreported, u)
	p.unreported = Update{}
	p.need = NeedNothing
	p.deadline = u.Deadline
	return Step{Finished: true, Update: u}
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

// Package agent detects what an agent CLI running in a pane is doing from its
// process identity and its rendered screen text. It knows Claude Code, Codex,
// opencode and zut.
//
// The package is pure: it performs no I/O, reads no clock, starts no
// goroutine and holds no lock.
//
// [Pane] follows one pane. Tell it about output with [Pane.Output], call
// [Pane.Scan] once [Pane.Deadline] is reached, and give what each [Step] asks
// for: the foreground process group, the arguments of its leader, the rows of
// the screen. The finished step reports state transitions and completed turns
// in its [Update]. [Pane.Cancel] drops a scan the caller cannot answer. Whether
// a completed turn was seen is the caller's business.
//
// A Deadline exists only after output, or while a decision is pending: an idle
// hold or the startup grace. The lifetimes of an identification
// ([AgentRecheck], [NoneRecheckFirst]) set no Deadline: the process is read
// again by the first scan after they expire. A process that execs an agent
// prints, which makes a scan due; if that scan comes while "no agent" is still
// valid and nothing is printed afterwards, the agent is found at the next
// output. A shell that execs an agent is a special case: see
// [Pane.Foreground].
//
// The parts of a Pane can be used alone: [Identify], [Window], [Extractor],
// [Classify] and [Tracker].
package agent

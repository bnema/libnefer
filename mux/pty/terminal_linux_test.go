//go:build linux

package pty

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain catches SIGHUP, so that programs do not start with it ignored when
// the tests do.
func TestMain(m *testing.M) {
	if paths, ok := os.LookupEnv(jobEnv); ok {
		in, out, _ := strings.Cut(paths, ":")
		if err := leaveJob(in, out); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	os.Exit(m.Run())
}

// jobEnv makes this test binary the program of leaveJob.
const jobEnv = "PTY_TEST_LEAVE_JOB"

// guard bounds a wait that only a bug makes long.
const guard = 10 * time.Second

func startTerminal(t *testing.T, o Options, script string, args ...string) *PTY {
	t.Helper()
	o.Command, o.Args = "/bin/sh", append([]string{"-c", script}, args...)
	o.Size = Size{Cols: 80, Rows: 24}
	p, err := Start(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// terminal is what a graphical terminal asks for.
var terminal = Options{ReadEndsAtExit: true, PatientClose: true}

// closeOptions covers both closes, and a Read that ends at the exit with each.
var closeOptions = map[string]Options{
	"default close":                    {},
	"default close, read ends at exit": {ReadEndsAtExit: true},
	"patient close":                    terminal,
}

// awaitOutput reads until marker shows up.
func awaitOutput(t *testing.T, p *PTY, marker string) {
	t.Helper()
	var out strings.Builder
	timer := time.AfterFunc(guard, func() { _ = p.Close() })
	defer timer.Stop()
	for b := make([]byte, 100); !strings.Contains(out.String(), marker); {
		n, err := p.Read(b)
		out.Write(b[:n])
		require.NoError(t, err, "output: %q", out.String())
	}
}

// readToEnd reads all the output of a program.
func readToEnd(t *testing.T, p *PTY) string {
	t.Helper()
	timer := time.AfterFunc(guard, func() { _ = signalProcessGroup(p.Pid(), syscall.SIGKILL); _ = p.Close() })
	defer func() { require.True(t, timer.Stop(), "the output never ends") }()
	out, err := io.ReadAll(p)
	require.NoError(t, err)
	return string(out)
}

func wait(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(guard):
		t.Fatal("still waiting for " + what)
	}
}

// real I/O: real programs on real terminals.
func TestNoGoroutineUnlessUsed(t *testing.T) {
	p := startTerminal(t, Options{}, "cat")
	p.Send(nil)
	p.Reply(nil)
	require.Nil(t, p.input.wake, "writer")
	require.Nil(t, p.exited, "watcher")
	require.NoError(t, p.Close())
	p.Send([]byte("late"))
	require.Nil(t, p.input.wake, "a PTY that is closed starts no writer")
}

// real I/O: real programs on real terminals.
func TestReadEndsWithTheProgram(t *testing.T) {
	tests := []struct {
		name  string
		lines int
		// atExit reads only once the program has exited, so that all its output
		// waits in the terminal; it must then fit there.
		atExit bool
	}{
		{name: "read while it prints", lines: 20000},
		{name: "read after the exit", lines: 500, atExit: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The job ignores the hangup and keeps the terminal.
			p := startTerminal(t, terminal, fmt.Sprintf(`trap '' HUP; sleep 60 & echo "job:$!"; seq 1 %d; printf last`, tt.lines))
			if tt.atExit {
				wait(t, p.exited, "the exit")
			}
			out := readToEnd(t, p)
			var job int
			_, err := fmt.Sscanf(out, "job:%d", &job)
			require.NoError(t, err)
			require.NoError(t, syscall.Kill(job, 0), "the job still runs")
			require.NoError(t, syscall.Kill(job, syscall.SIGKILL))

			var want strings.Builder
			fmt.Fprintf(&want, "job:%d\r\n", job)
			for i := 1; i <= tt.lines; i++ {
				fmt.Fprintf(&want, "%d\r\n", i)
			}
			require.Equal(t, want.String()+"last", out)
			require.NoError(t, p.Close())
			_, err = p.Read(make([]byte, 1))
			require.ErrorIs(t, err, os.ErrClosed)
		})
	}
}

// real I/O: a job that prints for ever.
func TestReadEndsDespiteAJobThatPrints(t *testing.T) {
	p := startTerminal(t, terminal, `trap '' HUP; yes & echo first`)
	require.Contains(t, readToEnd(t, p), "first")
	require.NoError(t, p.Close()) // yes cannot write any more
}

// real I/O: a job prints after the program has exited and the end was read.
func TestTheEndAtExitIsFinal(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	ask, answer := openFifo(t, in), openFifo(t, out)
	p := startTerminal(t, terminal, `trap '' HUP; (read line <"$0"; echo late; echo printed >"$1") & echo first`, in, out)
	t.Cleanup(func() { _ = signalProcessGroup(p.Pid(), syscall.SIGKILL) })
	require.Equal(t, "first\r\n", readToEnd(t, p))

	_, err := fmt.Fprintln(ask, "print")
	require.NoError(t, err)
	require.NoError(t, answer.SetReadDeadline(time.Now().Add(guard)))
	_, err = bufio.NewReader(answer).ReadString('\n')
	require.NoError(t, err)

	n, err := p.Read(make([]byte, 100))
	require.Zero(t, n)
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, p.Close())
	_, err = p.Read(make([]byte, 100))
	require.ErrorIs(t, err, os.ErrClosed)
}

// real I/O: a program leaves its terminal, then opens it again: the io.EOF in
// between is not the end.
func TestAnEndBeforeTheExitIsNotFinal(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	f := openFifo(t, gate)
	p := startTerminal(t, terminal, `exec </dev/null >/dev/null 2>&1; read line <"$0"; exec >/dev/tty; printf back`, gate)
	require.Empty(t, readToEnd(t, p), "while the program runs without its terminal")

	_, err := fmt.Fprintln(f, "go")
	require.NoError(t, err)
	wait(t, p.exited, "the exit")

	require.Equal(t, "back", readToEnd(t, p))
	n, err := p.Read(make([]byte, 1))
	require.Zero(t, n)
	require.ErrorIs(t, err, io.EOF, "the end after the exit")
}

// real I/O: output waits in the terminal of an exited program, once as much was
// read after the exit as may be. The number is written out: it is the bound that
// the documentation of Options.ReadEndsAtExit gives.
func TestReadAfterTheExitIsBounded(t *testing.T) {
	p := startTerminal(t, terminal, `printf left`)
	wait(t, p.exited, "the exit")
	p.drain.mu.Lock()
	p.drain.total = 256 << 10
	p.drain.mu.Unlock()

	n, err := p.Read(make([]byte, 100))

	require.Zero(t, n)
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, p.Close())
	_, err = p.Read(make([]byte, 100))
	require.ErrorIs(t, err, os.ErrClosed)
}

// real I/O: the program waits to be told to exit.
func TestAPendingReadEndsWithTheProgram(t *testing.T) {
	p := startTerminal(t, terminal, `trap '' HUP; sleep 60 & echo "job:$! ready"; read line; echo "got:$line"`)
	var job int
	b := make([]byte, 100)
	n, err := p.Read(b)
	require.NoError(t, err)
	_, err = fmt.Sscanf(string(b[:n]), "job:%d", &job)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(job, syscall.SIGKILL) })

	p.Send([]byte("leave\n"))
	require.Contains(t, readToEnd(t, p), "got:leave")
	require.NoError(t, syscall.Kill(job, 0), "the job still runs")
}

// real I/O: the context of Start still reaches the group of a program that
// exited, until Close.
func TestContextReachesTheGroupAfterTheExit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The default Read: it ends once the job has left the terminal too.
	p, err := Start(ctx, Options{
		Command: "/bin/sh", Args: []string{"-c", `trap '' HUP; sleep 60 & echo started`},
		PatientClose: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	wait(t, p.exited, "the exit")

	cancel()

	require.Contains(t, readToEnd(t, p), "started")
}

// real I/O: input sent just before Close.
func TestInputSentJustBeforeCloseArrives(t *testing.T) {
	for name, o := range closeOptions {
		t.Run(name, func(t *testing.T) {
			for range 20 {
				// In a file: Close may free the terminal before its last output is read.
				saved := filepath.Join(t.TempDir(), "saved")
				p := startTerminal(t, o, `trap '' HUP; stty -echo; echo ready; read line; echo "$line" > "$0"`, saved)
				awaitOutput(t, p, "ready")
				p.Send([]byte("answer\n"))
				require.NoError(t, p.Close())
				got, err := os.ReadFile(saved)
				require.NoError(t, err)
				require.Equal(t, "answer\n", string(got))
			}
		})
	}
}

// real I/O: Send copies, and keeps its order.
func TestSendCopies(t *testing.T) {
	p := startTerminal(t, Options{}, `stty raw -echo; echo ready; head -c 6`)
	awaitOutput(t, p, "ready\n")
	b := []byte("abc")
	p.Send(b)
	copy(b, "def")
	p.Reply(b)
	copy(b, "xxx")
	awaitOutput(t, p, "abcdef")
}

// real I/O: more input than the terminal takes, from both sides at once. Neither
// cuts the other: the program sees one whole, then the other.
func TestWriteAndSendDoNotCutEachOther(t *testing.T) {
	const size = 1 << 20
	p := startTerminal(t, Options{}, fmt.Sprintf(`stty raw -echo; echo ready; head -c %d | tr -s ab; echo`, 2*size))
	awaitOutput(t, p, "ready\n")
	written := make(chan error, 1)
	go func() {
		_, err := p.Write(bytes.Repeat([]byte("a"), size))
		written <- err
	}()
	p.Send(bytes.Repeat([]byte("b"), size))

	require.Contains(t, []string{"ab\n", "ba\n"}, readToEnd(t, p))
	require.NoError(t, <-written)
}

// stalled starts a program that reads one byte of input, says so, then reads no
// more until resume is called. It then reads count bytes in all, says so, and
// prints the next byte it gets.
func stalled(t *testing.T, count int) (p *PTY, resume func()) {
	t.Helper()
	gate := filepath.Join(t.TempDir(), "gate")
	f := openFifo(t, gate)
	p = startTerminal(t, Options{}, fmt.Sprintf(`stty raw -echo; echo ready; head -c 1 >/dev/null; echo started; read line <"$0"; head -c %d >/dev/null; echo got; head -c 1; echo`, count-1), gate)
	awaitOutput(t, p, "ready\n")
	return p, func() {
		_, err := fmt.Fprintln(f, "go")
		require.NoError(t, err)
	}
}

// heap returns the live heap.
func heap() int64 {
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}

// real I/O: two large pieces of input, the second queued while the first is
// written, so that both buffers of the queue grow.
func TestSentBuffersAreNotKept(t *testing.T) {
	const size = 16 << 20
	p, resume := stalled(t, 2*size)
	input := make([]byte, size)
	before := heap()

	p.Send(input)
	awaitOutput(t, p, "started\n") // the first is being written
	p.Send(input)
	resume()
	awaitOutput(t, p, "got\n")
	p.Send([]byte("k")) // written once the writer is done with what came before
	awaitOutput(t, p, "k\n")

	require.Less(t, heap()-before, int64(size/2))
	runtime.KeepAlive(input)
	require.NoError(t, p.Close())
}

// real I/O: the program does not read, so the first input stays in the write.
func TestReplyCountsTheInputBeingWritten(t *testing.T) {
	p, resume := stalled(t, maxReplies)
	p.Send(make([]byte, maxReplies))
	awaitOutput(t, p, "started\n")

	p.Reply([]byte("x"))

	p.input.mu.Lock()
	queued := len(p.input.queue)
	p.input.mu.Unlock()
	require.Zero(t, queued, "a reply over the limit was queued")

	resume()
	awaitOutput(t, p, "got\n")
	p.Send([]byte("k"))
	awaitOutput(t, p, "k\n")
}

// real I/O: the queue writes to a real terminal. It is filled and stopped before
// its goroutine starts, so that the goroutine takes the input and ends in one
// turn: no later turn resets the count of the bytes being written.
func TestNothingIsBeingWrittenOnceTheQueueStops(t *testing.T) {
	p := startTerminal(t, Options{}, "exec sleep 60")
	wake, done := make(chan struct{}, 1), make(chan struct{})
	p.input.wake, p.input.done = wake, done // Send starts no goroutine
	p.Send([]byte("k"))
	p.input.stop()

	go p.input.write(p.master, wake, done)
	wait(t, p.input.done, "the writer")

	p.input.mu.Lock()
	defer p.input.mu.Unlock()
	require.Zero(t, p.input.writing)
}

// real I/O: a write to the real terminal fails. Linux does not fail one while
// the terminal is open, whatever the program does, so a deadline does it.
func TestAFailedWriteStopsTheQueue(t *testing.T) {
	p := startTerminal(t, Options{}, "exec sleep 60")
	require.NoError(t, p.master.SetWriteDeadline(time.Now()))

	p.Send([]byte("lost"))
	wait(t, p.input.done, "the writer")
	p.Send([]byte("late"))

	p.input.mu.Lock()
	defer p.input.mu.Unlock()
	require.True(t, p.input.stopped)
	require.Empty(t, p.input.queue, "input queued for a writer that is gone")
}

// The queue is looked at with no goroutine to empty it, so that what it holds
// does not depend on timing.
func TestReplyDropsOverTheLimit(t *testing.T) {
	p := &PTY{}
	p.input.wake = make(chan struct{}, 1) // no writer starts
	reply := make([]byte, 1000)
	for range 4 * maxReplies / len(reply) {
		p.Reply(reply)
	}
	held := maxReplies / len(reply) * len(reply)
	require.Len(t, p.input.queue, held)

	p.Reply(make([]byte, maxReplies-held))
	require.Len(t, p.input.queue, maxReplies, "up to the limit")
	p.Reply([]byte("k"))
	require.Len(t, p.input.queue, maxReplies)

	p.Send(make([]byte, 2*maxReplies))
	p.Send([]byte("k"))
	require.Len(t, p.input.queue, 3*maxReplies+1, "keys and pastes always wait")
}

// real I/O: a program that never reads.
func TestInputToAProgramThatNeverReadsDoesNotBlock(t *testing.T) {
	p := startTerminal(t, Options{}, "stty raw -echo; echo ready; exec sleep 60")
	awaitOutput(t, p, "ready")
	reply := make([]byte, 1000)
	for range 4 * maxReplies / len(reply) {
		p.Reply(reply)
	}
	p.Send(make([]byte, 2*maxReplies))
	require.NoError(t, p.Close())
	wait(t, p.input.done, "the writer")
}

// real I/O: real programs and the real grace periods; the durations asserted are
// lower bounds that the kernel cannot shorten.
func TestPatientClose(t *testing.T) {
	tests := []struct {
		name, script string
		code         int // -1 when it is killed
		least        time.Duration
		saves        bool
	}{
		{name: "leaves at the signal", script: `trap 'echo done > "$0"; exit 3' HUP; echo ready; sleep 60 & wait`, code: 3, saves: true},
		{name: "leaves at the end of its input", script: `trap '' HUP; echo ready; while read line; do :; done; echo done > "$0"; exit 3`, code: 3, least: hangupGrace, saves: true},
		{name: "prints for longer than it can", script: `trap 'for i in 1 2 3 4 5 6 7; do echo $i; sleep 0.1; done; echo done > "$0"; exit 3' HUP; echo ready; sleep 60 & wait`, code: 3, least: 700 * time.Millisecond, saves: true},
		{name: "ignores everything", script: `trap '' HUP; echo ready; exec sleep 60`, code: -1, least: killGracePeriod},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			saved := filepath.Join(t.TempDir(), "saved")
			p := startTerminal(t, terminal, tt.script, saved)
			awaitOutput(t, p, "ready")
			go func() { _, _ = io.Copy(io.Discard, p) }()
			start := time.Now()
			require.NoError(t, p.Close())
			require.GreaterOrEqual(t, time.Since(start), tt.least)
			require.Equal(t, tt.code, p.cmd.ProcessState.ExitCode(), "%v", p.cmd.ProcessState)
			if tt.saves {
				got, err := os.ReadFile(saved)
				require.NoError(t, err)
				require.Equal(t, "done\n", string(got))
			}
		})
	}
}

// leaveJob is a program that exits while a job stays in its process group,
// with SIGHUP at its default. Another group has the terminal by then, so that
// the exit itself does not hang up the job.
func leaveJob(in, out string) error {
	job := exec.Command("/bin/sh", "-c", `read line <"$0"; echo "$line" >"$1"`, in, out)
	if err := job.Start(); err != nil {
		return err
	}
	other := exec.Command("sleep", "60")
	other.Stdin = os.Stdin
	other.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Ctty: 0}
	return other.Start()
}

// openFifo opens both ends, so that no open and no write waits for the peer.
func openFifo(t *testing.T, path string) *os.File {
	t.Helper()
	require.NoError(t, syscall.Mkfifo(path, 0o600))
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// real I/O: the job of an exited program answers after Close only if nothing
// signalled it: a process with SIGHUP pending runs no more.
func TestPatientCloseDoesNotSignalAnExitedProgram(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	ask, answer := openFifo(t, in), openFifo(t, out)
	p, err := Start(t.Context(), Options{
		Command:      os.Args[0],
		Env:          HelperEnv(jobEnv + "=" + in + ":" + out),
		PatientClose: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	t.Cleanup(func() { _ = signalProcessGroup(p.Pid(), syscall.SIGKILL) })
	wait(t, p.exited, "the exit")

	require.NoError(t, p.Close())

	_, err = fmt.Fprintln(ask, "alive")
	require.NoError(t, err)
	require.NoError(t, answer.SetReadDeadline(time.Now().Add(guard)))
	line, err := bufio.NewReader(answer).ReadString('\n')
	require.NoError(t, err, "the job was signalled")
	require.Equal(t, "alive\n", line)
}

// real I/O: a shell that survives the signal leaves as if its window had closed.
func TestShellThatSurvivesTheSignalSavesItsHistory(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("needs bash")
	}
	history := filepath.Join(t.TempDir(), "history")
	o := terminal
	o.Command, o.Args, o.Size = bash, []string{"--norc", "--noprofile", "-i"}, Size{Cols: 80, Rows: 24}
	o.Env = append(os.Environ(), "HOME="+t.TempDir(), "HISTFILE="+history, "PS1=> ")
	p, err := Start(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	p.Send([]byte("trap '' HUP; echo ig''nored\n"))
	awaitOutput(t, p, "ignored")

	require.NoError(t, p.Close())

	require.True(t, p.cmd.ProcessState.Exited(), "%v", p.cmd.ProcessState)
	got, err := os.ReadFile(history)
	require.NoError(t, err)
	require.Contains(t, string(got), "trap '' HUP")
}

// real I/O: the terminal goes away while it is read and written.
func TestCloseEndsWhatWaits(t *testing.T) {
	for name, o := range closeOptions {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := startTerminal(t, o, `trap '' HUP; stty raw -echo; echo ready; exec sleep 60`)
			awaitOutput(t, p, "ready")
			read := make(chan error, 1)
			go func() {
				_, err := io.Copy(io.Discard, p)
				read <- err
			}()
			p.Send(make([]byte, 1<<20)) // more than the terminal takes
			select {
			case <-p.Closing():
				t.Fatal("closing before Close")
			default:
			}

			var all sync.WaitGroup
			for range 3 {
				all.Go(func() {
					assert.NoError(t, p.Close())
					assert.NotNil(t, p.cmd.ProcessState, "Close returned before the end")
				})
			}
			wait(t, p.Closing(), "Closing")
			all.Wait()

			select {
			case <-read: // io.Copy hides an io.EOF
			case <-time.After(guard):
				t.Fatal("the read goes on")
			}
			wait(t, p.input.done, "the writer")
			p.Send([]byte("late"))
			_, err := p.ForegroundPgid()
			require.Error(t, err)
			require.Error(t, p.Resize(Size{Cols: 1, Rows: 1}))
			require.NoError(t, p.Close(), "again")
			_, err = p.Read(make([]byte, 1))
			require.Error(t, err)
		})
	}
}

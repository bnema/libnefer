//go:build linux || darwin

package pty

import (
	"math"
	"os"
	"sync"
)

// maxReplies is the unwritten input over which Reply drops.
const maxReplies = 1 << 20

// maxKept is the largest buffer the queue keeps once it is written, so that a
// large input does not stay in memory.
const maxKept = 64 << 10

// input is the queue of Send and Reply. Its goroutine starts with the first
// bytes queued.
type input struct {
	mu      sync.Mutex
	queue   []byte
	writing int           // size of what is being written
	wake    chan struct{} // nil until the goroutine starts
	done    chan struct{} // closed when the goroutine ends
	stopped bool          // nothing more is queued
}

// Send queues input for the program and returns at once, even when the program
// does not read. It copies b. The queue has no bound.
//
// Input queued before Close still reaches a program that reads it before the
// terminal goes away: when the program exits, or after 500 ms with
// Options.PatientClose. Later calls do nothing, and so do calls after a write to
// the terminal has failed.
func (p *PTY) Send(b []byte) { p.input.add(p.master, b, math.MaxInt) }

// Reply is Send for what the program asked for, such as a terminal query. It
// drops b when it would bring the unwritten input over 1 MiB, because a program
// can ask without ever reading. Counted are the bytes of Send and Reply that are
// not yet written to the terminal; those being written count until all of them
// are. Those of Write are not counted.
func (p *PTY) Reply(b []byte) { p.input.add(p.master, b, maxReplies) }

func (q *input) add(master *os.File, b []byte, limit int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped || len(b) == 0 || len(b) > limit-len(q.queue)-q.writing {
		return
	}
	q.queue = append(q.queue, b...)
	if q.wake == nil {
		q.wake, q.done = make(chan struct{}, 1), make(chan struct{})
		go q.write(master, q.wake, q.done)
	}
	q.signal()
}

// stop ends the goroutine once it has written what is queued.
func (q *input) stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stopped = true
	if q.wake != nil {
		q.signal()
	}
}

// signal wakes the goroutine; mu is held.
func (q *input) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// write writes the queue to master, swapping two buffers so that a warm queue
// does not allocate.
func (q *input) write(master *os.File, wake <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	var out []byte
	for range wake {
		q.mu.Lock()
		out, q.queue = q.queue, out[:0]
		q.writing = len(out)
		stopped := q.stopped
		q.mu.Unlock()
		if len(out) > 0 {
			if _, err := master.Write(out); err != nil {
				q.mu.Lock()
				q.stopped, q.queue = true, nil
				q.mu.Unlock()
				return
			}
			q.mu.Lock()
			q.writing = 0
			q.mu.Unlock()
		}
		if cap(out) > maxKept {
			out = nil // the other buffer was checked when it was written
		}
		if stopped { // the last input went
			return
		}
	}
}

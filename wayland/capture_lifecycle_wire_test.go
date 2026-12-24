package wayland_test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/capture"
)

// objectLedger is the server's view of the capture objects the client created
// and has not destroyed.
type objectLedger struct {
	mu      sync.Mutex
	live    map[uint32]string // object id -> kind
	created map[string]int
	gone    []uint32 // destroy requests of the managers, by manager id
}

// destroyOpcode is the destructor of each kind of capture object.
var destroyOpcode = map[string]uint16{"source": 0, "session": 1, "frame": 0, "pool": 1, "buffer": 0}

func (l *objectLedger) add(kind string, id uint32) {
	l.live[id] = kind
	l.created[kind]++
}

// track records one request before the capture server answers it.
func (l *objectLedger) track(cs *captureServer, obj uint32, op uint16, body []byte) {
	cs.mu.Lock()
	srcMgr, copyMgr, shm := cs.srcMgr.id, cs.copyMgr.id, cs.shm.id
	cs.mu.Unlock()
	arg := func() uint32 { return uint32(body[0]) | uint32(body[1])<<8 | uint32(body[2])<<16 | uint32(body[3])<<24 }
	l.mu.Lock()
	defer l.mu.Unlock()
	switch kind, live := l.live[obj]; {
	case live && op == destroyOpcode[kind] && len(body) == 0: // destructors take no argument
		delete(l.live, obj)
	case live && kind == "session" && op == 0:
		l.add("frame", arg())
	case live && kind == "pool" && op == 0:
		l.add("buffer", arg())
	case obj == srcMgr && op == 0:
		l.add("source", arg())
	case obj == copyMgr && op == 0:
		l.add("session", arg())
	case obj == shm && op == 0:
		l.add("pool", arg())
	case obj == srcMgr && op == 1, obj == copyMgr && op == 2, obj == shm && op == 1:
		l.gone = append(l.gone, obj)
	}
}

// liveKinds lists the kinds of the objects not destroyed yet.
func (l *objectLedger) liveKinds() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := map[string]int{}
	for _, k := range l.live {
		n[k]++
	}
	return n
}

func (l *objectLedger) count(kind string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.created[kind]
}

// ledgerEnv is a capEnv whose server keeps an objectLedger.
func ledgerEnv(t *testing.T, w, h uint32, formats ...uint32) (*capEnv, *objectLedger) {
	t.Helper()
	e := newCapEnv(t, w, h, formats...)
	l := &objectLedger{live: map[uint32]string{}, created: map[string]int{}}
	e.cs.srv.mu.Lock()
	e.cs.srv.hook = func(obj uint32, op uint16, body []byte) {
		l.track(e.cs, obj, op, body)
		e.cs.handle(obj, op, body)
	}
	e.cs.srv.mu.Unlock()
	return e, l
}

// requireOnlyBuffer checks that a finished capture left nothing but the
// cached buffer (or nothing when none was made).
func requireOnlyBuffer(t *testing.T, e *capEnv, l *objectLedger, buffers int) {
	t.Helper()
	require.NoError(t, e.c.Roundtrip())
	want := map[string]int{}
	if buffers > 0 {
		want["buffer"] = buffers
	}
	require.Equal(t, want, l.liveKinds())
}

// mappings counts this process's mappings of capture memfds: the client's and
// the server's.
func mappings(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile("/proc/self/maps")
	require.NoError(t, err)
	return strings.Count(string(b), "memfd:wayland-capture")
}

// TestCaptureCancelAtEachWait cancels while Capture waits for each thing it
// can wait for.
func TestCaptureCancelAtEachWait(t *testing.T) {
	tests := []struct {
		name    string
		arrange func(e *capEnv, l *objectLedger, cancel context.CancelFunc)
		buffers int
	}{
		{"constraints", func(e *capEnv, _ *objectLedger, cancel context.CancelFunc) {
			e.cs.setSession(func(uint32, int) { cancel() })
		}, 0},
		{"the end of a constraint batch", func(e *capEnv, _ *objectLedger, cancel context.CancelFunc) {
			e.cs.setSession(func(s uint32, _ int) {
				e.cs.srv.write(frame(s, 0, appendU32(appendU32(nil, 2), 2)))
				cancel()
			})
		}, 0},
		{"the frame", func(e *capEnv, _ *objectLedger, cancel context.CancelFunc) {
			cancelOnCapture(e, cancel)
		}, 1},
		{"the new constraints of a retry", func(e *capEnv, l *objectLedger, cancel context.CancelFunc) {
			var sess uint32
			e.cs.setSession(func(s uint32, _ int) { sess = s; e.cs.sendConstraints(s) })
			e.cs.setCapture(func(fr uint32, _ int) {
				e.cs.srv.write(frame(sess, 1, appendU32(nil, fmtARGB))) // a batch starts
				e.cs.srv.write(frame(fr, 4, appendU32(nil, 1)))
			})
			// The client destroys the failed frame, then waits for the batch.
			e.cs.srv.mu.Lock()
			hook := e.cs.srv.hook
			e.cs.srv.hook = func(obj uint32, op uint16, body []byte) {
				l.mu.Lock()
				failed := l.live[obj] == "frame" && op == 0 && len(body) == 0
				l.mu.Unlock()
				hook(obj, op, body)
				if failed {
					cancel()
				}
			}
			e.cs.srv.mu.Unlock()
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, l := ledgerEnv(t, 2, 2, fmtARGB)
			ctx, cancel := context.WithCancel(capCtx(t))
			defer cancel()
			tt.arrange(e, l, cancel)

			var f capture.Frame
			require.ErrorIs(t, e.cp.Capture(ctx, e.tl, &f), context.Canceled)

			require.Empty(t, f.Pix, "nothing is delivered")
			requireOnlyBuffer(t, e, l, tt.buffers)
			e.cs.setSession(nil)
			e.cs.setCapture(nil)
			require.NoError(t, e.cp.Capture(capCtx(t), e.tl, &f), "the capturer still works")
		})
	}
}

func TestCaptureWithDoneContextSendsNothing(t *testing.T) {
	e, l := ledgerEnv(t, 2, 2, fmtARGB)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var f capture.Frame
	require.ErrorIs(t, e.cp.Capture(ctx, e.tl, &f), context.Canceled)
	require.NoError(t, e.c.Roundtrip())
	require.Zero(t, l.count("source"))

	_, cs, out := newOutputCap(t, 2, 2)
	require.ErrorIs(t, out.Capture(ctx, captureOutputGlobal, &f), context.Canceled)
	require.Zero(t, cs.count(cs.srcMgr.id, 0))
}

// TestCaptureRefusedOrGone covers the compositor saying no, and the toplevel
// going away at each point of a capture.
func TestCaptureRefusedOrGone(t *testing.T) {
	closeToplevel := func(e *capEnv) { e.cs.srv.write(frame(handleOne, opHClosed, nil)) }
	tests := []struct {
		name    string
		arrange func(t *testing.T, e *capEnv)
		want    error
		buffers int
		sources int
	}{
		{"constraints without a size", func(_ *testing.T, e *capEnv) {
			e.cs.setSession(func(s uint32, _ int) { e.cs.srv.write(frame(s, 4, nil)) })
		}, capture.ErrDenied, 0, 1},
		{"closed, not dispatched yet", func(t *testing.T, e *capEnv) {
			closeToplevel(e)
			eventually(t, func() bool { return e.l.Pending() > 0 }, "closed event")
		}, capture.ErrGone, 0, 0},
		{"closed while waiting for the frame", func(_ *testing.T, e *capEnv) {
			var sess uint32
			e.cs.setSession(func(s uint32, _ int) { sess = s; e.cs.sendConstraints(s) })
			e.cs.setCapture(func(fr uint32, _ int) {
				closeToplevel(e)
				e.cs.srv.write(frame(sess, 5, nil))
				e.cs.srv.write(frame(fr, 4, appendU32(nil, 2)))
			})
		}, capture.ErrGone, 1, 1},
		{"closed while waiting for retry constraints", func(_ *testing.T, e *capEnv) {
			var sess uint32
			e.cs.setSession(func(s uint32, _ int) { sess = s; e.cs.sendConstraints(s) })
			e.cs.setCapture(func(fr uint32, _ int) {
				e.cs.srv.write(frame(sess, 1, appendU32(nil, fmtARGB)))
				e.cs.srv.write(frame(fr, 4, appendU32(nil, 1)))
				closeToplevel(e)
				e.cs.srv.write(frame(sess, 5, nil))
			})
		}, capture.ErrGone, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, l := ledgerEnv(t, 2, 2, fmtARGB)
			tt.arrange(t, e)

			var f capture.Frame
			require.ErrorIs(t, e.cp.Capture(capCtx(t), e.tl, &f), tt.want)

			require.Empty(t, f.Pix)
			requireOnlyBuffer(t, e, l, tt.buffers)
			require.Equal(t, tt.sources, l.count("source"))
		})
	}
}

// TestOutputCaptureRemovedBeforeTheFrame removes the output while the session
// is being set up.
func TestOutputCaptureRemovedBeforeTheFrame(t *testing.T) {
	_, cs, cp := newOutputCap(t, 2, 2)
	cs.setSession(func(s uint32, _ int) {
		cs.srv.remove(captureOutputGlobal)
		cs.srv.write(frame(s, 5, nil))
	})
	var f capture.Frame
	require.ErrorIs(t, cp.Capture(capCtx(t), captureOutputGlobal, &f), capture.ErrGone)
}

// TestCaptureConnectionLost ends the connection at each wait: the error is the
// transport's, not a compositor verdict, and closing still frees the memory.
func TestCaptureConnectionLost(t *testing.T) {
	for _, at := range []string{"constraints", "frame"} {
		t.Run(at, func(t *testing.T) {
			e := newCapEnv(t, 2, 2, fmtARGB)
			before := mappings(t)
			if at == "constraints" {
				e.cs.setSession(func(uint32, int) { e.cs.srv.closeConn() })
			} else {
				e.cs.setCapture(func(uint32, int) { e.cs.srv.closeConn() })
			}

			var f capture.Frame
			err := e.cp.Capture(capCtx(t), e.tl, &f)

			require.ErrorContains(t, err, "capture: dispatch: ")
			for _, verdict := range []error{capture.ErrDenied, capture.ErrGone, capture.ErrStopped, context.DeadlineExceeded} {
				require.NotErrorIs(t, err, verdict)
			}
			require.Empty(t, f.Pix)
			_ = e.cp.Close() // the requests fail on the dead connection
			e.cs.mu.Lock()
			serverSide := len(e.cs.pools)
			e.cs.mu.Unlock()
			require.Equal(t, before+serverSide, mappings(t), "the client unmapped its buffer")
		})
	}
}

// TestCaptureAllocationFailure makes the kernel refuse the buffer memory.
func TestCaptureAllocationFailure(t *testing.T) {
	tests := []struct {
		name     string
		resource int
		limit    uint64
		want     error
		step     string
	}{
		{"no descriptor left", unix.RLIMIT_NOFILE, 0, unix.EMFILE, "memfd"},
		{"file too large", unix.RLIMIT_FSIZE, 1, unix.EFBIG, "size memfd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			signal.Ignore(syscall.SIGXFSZ)
			defer signal.Reset(syscall.SIGXFSZ)
			e, l := ledgerEnv(t, 64, 64, fmtARGB)
			var old unix.Rlimit
			require.NoError(t, unix.Getrlimit(tt.resource, &old))
			restore := func() { require.NoError(t, unix.Setrlimit(tt.resource, &old)) }
			defer restore()
			// Lowered once the session exists, while the client waits.
			e.cs.setSession(func(s uint32, _ int) {
				if err := unix.Setrlimit(tt.resource, &unix.Rlimit{Cur: tt.limit, Max: old.Max}); err != nil {
					t.Error(err)
				}
				e.cs.sendConstraints(s)
			})
			require.NoError(t, e.c.Roundtrip())
			fds := openFDs(t)

			var f capture.Frame
			err := e.cp.Capture(capCtx(t), e.tl, &f)
			restore()

			require.ErrorIs(t, err, tt.want)
			require.ErrorContains(t, err, "capture: allocate buffer: capture: "+tt.step)
			require.Equal(t, fds, openFDs(t), "no descriptor leaked")
			requireOnlyBuffer(t, e, l, 0)
			require.Zero(t, l.count("pool"))
			e.cs.setSession(nil)
			require.NoError(t, e.cp.Capture(capCtx(t), e.tl, &f), "the next capture allocates")
		})
	}
}

// TestCaptureUnusableConstraints: what the compositor announces cannot be a
// buffer, at first or when it changes for the retry.
func TestCaptureUnusableConstraints(t *testing.T) {
	tests := []struct {
		name    string
		w, h    uint32
		formats []uint32
		retry   bool // the usable constraints are replaced by these
	}{
		{"zero width", 0, 4, []uint32{fmtARGB}, false},
		{"zero height", 4, 0, []uint32{fmtARGB}, false},
		{"no format", 4, 4, nil, false},
		{"zero size on retry", 0, 0, []uint32{fmtARGB}, true},
		{"format gone on retry", 4, 4, []uint32{0x34325241}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, l := ledgerEnv(t, 4, 4, fmtARGB)
			change := func() { e.cs.width, e.cs.height, e.cs.formats = tt.w, tt.h, tt.formats }
			buffers := 0
			if tt.retry {
				var sess uint32
				e.cs.setSession(func(s uint32, _ int) { sess = s; e.cs.sendConstraints(s) })
				e.cs.setCapture(func(fr uint32, _ int) {
					change()
					e.cs.sendConstraints(sess)
					e.cs.srv.write(frame(fr, 4, appendU32(nil, 1)))
				})
				if tt.w != 0 {
					buffers = 1 // refused before the old buffer is replaced
				}
			} else {
				change()
			}

			var f capture.Frame
			require.ErrorIs(t, e.cp.Capture(capCtx(t), e.tl, &f), capture.ErrUnsupported)

			require.Empty(t, f.Pix)
			requireOnlyBuffer(t, e, l, buffers)
		})
	}
}

// TestCaptureBufferReuseAndRelease follows the buffer through captures of
// changing geometry and format, then Close.
func TestCaptureBufferReuseAndRelease(t *testing.T) {
	before := mappings(t)
	e, l := ledgerEnv(t, 4, 4, fmtARGB)
	require.NoError(t, e.c.Roundtrip())
	fds := openFDs(t)
	steps := []struct {
		w, h, format uint32
		pools        int // created so far
	}{
		{4, 4, fmtARGB, 1},
		{4, 4, fmtARGB, 1}, // same: reused
		{8, 4, fmtARGB, 2},
		{8, 2, fmtARGB, 3},
		{8, 2, fmtXRGB, 4},
	}
	var f capture.Frame
	for i, s := range steps {
		e.cs.width, e.cs.height, e.cs.formats = s.w, s.h, []uint32{s.format}
		require.NoError(t, e.cp.Capture(capCtx(t), e.tl, &f), "step %d", i)
		require.Equal(t, [3]int{int(s.w), int(s.h), int(s.w * 4)}, [3]int{f.Width, f.Height, f.Stride}, "step %d", i)
		require.Equal(t, s.format, f.Format, "step %d", i)
		require.Len(t, f.Pix, int(s.w*s.h*4), "step %d", i)
		requireOnlyBuffer(t, e, l, 1)
		require.Equal(t, s.pools, l.count("pool"), "step %d", i)
		e.cs.mu.Lock()
		serverSide := len(e.cs.pools)
		e.cs.mu.Unlock()
		// The server keeps one mapping per pool id, the client one buffer.
		require.Equal(t, before+serverSide+1, mappings(t), "step %d", i)
		require.Equal(t, fds, openFDs(t), "step %d", i)
	}

	require.NoError(t, e.cp.Close())

	requireOnlyBuffer(t, e, l, 0)
	l.mu.Lock()
	defer l.mu.Unlock()
	require.ElementsMatch(t, []uint32{e.cs.srcMgr.id, e.cs.copyMgr.id}, l.gone, "wl_shm v1 has no release")
	e.cs.mu.Lock()
	defer e.cs.mu.Unlock()
	require.Equal(t, before+len(e.cs.pools), mappings(t), "the client unmapped its buffer")
	require.ErrorIs(t, e.cp.Capture(capCtx(t), e.tl, &f), wayland.ErrClosed)
}

// TestCapturerMissingEachGlobal: a constructor that cannot finish destroys
// what it had bound.
func TestCapturerMissingEachGlobal(t *testing.T) {
	toplevel := []wireGlobal{{srcMgrGlobal, srcMgrIface, 1}, {copyMgrGlobal, copyMgrIface, 1}, {shmGlobal, shmIface, 2}}
	output := []wireGlobal{{srcMgrGlobal, outputSrcIface, 1}, {copyMgrGlobal, copyMgrIface, 1}, {shmGlobal, shmIface, 2}}
	for name, globals := range map[string][]wireGlobal{"toplevel": toplevel, "output": output} {
		for missing := range globals {
			t.Run(fmt.Sprintf("%s without %s", name, globals[missing].iface), func(t *testing.T) {
				announced := []wireGlobal{{listGlobal, listIface, 1}}
				for i, g := range globals {
					if i != missing {
						announced = append(announced, g)
					}
				}
				c, srv := connectWire(t, announced, nil)
				cs := installCaptureServer(t, srv, 1, 1, fmtARGB)
				var err error
				if name == "toplevel" {
					l, lerr := capture.NewLister(c)
					require.NoError(t, lerr)
					var cp *capture.Capturer
					cp, err = capture.NewCapturer(c, l, nil)
					require.Nil(t, cp)
				} else {
					var cp *capture.OutputCapturer
					cp, err = capture.NewOutputCapturer(c, nil)
					require.Nil(t, cp)
				}

				require.ErrorIs(t, err, capture.ErrUnsupported)
				var ce *wayland.CapabilityError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, globals[missing].iface, ce.Name)
				require.NoError(t, c.Roundtrip())
				// Globals are bound in order: the earlier ones are destroyed.
				destroyOp := []uint16{1, 2}
				for i := range min(missing, 2) {
					require.Equal(t, 1, cs.count(srv.waitBound(globals[i].name).id, destroyOp[i]), globals[i].iface)
				}
			})
		}
	}
}

// TestListerChangedAndAfterClose: Changed signals parked events, and events
// after Close are dropped.
func TestListerChangedAndAfterClose(t *testing.T) {
	c, srv, l, list := connectLister(t)
	announce(srv, list, handleOne, "a", "A", "1")
	select {
	case <-l.Changed():
	case <-capCtx(t).Done():
		t.Fatal("no change signal")
	}
	awaitToplevels(t, l, 1)

	require.NoError(t, l.Close())
	announce(srv, list, handleTwo, "b", "B", "2")
	require.NoError(t, c.Roundtrip())

	require.Zero(t, l.Pending())
	require.NoError(t, l.Dispatch())
	require.Empty(t, l.Toplevels())
}

// TestListerReportsDeadConnection: a request that cannot be sent is reported,
// by Dispatch and by the capture that runs it.
func TestListerReportsDeadConnection(t *testing.T) {
	for _, via := range []string{"Dispatch", "Capture", "Close"} {
		t.Run(via, func(t *testing.T) {
			e := newCapEnv(t, 2, 2, fmtARGB)
			e.cs.srv.write(frame(handleOne, opHClosed, nil))
			eventually(t, func() bool { return e.l.Pending() > 0 }, "closed event")
			require.NoError(t, e.c.Close())

			var f capture.Frame
			switch via {
			case "Dispatch":
				require.Error(t, e.l.Dispatch())
			case "Capture":
				require.ErrorContains(t, e.cp.Capture(capCtx(t), e.tl, &f), "capture: apply toplevel events: ")
			case "Close":
				require.Error(t, e.l.Close())
			}
		})
	}
}

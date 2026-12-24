package wayland_test

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/capture"
)

// These tests live here, not in capture/, because wireServer belongs to this
// external test package and a _test file cannot be imported.

const (
	listIface   = "ext_foreign_toplevel_list_v1"
	handleBase  = 0xff000000 // server-allocated ids
	opHClosed   = 0
	opHDone     = 1
	opHTitle    = 2
	opHAppID    = 3
	opHIdent    = 4
	opListTop   = 0
	handleOne   = handleBase
	handleTwo   = handleBase + 1
	listGlobal  = 9
	listVersion = 1
)

func connectLister(t *testing.T) (*wayland.Conn, *wireServer, *capture.Lister, boundObject) {
	t.Helper()
	c, srv := connectWire(t, []wireGlobal{{listGlobal, listIface, listVersion}}, nil)
	l, err := capture.NewLister(c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	return c, srv, l, srv.waitBound(listGlobal)
}

// announce sends a complete toplevel: toplevel, title, app_id, identifier, done.
func announce(srv *wireServer, list boundObject, id uint32, appID, title, ident string) {
	srv.write(frame(list.id, opListTop, appendU32(nil, id)))
	srv.write(frame(id, opHTitle, appendStr(nil, title)))
	srv.write(frame(id, opHAppID, appendStr(nil, appID)))
	srv.write(frame(id, opHIdent, appendStr(nil, ident)))
	srv.write(frame(id, opHDone, nil))
}

func awaitToplevels(t *testing.T, l *capture.Lister, n int) []capture.Toplevel {
	t.Helper()
	eventually(t, func() bool {
		require.NoError(t, l.Dispatch())
		return len(l.Toplevels()) == n
	}, "toplevel count")
	return l.Toplevels()
}

func TestListerTwoToplevels(t *testing.T) {
	_, srv, l, list := connectLister(t)
	announce(srv, list, handleOne, "firefox", "Docs", "id-1")
	announce(srv, list, handleTwo, "kitty", "shell", "id-2")

	got := awaitToplevels(t, l, 2)
	require.Equal(t, "firefox", got[0].AppID)
	require.Equal(t, "Docs", got[0].Title)
	require.Equal(t, "id-1", got[0].Identifier)
	require.Equal(t, "kitty", got[1].AppID)
	require.Equal(t, "shell", got[1].Title)
	require.Equal(t, "id-2", got[1].Identifier)
	require.NotEqual(t, got[0].ID, got[1].ID)
}

func TestListerClosedRemoves(t *testing.T) {
	_, srv, l, list := connectLister(t)
	announce(srv, list, handleOne, "a", "A", "1")
	announce(srv, list, handleTwo, "b", "B", "2")
	awaitToplevels(t, l, 2)

	srv.write(frame(handleOne, opHClosed, nil))
	got := awaitToplevels(t, l, 1)
	require.Equal(t, "b", got[0].AppID)
}

func TestListerHidesUntilDone(t *testing.T) {
	_, srv, l, list := connectLister(t)
	srv.write(frame(list.id, opListTop, appendU32(nil, handleOne)))
	srv.write(frame(handleOne, opHTitle, appendStr(nil, "half")))
	announce(srv, list, handleTwo, "b", "B", "2")
	got := awaitToplevels(t, l, 1)
	require.Equal(t, "b", got[0].AppID)
}

func TestListerMissingGlobal(t *testing.T) {
	c, _ := connectWire(t, nil, nil)
	l, err := capture.NewLister(c)
	require.Nil(t, l)
	require.ErrorIs(t, err, capture.ErrUnsupported)
	var ce *wayland.CapabilityError
	require.True(t, errors.As(err, &ce))
	require.Equal(t, listIface, ce.Name)
	require.ErrorIs(t, err, wayland.ErrGlobalNotFound)
}

// TestAllocListerDispatch measures the steady state: done events for a known
// toplevel over the real socket, reader decode and parking, and Dispatch
// republishing the snapshot. Title strings are allocated by the generated
// decoder, so they are not part of the steady state.
func TestAllocListerDispatch(t *testing.T) {
	skipUnderRace(t)
	_, srv, l, list := connectLister(t)
	announce(srv, list, handleOne, "a", "A", "1")
	announce(srv, list, handleTwo, "b", "B", "2")
	awaitToplevels(t, l, 2)

	const events = 100
	var batch []byte
	for i := range events {
		batch = append(batch, frame(handleOne+uint32(i%2), opHDone, nil)...)
	}
	step := func() {
		if _, err := srv.conn.Write(batch); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for l.Pending() < events {
			if time.Now().After(deadline) {
				t.Fatalf("only %d of %d events parked", l.Pending(), events)
			}
			runtime.Gosched()
		}
		if err := l.Dispatch(); err != nil {
			t.Fatal(err)
		}
	}
	step()
	step()
	require.Zero(t, testing.AllocsPerRun(50, step))
	require.Len(t, l.Toplevels(), 2)
}

// The protocol applies a handle's properties atomically at its done event:
// another toplevel closing must not publish half of an update.
func TestListerKeepsUpdateUntilItsDone(t *testing.T) {
	_, srv, l, list := connectLister(t)
	announce(srv, list, handleOne, "editor", "old", "1")
	announce(srv, list, handleTwo, "other", "B", "2")
	awaitToplevels(t, l, 2)

	srv.write(frame(handleOne, opHTitle, appendStr(nil, "new"))) // no done yet
	srv.write(frame(handleTwo, opHClosed, nil))
	got := awaitToplevels(t, l, 1)
	require.Equal(t, "old", got[0].Title)

	srv.write(frame(handleOne, opHDone, nil))
	eventually(t, func() bool {
		require.NoError(t, l.Dispatch())
		return l.Toplevels()[0].Title == "new"
	}, "the update is published at done")
}

// listPeer is the compositor side of toplevel lists: it records their stop and
// destroy requests and the destroyed handles, and acknowledges a destroyed list
// as a compositor does. With finish set it answers stop with finished.
type listPeer struct {
	srv    *wireServer
	finish bool

	mu       sync.Mutex
	requests map[uint32][]string // list id -> "stop", "destroy", in order
	handles  map[uint32]int      // handle id -> destroy requests
}

const (
	opListStop     = 0
	opListDestroy  = 1
	opListFinished = 1
	opHDestroy     = 0
)

func newListPeer(srv *wireServer, finish bool) *listPeer {
	p := &listPeer{srv: srv, finish: finish, requests: map[uint32][]string{}, handles: map[uint32]int{}}
	srv.mu.Lock()
	srv.hook = func(obj uint32, op uint16, body []byte) {
		if len(body) != 0 {
			return
		}
		if obj >= handleBase {
			p.mu.Lock()
			defer p.mu.Unlock()
			if op == opHDestroy {
				p.handles[obj]++
			}
			return
		}
		srv.mu.Lock()
		list := srv.bound[listGlobal].id
		srv.mu.Unlock()
		if obj != list {
			return
		}
		p.mu.Lock()
		p.requests[obj] = append(p.requests[obj], map[uint16]string{opListStop: "stop", opListDestroy: "destroy"}[op])
		p.mu.Unlock()
		switch {
		case op == opListStop && p.finish:
			p.finished(obj)
		case op == opListDestroy:
			srv.write(frame(1, 1, appendU32(nil, obj))) // delete_id
		}
	}
	srv.mu.Unlock()
	return p
}

func (p *listPeer) finished(list uint32) { p.srv.write(frame(list, opListFinished, nil)) }

func (p *listPeer) of(list uint32) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests[list])
}

// take is of, forgetting what it returns: a list id is reused.
func (p *listPeer) take(list uint32) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	got := p.requests[list]
	delete(p.requests, list)
	return got
}

func (p *listPeer) destroys(handle uint32) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.handles[handle]
}

// settleClosed returns once the server's answers to everything sent were handled,
// and whatever handling them sent was answered too.
func settleClosed(t *testing.T, c *wayland.Conn) {
	t.Helper()
	require.NoError(t, c.Roundtrip())
	require.NoError(t, c.Dispatch(nil)) // cleanup runs on the owner
	require.NoError(t, c.Roundtrip())
}

// requireQuiet checks that nothing reaches the user of a closed lister.
func requireQuiet(t *testing.T, l *capture.Lister) {
	t.Helper()
	require.Zero(t, l.Pending())
	require.NoError(t, l.Dispatch())
	require.Empty(t, l.Toplevels())
	require.Empty(t, l.Changed())
}

// A long-lived client opens and closes many listers: none leaves an object. A
// client gets an id back only once its object is destroyed on both sides, so
// ids stay low.
func TestListerCyclesLeaveNoObject(t *testing.T) {
	const cycles = 50
	c, srv := connectWire(t, []wireGlobal{{listGlobal, listIface, listVersion}}, nil)
	peer := newListPeer(srv, true)
	var highest uint32
	for i := range uint32(cycles) {
		l, err := capture.NewLister(c)
		require.NoError(t, err)
		require.NoError(t, c.Roundtrip())
		srv.mu.Lock()
		list := srv.bound[listGlobal]
		srv.mu.Unlock()
		highest = max(highest, list.id)
		announce(srv, list, handleBase+i, "app", "title", "ident")
		if i%2 == 0 { // applied, or still parked when Close runs
			awaitToplevels(t, l, 1)
		}

		require.NoError(t, l.Close())
		settleClosed(t, c)

		require.Equal(t, []string{"stop", "destroy"}, peer.take(list.id), "cycle %d", i)
		require.Equal(t, 1, peer.destroys(handleBase+i), "cycle %d", i)
	}
	require.Less(t, highest, uint32(cycles/2), "ids are reused")
}

// A toplevel announced while Close is on its way, before the compositor's
// finished, must not end the connection: its handle is destroyed.
func TestListerDestroysHandlesThatArriveAfterClose(t *testing.T) {
	c, srv, l, list := connectLister(t)
	peer := newListPeer(srv, false)
	require.NoError(t, l.Close())
	announce(srv, list, handleOne, "late", "Late", "1") // sent before the server saw stop

	settleClosed(t, c)

	require.Equal(t, 1, peer.destroys(handleOne))
	require.Equal(t, []string{"stop"}, peer.of(list.id), "the list waits for finished")
	requireQuiet(t, l)

	announce(srv, list, handleTwo, "later", "Later", "2")
	peer.finished(list.id)
	settleClosed(t, c)

	require.Equal(t, 1, peer.destroys(handleTwo))
	require.Equal(t, []string{"stop", "destroy"}, peer.of(list.id))
	requireQuiet(t, l)
}

// An idle client dispatches only when Wake fires: the cleanup must fire it, or
// the list would stay until some unrelated event.
func TestListerCleanupWakesTheOwner(t *testing.T) {
	c, srv, l, list := connectLister(t)
	peer := newListPeer(srv, false)
	settleClosed(t, c)
	select { // a signal left by the setup
	case <-c.Wake():
	default:
	}

	require.NoError(t, l.Close())
	peer.finished(list.id) // after Close: during it, Close itself destroys the list
	select {
	case <-c.Wake():
	case <-time.After(10 * time.Second):
		t.Fatal("finished did not wake the owner")
	}
	require.NoError(t, c.Dispatch(nil))
	require.NoError(t, c.Roundtrip())

	require.Equal(t, []string{"stop", "destroy"}, peer.of(list.id))
}

// The compositor may finish a list by itself, before Close.
func TestListerFinishedBeforeClose(t *testing.T) {
	c, srv, l, list := connectLister(t)
	peer := newListPeer(srv, false)
	peer.finished(list.id)
	settleClosed(t, c)
	require.Empty(t, peer.of(list.id), "an open lister keeps its list")

	require.NoError(t, l.Close())
	require.NoError(t, l.Close())
	settleClosed(t, c)

	require.Equal(t, []string{"stop", "destroy"}, peer.of(list.id))
	requireQuiet(t, l)
}

func TestListerCloseTwice(t *testing.T) {
	for _, finished := range []bool{false, true} {
		t.Run(fmt.Sprintf("finished between: %t", finished), func(t *testing.T) {
			c, srv, l, list := connectLister(t)
			peer := newListPeer(srv, false)
			require.NoError(t, l.Close())
			if finished {
				peer.finished(list.id)
				settleClosed(t, c)
			}
			require.NoError(t, l.Close())
			if !finished {
				peer.finished(list.id)
			}
			settleClosed(t, c)

			require.Equal(t, []string{"stop", "destroy"}, peer.of(list.id))
		})
	}
}

// The connection ends before finished arrives: it takes the objects with it.
func TestListerConnectionLostBeforeFinished(t *testing.T) {
	for _, who := range []string{"compositor", "client"} {
		t.Run(who, func(t *testing.T) {
			before := openFDs(t)
			c, srv, l, list := connectLister(t)
			peer := newListPeer(srv, false)
			require.NoError(t, l.Close())
			require.NoError(t, c.Roundtrip())

			if who == "compositor" {
				srv.closeConn()
				eventually(t, func() bool { return c.Dispatch(nil) != nil }, "the lost connection")
			}
			require.NoError(t, c.Close())

			require.NoError(t, l.Close())
			requireQuiet(t, l)
			require.Equal(t, []string{"stop"}, peer.of(list.id))
			_ = srv.conn.Close()
			eventually(t, func() bool { return openFDs(t) <= before }, "descriptors")
		})
	}
}

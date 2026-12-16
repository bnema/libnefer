package unixsock

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
)

// net.Pipe peer for synctest bubbles, where controltest.Server (real unix
// socket) cannot run; it stands in for the wire, not for a port interface.
//
// peer is the server end of a net.Pipe inside a synctest bubble. It reads
// request lines and hands them to the test; the test decides when and what to
// answer. Everything is driven by channel handoffs, never by sleeping.
type peer struct {
	conn net.Conn
	reqs chan control.Request
}

func newPipePeer(t *testing.T) (*transport, *peer) {
	t.Helper()
	c, s := net.Pipe()
	p := &peer{conn: s, reqs: make(chan control.Request, 16)}
	go func() {
		defer close(p.reqs)
		sc := bufio.NewScanner(s)
		for sc.Scan() {
			var req control.Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			p.reqs <- req
		}
	}()
	tr := newTransport(c)
	t.Cleanup(func() { _ = tr.Close(); _ = s.Close() })
	return tr, p
}

func (p *peer) reply(t *testing.T, id int64) {
	t.Helper()
	_, err := p.conn.Write(okReply(id))
	require.NoError(t, err)
}

func TestCancelAfterRequestReceivedUnblocksAndCloses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
			errc <- err
		}()
		req := <-p.reqs // the request is written; the client now waits for a reply
		assert.Equal(t, int64(1), req.ID)
		cancel()
		assert.ErrorIs(t, <-errc, context.Canceled)

		_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
		assert.ErrorIs(t, err, control.ErrClosed)
		_, open := <-p.reqs
		assert.False(t, open, "connection was closed, nothing else sent")
	})
}

func TestContextDeadlineBoundsRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 50*time.Millisecond, time.Since(start))
		<-p.reqs
	})
}

func TestServerSilenceUsesDefaultAndRequestTimeoutDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, _ := newPipePeer(t)
		start := time.Now()
		_, err := tr.RoundTrip(context.Background(), control.Request{Op: "do", Timeout: "3s"})
		require.Error(t, err)
		assert.NotErrorIs(t, err, context.Canceled)
		assert.Equal(t, 3*time.Second+deadlineSlack, time.Since(start))
	})
	synctest.Test(t, func(t *testing.T) {
		tr, _ := newPipePeer(t)
		start := time.Now()
		_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
		require.Error(t, err)
		assert.Equal(t, defaultDeadline, time.Since(start))
	})
}

func TestReplyAlreadyReceivedWinsOverCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		for i := 0; i < 20; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			type result struct {
				rep control.Reply
				err error
			}
			resc := make(chan result, 1)
			go func() {
				rep, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
				resc <- result{rep, err}
			}()
			req := <-p.reqs
			p.reply(t, req.ID) // returns once the client has read the whole line
			cancel()           // the cancel arrives with the reply already in hand
			res := <-resc
			require.NoError(t, res.err, "round %d", i)
			assert.True(t, res.rep.OK)
		}
	})
}

// If the cancel callback were still running when RoundTrip released its turn,
// it could shorten the next request's deadline. Back-to-back requests after a
// cancel that lost the race must therefore all succeed.
func TestCancelCallbackFinishesBeforeNextRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		for i := 0; i < 50; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			errc := make(chan error, 1)
			go func() {
				_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
				errc <- err
			}()
			req := <-p.reqs
			p.reply(t, req.ID)
			cancel()
			require.NoError(t, <-errc)

			_, err := roundTripWith(tr, p, t) // fresh context, must not see an expired deadline
			require.NoError(t, err, "round %d", i)
		}
	})
}

func roundTripWith(tr *transport, p *peer, t *testing.T) (control.Reply, error) {
	t.Helper()
	type result struct {
		rep control.Reply
		err error
	}
	resc := make(chan result, 1)
	go func() {
		rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
		resc <- result{rep, err}
	}()
	req := <-p.reqs
	p.reply(t, req.ID)
	r := <-resc
	return r.rep, r.err
}

func TestQueuedCallWithEndedContextTouchesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		first := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			first <- err
		}()
		req := <-p.reqs // the first call holds the turn and waits for its reply

		ctx, cancel := context.WithCancel(context.Background())
		second := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
			second <- err
		}()
		synctest.Wait() // the second call is queued behind the first
		cancel()
		assert.ErrorIs(t, <-second, context.Canceled)

		// The first call is unaffected and the transport still works.
		p.reply(t, req.ID)
		require.NoError(t, <-first)
		_, err := roundTripWith(tr, p, t)
		require.NoError(t, err)
	})
}

func TestCloseInterruptsInFlightWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		errc := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			errc <- err
		}()
		<-p.reqs
		require.NoError(t, tr.Close()) // takes no lock: returns while the call is in flight
		assert.ErrorIs(t, <-errc, control.ErrClosed)
		assert.NoError(t, tr.Close(), "idempotent")
		_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
		assert.ErrorIs(t, err, control.ErrClosed)
	})
}

func TestCloseWakesQueuedCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		go func() { _, _ = tr.RoundTrip(context.Background(), control.Request{Op: "hello"}) }()
		<-p.reqs
		queued := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			queued <- err
		}()
		synctest.Wait()
		require.NoError(t, tr.Close())
		assert.ErrorIs(t, <-queued, control.ErrClosed)
	})
}

func TestConcurrentCloseAndRoundTripsAreRaceFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, p := newPipePeer(t)
		go func() {
			for req := range p.reqs {
				if _, err := p.conn.Write(okReply(req.ID)); err != nil {
					return
				}
			}
		}()
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 5; j++ {
					_, _ = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
				}
			}()
		}
		wg.Add(2)
		go func() { defer wg.Done(); _ = tr.Close() }()
		go func() { defer wg.Done(); _ = tr.Close() }()
		wg.Wait()
		_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
		assert.ErrorIs(t, err, control.ErrClosed)
	})
}

func TestEnvelopeIsPresenceAware(t *testing.T) {
	bad := map[string]string{
		"ok absent":            `{"id":1}`,
		"ok null":              `{"id":1,"ok":null}`,
		"ok string":            `{"id":1,"ok":"true"}`,
		"ok number":            `{"id":1,"ok":1}`,
		"failure no error":     `{"id":1,"ok":false}`,
		"failure empty error":  `{"id":1,"ok":false,"error":""}`,
		"failure null error":   `{"id":1,"ok":false,"error":null}`,
		"ok with error":        `{"id":1,"ok":true,"error":"busy"}`,
		"null id ok":           `{"id":null,"ok":true}`,
		"null id other error":  `{"id":null,"ok":false,"error":"busy"}`,
		"absent id ok":         `{"ok":true}`,
		"explicit zero":        `{"id":0,"ok":false,"error":"bad-request"}`,
		"wrong id":             `{"id":9,"ok":true}`,
		"null id ok no error":  `{"id":null,"ok":false}`,
		"null id ok and error": `{"id":null,"ok":true,"error":"bad-request"}`,
	}
	for name, line := range bad {
		t.Run(name, func(t *testing.T) {
			tr := pipeTransport(t, func(int, control.Request) []byte { return []byte(line + "\n") })
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			assert.ErrorIs(t, err, control.ErrProtocol)
			_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			assert.ErrorIs(t, err, control.ErrClosed)
		})
	}
	good := map[string]string{
		"success":            `{"id":1,"ok":true}`,
		"failure":            `{"id":1,"ok":false,"error":"busy"}`,
		"null id bad-req":    `{"id":null,"ok":false,"error":"bad-request"}`,
		"absent id bad-req":  `{"ok":false,"error":"bad-request"}`,
		"success with extra": `{"id":1,"ok":true,"future":[1,2]}`,
	}
	for name, line := range good {
		t.Run(name, func(t *testing.T) {
			tr := pipeTransport(t, func(int, control.Request) []byte { return []byte(line + "\n") })
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			require.NoError(t, err)
		})
	}
}

func TestCancelBeforeWriteLeavesTransportUsable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := net.Pipe() // the peer does not read yet: Write blocks
		tr := newTransport(c)
		t.Cleanup(func() { _ = tr.Close(); _ = s.Close() })

		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
			errc <- err
		}()
		synctest.Wait() // blocked in Write
		cancel()
		err := <-errc
		assert.Equal(t, context.Canceled, err)
		assert.False(t, tr.isClosed())

		p := &peer{conn: s, reqs: make(chan control.Request, 16)}
		go func() {
			sc := bufio.NewScanner(s)
			for sc.Scan() {
				var req control.Request
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					return
				}
				p.reqs <- req
			}
		}()
		resc := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			resc <- err
		}()
		req := <-p.reqs
		p.reply(t, req.ID)
		require.NoError(t, <-resc)
	})
}

func TestCancelAfterPartialWriteClosesWithWrappedError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := net.Pipe()
		tr := newTransport(c)
		t.Cleanup(func() { _ = tr.Close(); _ = s.Close() })

		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() {
			_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
			errc <- err
		}()
		one := make([]byte, 1)
		_, err := s.Read(one) // one byte of the request is written
		require.NoError(t, err)
		cancel()
		err = <-errc
		assert.ErrorIs(t, err, context.Canceled)
		assert.NotEqual(t, ctx.Err(), err, "must be wrapped")
		assert.True(t, tr.isClosed())
	})
}

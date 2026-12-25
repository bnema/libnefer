// Moved from nefervox (bnema.dev/nefervox), relicensed MIT by its owner.

package anthropic

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"bnema.dev/libnefer/ai"
	aimocks "bnema.dev/libnefer/ai/internal/mocks/ai"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestTranscribe(t *testing.T) {
	for _, lang := range []string{"fr", ""} {
		t.Run("language="+lang, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pcm := bytes.Repeat([]byte{1, 2}, 4001)
				url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
					assert.Equal(t, "cli", r.Header.Get("x-app"))
					expected := url.Values{"encoding": {"linear16"}, "sample_rate": {"24000"}, "channels": {"1"}, "endpointing_ms": {"300"}, "utterance_end_ms": {"1000"}, "use_conversation_engine": {"true"}}
					if lang != "" {
						expected.Set("language", lang)
					}
					assert.Equal(t, expected, r.URL.Query())
					c, err := websocket.Accept(w, r, nil)
					if !assert.NoError(t, err) {
						return
					}
					defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
					ctx := r.Context()
					typ, b, err := c.Read(ctx)
					if !assert.NoError(t, err) {
						return
					}
					assert.Equal(t, websocket.MessageText, typ)
					assert.JSONEq(t, `{"type":"KeepAlive"}`, string(b))
					var received []byte
					for {
						typ, b, err = c.Read(ctx)
						if !assert.NoError(t, err) {
							return
						}
						if typ == websocket.MessageText {
							assert.JSONEq(t, `{"type":"CloseStream"}`, string(b))
							break
						}
						assert.Len(t, b, min(ai.BytesPerSecond/10, len(pcm)-len(received)))
						received = append(received, b...)
					}
					assert.Equal(t, pcm, received)
					for _, event := range []string{`{"type":"TranscriptText","data":"Bon"}`, `{"type":"TranscriptText","data":" Bonjour "}`, `{"type":"TranscriptEndpoint"}`, `{"type":"TranscriptInterim","data":"le"}`, `{"type":"TranscriptText","data":" monde. "}`} {
						if !assert.NoError(t, c.Write(ctx, websocket.MessageText, []byte(event))) {
							return
						}
					}
					_ = c.Close(websocket.StatusNormalClosure, "")
				}))
				// Odd-sized metadata chunk and padding before fmt/data: not a 44-byte header.
				wav := wav(pcm)
				wav = append(append(append([]byte{}, wav[:12]...), []byte{'J', 'U', 'N', 'K', 1, 0, 0, 0, 42, 0}...), wav[12:]...)
				binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
				text, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client, Quiet: time.Millisecond * 20}).Transcribe(context.Background(), ai.Audio{Data: wav}, lang)
				require.NoError(t, err)
				assert.Equal(t, "Bonjour monde.", text)
			})
		})
	}
}

func TestServerErrors(t *testing.T) {
	for _, kind := range []string{"TranscriptError", "error"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					c, err := websocket.Accept(w, r, nil)
					if !assert.NoError(t, err) {
						return
					}
					defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
					for {
						_, b, err := c.Read(r.Context())
						if err != nil {
							return
						}
						var msg struct{ Type string }
						_ = json.Unmarshal(b, &msg)
						if msg.Type == "CloseStream" {
							break
						}
					}
					_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"`+kind+`","description":"secret","message":"secret"}`))
					// Wait for the client to release the connection.
					_, _, _ = c.Read(r.Context())
				}))
				_, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client, Quiet: time.Millisecond * 20}).Transcribe(context.Background(), ai.Audio{Data: wav([]byte{0, 0})}, "")
				assert.ErrorContains(t, err, "transcription failed")
				assert.NotContains(t, err.Error(), "secret")
			})
		})
	}
}

func TestUpgradeRejected(t *testing.T) {
	for _, status := range []int{401, 403, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
				_, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client, Quiet: time.Millisecond * 20}).Transcribe(context.Background(), ai.Audio{Data: wav([]byte{0, 0})}, "")
				assert.ErrorContains(t, err, strconv.Itoa(status))
				if status != 500 {
					assert.ErrorIs(t, err, ai.ErrLoginExpired)
					assert.ErrorContains(t, err, "log in again")
				} else {
					var he *ai.HTTPError
					require.ErrorAs(t, err, &he)
					assert.Equal(t, 500, he.Status)
				}
			})
		})
	}
}

// A redirect could carry the token to another host.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Store(true) }))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer first.Close()

	for name, client := range map[string]*http.Client{"default": nil, "injected": {}} {
		t.Run(name, func(t *testing.T) {
			tr := &Transcriber{Credentials: credentials(t), URL: first.URL, Client: client}
			_, err := tr.Stream(t.Context(), bytes.NewReader(nil), "", nil)
			var he *ai.HTTPError
			require.ErrorAs(t, err, &he)
			assert.Equal(t, http.StatusTemporaryRedirect, he.Status)
			assert.False(t, leaked.Load(), "the redirect target must never be contacted")
			if client != nil {
				assert.Nil(t, client.CheckRedirect, "the caller's client must not change")
			}
		})
	}
}

func TestTransportErrorHoldsNoURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // refuses connections
	tr := &Transcriber{Credentials: credentials(t), URL: srv.URL + "/private-path"}
	_, err := tr.Stream(t.Context(), bytes.NewReader(nil), "", nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "private-path")
}

func TestBadWAV(t *testing.T) {
	for _, offset := range []int{20, 22, 24, 34, 40} {
		wav := wav([]byte{0, 0})
		wav[offset] = 99
		_, err := (&Transcriber{}).Transcribe(context.Background(), ai.Audio{Data: wav}, "")
		assert.ErrorContains(t, err, "PCM format 1, 16-bit, mono, 24000 Hz")
	}
	for _, b := range [][]byte{nil, []byte("raw PCM"), wav(nil), wav([]byte{1})} {
		_, err := wavPCM(b)
		assert.Error(t, err)
	}
}

func TestRejects16kHzWAV(t *testing.T) {
	wav := wav(make([]byte, 32000)) // One second of 16-bit mono PCM at 16 kHz.
	binary.LittleEndian.PutUint32(wav[24:], 16000)
	binary.LittleEndian.PutUint32(wav[28:], 32000)
	_, err := (&Transcriber{}).Transcribe(context.Background(), ai.Audio{Data: wav}, "")
	assert.ErrorContains(t, err, "PCM format 1, 16-bit, mono, 24000 Hz")
}

func TestContextCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
			close(ready)
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		}))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { <-ready; cancel() }()
		_, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client, Quiet: time.Millisecond * 20}).Transcribe(ctx, ai.Audio{Data: wav([]byte{0, 0})}, "")
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestReaderFailureInterruptsUpload(t *testing.T) {
	for _, event := range []string{`{"type":"TranscriptError"}`, `{malformed`} {
		t.Run(event, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					c, err := websocket.Accept(w, r, nil)
					if !assert.NoError(t, err) {
						return
					}
					defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
					_ = c.Write(r.Context(), websocket.MessageText, []byte(event))
					<-release // deliberately never read the upload
				}))
				defer close(release)
				done := make(chan error, 1)
				go func() {
					_, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client}).Transcribe(context.Background(), ai.Audio{Data: wav(make([]byte, 16<<20))}, "")
					done <- err
				}()
				synctest.Wait() // no time passes: the failure must end the upload by itself
				select {
				case err := <-done:
					assert.Error(t, err)
				default:
					t.Fatal("upload stuck after reader failure")
				}
			})
		})
	}
}

func TestNormalCloseWinsWriteFailure(t *testing.T) {
	for _, target := range []string{"CloseStream", "KeepAlive"} {
		t.Run(target, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newConn(t)
				scriptReads(c, `{"type":"TranscriptText","data":"complete"}`)
				// The target write ends the stream normally, then blocks until the
				// reader's completion cancels it. The second KeepAlive is the one
				// the ticker sends while waiting for the final transcript.
				closed := make(chan struct{})
				c.EXPECT().Read(mock.Anything).RunAndReturn(func(ctx context.Context) (websocket.MessageType, []byte, error) {
					select {
					case <-closed:
						return 0, nil, websocket.CloseError{Code: websocket.StatusNormalClosure}
					case <-ctx.Done():
						return 0, nil, ctx.Err()
					}
				})
				closeAndStall := func(ctx context.Context, _ websocket.MessageType, _ []byte) error {
					close(closed)
					<-ctx.Done()
					return ctx.Err()
				}
				msg := closeStreamMsg
				if target == "KeepAlive" {
					msg = keepAliveMsg
					c.EXPECT().Write(mock.Anything, websocket.MessageText, []byte(keepAliveMsg)).Return(nil).Once()
				}
				c.EXPECT().Write(mock.Anything, websocket.MessageText, []byte(msg)).RunAndReturn(closeAndStall).Once()
				c.EXPECT().Write(mock.Anything, mock.Anything, mock.Anything).Return(nil)
				text, err := (&Transcriber{}).run(context.Background(), c, bytes.NewReader(nil), nil, 0)
				require.NoError(t, err)
				assert.Equal(t, "complete", text)
			})
		})
	}
}

func TestStreamUpdates(t *testing.T) {
	for _, kinds := range [][]string{{"TranscriptInterim", "TranscriptInterim"}, {"TranscriptText", "TranscriptText"}, {"TranscriptInterim", "TranscriptText"}} {
		t.Run(strings.Join(kinds, "/"), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.False(t, r.URL.Query().Has("forward_interims"))
					c, err := websocket.Accept(w, r, nil)
					if !assert.NoError(t, err) {
						return
					}
					defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
					for {
						_, b, err := c.Read(r.Context())
						if err != nil {
							return
						}
						if strings.Contains(string(b), "CloseStream") {
							break
						}
					}
					for _, msg := range []string{
						`{"type":"` + kinds[0] + `","data":"one"}`,
						`{"type":"` + kinds[1] + `","data":"one"}`,
						`{"type":"TranscriptEndpoint"}`,
						`{"type":"` + kinds[0] + `","data":"two"}`,
						`{"type":"` + kinds[1] + `","data":"two three"}`,
					} {
						if !assert.NoError(t, c.Write(r.Context(), websocket.MessageText, []byte(msg))) {
							return
						}
					}
					_ = c.Close(websocket.StatusNormalClosure, "")
				}))
				var updates []string
				text, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client}).Stream(context.Background(), bytes.NewReader([]byte{0, 0}), "", func(s string) { updates = append(updates, s) })
				require.NoError(t, err)
				assert.Equal(t, []string{"one", "one two", "one two three"}, updates)
				assert.Equal(t, "one two three", text)
				for _, s := range updates[1:] {
					assert.True(t, strings.HasPrefix(s, updates[0]))
				}
			})
		})
	}
}

func TestLivePCM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }() // io.Pipe Close never fails
		defer func() { _ = writer.Close() }()
		received := make(chan []byte, 2)
		closed := make(chan time.Time, 1)
		url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
			for {
				typ, b, err := c.Read(r.Context())
				if err != nil {
					return
				}
				if typ == websocket.MessageBinary {
					received <- b
				}
				if strings.Contains(string(b), "CloseStream") {
					closed <- time.Now()
					_ = c.Close(websocket.StatusNormalClosure, "")
					return
				}
			}
		}))
		done := make(chan error, 1)
		go func() {
			_, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client}).Stream(context.Background(), reader, "", nil)
			done <- err
		}()
		for _, part := range [][]byte{{1, 2}, {3, 4, 5, 6}} {
			_, err := writer.Write(part)
			require.NoError(t, err)
			synctest.Wait()
			select {
			case got := <-received:
				assert.Equal(t, part, got)
			default:
				t.Fatal("audio not sent")
			}
			select {
			case <-closed:
				t.Fatal("CloseStream before EOF")
			default:
			}
		}
		eof := time.Now()
		require.NoError(t, writer.Close())
		synctest.Wait()
		select {
		case at := <-closed:
			assert.Equal(t, eof, at, "CloseStream must follow EOF without delay")
		default:
			t.Fatal("CloseStream delayed after EOF")
		}
		require.NoError(t, <-done)
	})
}

func TestStreamCancelBlockedPCM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }() // io.Pipe Close never fails
		defer func() { _ = writer.Close() }()
		ready := make(chan struct{})
		url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if !assert.NoError(t, err) {
				return
			}
			defer func() { _ = c.CloseNow() }() // best-effort teardown; the peer may have closed first
			close(ready)
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		}))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := (&Transcriber{Credentials: credentials(t), URL: url, Client: client}).Stream(ctx, reader, "", nil)
			done <- err
		}()
		// Once the bubble is idle, the PCM producer is blocked in reader.Read.
		synctest.Wait()
		select {
		case <-ready:
		default:
			t.Fatal("server not connected")
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		default:
			t.Fatal("cancel blocked on PCM")
		}
	})
}

// A rejected login maps to ErrLoginExpired and the error text never holds the
// token, even when the server echoes the Authorization header back.
func TestUnauthorizedHoldsNoToken(t *testing.T) {
	const token = "SECRET-TOKEN-123"
	for _, status := range []int{401, 403} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				url, client := pipeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "echo "+r.Header.Get("Authorization"), status)
				}))
				creds := aimocks.NewMockCredentialSource(t)
				creds.EXPECT().Credential(mock.Anything).Return(ai.Credential{AccessToken: token}, nil).Once()
				_, err := (&Transcriber{Credentials: creds, URL: url, Client: client, Quiet: time.Millisecond * 20}).Transcribe(context.Background(), ai.Audio{Data: wav([]byte{0, 0})}, "")
				require.ErrorIs(t, err, ai.ErrLoginExpired)
				assert.NotContains(t, err.Error(), token)
				assert.ErrorContains(t, err, strconv.Itoa(status))
			})
		})
	}
}

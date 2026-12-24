package quic

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	quicgo "github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"
)

const peerText = "\x1b[31mpeer text"

// The peer refuses with a text of its choice.
// real I/O: opens real QUIC UDP sockets.
func TestDialErrorHasNoPeerText(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	ln, err := quicgo.ListenAddr("127.0.0.1:0", serverTLSConfig(cert, testConfig.Protocol), baseQUICConfig(testConfig))
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	go func() {
		if conn, err := ln.Accept(ctx); err == nil {
			_ = conn.CloseWithError(42, peerText)
		}
	}()
	// This server admits no stream, so the dial waits until it is refused.
	_, err = newDialer(ln.Addr().String(), testConfig, fingerprint, testDeadline).dial(ctx)
	var dialErr *DialError
	require.ErrorAs(t, err, &dialErr)
	var appErr *quicgo.ApplicationError
	require.ErrorAs(t, dialErr.Attempts[0].Err, &appErr)
	require.EqualValues(t, 42, appErr.ErrorCode)
	require.True(t, appErr.Remote)
	require.Empty(t, appErr.ErrorMessage)
	require.NotContains(t, err.Error(), "peer text")
}

// real I/O: opens real QUIC UDP sockets.
func TestRecvReportsTruncatedMessage(t *testing.T) {
	const message = "\x00\x00\x00\x01x"
	for name, test := range map[string]struct {
		rest string
		want error
	}{
		"between messages": {"", io.EOF},
		"inside length":    {"\x00\x00", io.ErrUnexpectedEOF},
		"after length":     {"\x00\x00\x00\x05", io.ErrUnexpectedEOF},
		"inside body":      {"\x00\x00\x00\x05hel", io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			server, client := dialTestPair(t, 1)
			_, err := client.stream.Write([]byte(message + test.rest))
			require.NoError(t, err)
			require.NoError(t, client.stream.Close())
			got, err := server.Recv()
			require.NoError(t, err)
			require.Equal(t, "x", string(got))
			_, err = server.Recv()
			require.Equal(t, test.want, err)
		})
	}
}

// The peer ends the connection itself, not only the stream. The read of the
// start and the close happen in order, inside one receive.
// real I/O: opens real QUIC UDP sockets.
func TestRecvReportsMessageCutByClose(t *testing.T) {
	server, client := dialTestPair(t, 1)
	_, err := client.stream.Write([]byte{0, 0})
	require.NoError(t, err)
	_, err = server.recv(func() ([]byte, error) {
		// The dial probe, then the start of a length.
		if _, err := io.ReadFull(&server.reader, make([]byte, 4+2)); err != nil {
			return nil, err
		}
		if err := client.conn.CloseWithError(codeReset, peerText); err != nil {
			return nil, err
		}
		return server.framer.Recv()
	})
	require.Equal(t, io.ErrUnexpectedEOF, err)
}

// real I/O: opens real QUIC UDP sockets.
func TestLostConnection(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	config := testConfig
	config.MaxIdleTimeout = time.Second
	listener, err := listen("", cert, config, 0)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	addr, err := net.ResolveUDPAddr("udp", listener.addr())
	require.NoError(t, err)
	socket, err := listenUDPFor(addr)
	require.NoError(t, err)
	d := newDialer(addr.String(), config, fingerprint, testDeadline)
	raw, err := d.connect(ctx, socket, addr, 0)
	require.NoError(t, err)
	stream, err := openStream(ctx, raw)
	require.NoError(t, err)
	client := newConn(raw, stream, socket)
	defer func() { _ = client.Close() }()
	server, err := acceptAny(listener)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()

	require.NoError(t, socket.Close()) // the network of the client fails
	for _, end := range []*Conn{client, server} {
		_, err := end.Recv()
		require.ErrorIs(t, err, ErrLost)
		require.NotErrorIs(t, err, io.EOF)
		require.ErrorIs(t, end.Send([]byte("x")), ErrLost)
	}
	_, err = server.Recv()
	var idle *quicgo.IdleTimeoutError
	require.ErrorAs(t, err, &idle, "the cause stays matchable")
}

func TestMapErrorDropsPeerText(t *testing.T) {
	remote := &quicgo.TransportError{Remote: true, ErrorCode: quicgo.ProtocolViolation, ErrorMessage: peerText}
	err := mapError(fmt.Errorf("read: %w", remote))
	require.ErrorIs(t, err, ErrLost)
	var got *quicgo.TransportError
	require.ErrorAs(t, err, &got)
	require.Equal(t, quicgo.ProtocolViolation, got.ErrorCode)
	require.Empty(t, got.ErrorMessage)
	require.NotContains(t, err.Error(), "peer text")
	require.Equal(t, peerText, remote.ErrorMessage, "quic-go owns the original")

	require.Equal(t, io.EOF, mapError(&quicgo.ApplicationError{Remote: true, ErrorMessage: peerText}))

	local := &quicgo.TransportError{ErrorCode: quicgo.InternalError, ErrorMessage: "local cause"}
	require.ErrorContains(t, mapError(local), "local cause")

	for _, err := range []error{withoutPeerText(remote), withoutPeerText(&quicgo.ApplicationError{Remote: true, ErrorCode: 42, ErrorMessage: peerText})} {
		require.NotContains(t, (&DialError{Attempts: []DialAttempt{{Err: err}}}).Error(), "peer text")
	}
}

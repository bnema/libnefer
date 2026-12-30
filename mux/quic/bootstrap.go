package quic

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	tokenSize = 32
	nonceSize = 16
	// credentialLifetime is how long a client can use a Readiness.
	credentialLifetime = 15 * time.Second
	// authBudget bounds the opening of the stream and the authentication
	// together.
	authBudget = 3 * time.Second
	// maxClockSkew is the difference between the clocks of the two machines
	// that ParseReadiness tolerates.
	maxClockSkew = 5 * time.Minute

	readinessVersion = 1
	maxReadinessSize = 4 << 10
	// maxAuthRecordSize bounds what the server reads from a client that is not
	// authenticated yet.
	maxAuthRecordSize = 512
)

var (
	// ErrMalformed reports a Readiness that cannot be read or used.
	ErrMalformed = errors.New("quic: malformed readiness")
	// ErrExpired reports credentials used after their life.
	ErrExpired = errors.New("quic: credentials expired")

	errNilServer = errors.New("quic: nil server")
	errClosed    = fmt.Errorf("quic: server closed: %w", net.ErrClosed)
	errConsumed  = errors.New("quic: credentials already used")
	errAuth      = errors.New("quic: authentication failed")
)

// Readiness tells one client how to reach and authenticate to a Server. It
// contains a secret: send it only over a channel that is already secure, such
// as an SSH session. fmt and log/slog print a Readiness without the credentials,
// but its JSON holds them. fmt cannot hide them in an unexported field of another
// struct, so do not print such a struct.
type Readiness struct {
	// Version is the version of this record, not of the application protocol.
	Version int `json:"version"`
	// Port is the UDP port of the server.
	Port int `json:"port"`
	// Token and Nonce are the one-time credentials, in base64.
	Token string `json:"token"`
	Nonce string `json:"nonce"`
	// Fingerprint is the SHA-256 of the server certificate, in hexadecimal.
	Fingerprint string `json:"fingerprint"`
	// ExpiresAt is the end of the credentials' life, in Unix seconds.
	ExpiresAt int64 `json:"expires_at"`
	// SSHAddress is optional: the IP address of the server that the SSH session
	// reached. Dial tries it first.
	SSHAddress string `json:"ssh_address,omitempty"`
}

// String describes the readiness without its credentials.
func (r Readiness) String() string {
	return fmt.Sprintf("quic.Readiness{Port: %d, SSHAddress: %q, ExpiresAt: %d, credentials hidden}", r.Port, r.SSHAddress, r.ExpiresAt)
}

// GoString is String, so that %#v hides the credentials too.
func (r Readiness) GoString() string { return r.String() }

// LogValue is String, so that log/slog hides the credentials too.
func (r Readiness) LogValue() slog.Value { return slog.StringValue(r.String()) }

// NormalizeSSHAddress returns the canonical form of an IP address for
// Readiness.SSHAddress, or "" when another machine cannot dial it: not an IP
// address, or a zoned, loopback, unspecified, multicast, link-local or broadcast
// one. Private addresses are accepted.
func NormalizeSSHAddress(raw string) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return ""
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return ""
	}
	return ip.String()
}

// EncodeReadiness returns the readiness as one line of JSON, without the
// newline.
func EncodeReadiness(r Readiness) ([]byte, error) {
	line, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if len(line) > maxReadinessSize {
		return nil, ErrMalformed
	}
	return line, nil
}

// ParseReadiness decodes and checks a line made by EncodeReadiness. An unusable
// SSHAddress is cleared, not refused. The expiry is checked with a tolerance of
// five minutes, because the two clocks can differ: the server applies the exact
// limit. The error is ErrMalformed or ErrExpired, and never contains the
// credentials.
func ParseReadiness(line []byte) (Readiness, error) {
	line = bytes.TrimSpace(line)
	if len(line) > maxReadinessSize {
		return Readiness{}, ErrMalformed
	}
	var r Readiness
	if err := json.Unmarshal(line, &r); err != nil {
		return Readiness{}, ErrMalformed // the cause could quote the line
	}
	if r.Version != readinessVersion || r.Port <= 0 || r.Port > 65535 {
		return Readiness{}, ErrMalformed
	}
	record, _, err := r.decode()
	if err != nil {
		return Readiness{}, err
	}
	record.erase()
	now, expires := time.Now(), time.Unix(r.ExpiresAt, 0)
	if !expires.After(now.Add(-maxClockSkew)) || expires.After(now.Add(credentialLifetime+maxClockSkew)) {
		return Readiness{}, ErrExpired
	}
	r.SSHAddress = NormalizeSSHAddress(r.SSHAddress)
	return r, nil
}

// decode returns the credentials, which the caller must erase, and the
// certificate fingerprint.
func (r Readiness) decode() (authRecord, []byte, error) {
	token, tokenErr := base64.StdEncoding.DecodeString(r.Token)
	nonce, nonceErr := base64.StdEncoding.DecodeString(r.Nonce)
	pin, pinErr := hex.DecodeString(r.Fingerprint)
	record := authRecord{Token: token, Nonce: nonce}
	if tokenErr != nil || nonceErr != nil || pinErr != nil ||
		len(token) != tokenSize || len(nonce) != nonceSize || len(pin) != sha256.Size {
		record.erase()
		return authRecord{}, nil, ErrMalformed
	}
	return record, pin, nil
}

// ReadReadiness reads one line from r, at most 4 KiB, and parses it. It can
// consume bytes after the line. When ctx ends first, the read stays blocked in
// the background until r returns, so the caller should then close r.
func ReadReadiness(ctx context.Context, r io.Reader) (Readiness, error) {
	lines := make(chan []byte, 1) // nil: no valid line
	go func() { lines <- readLine(r) }()
	select {
	case <-ctx.Done():
		return Readiness{}, fmt.Errorf("%w: %w", ErrMalformed, ctx.Err())
	case line := <-lines:
		return ParseReadiness(line)
	}
}

func readLine(r io.Reader) []byte {
	var line []byte
	buf := make([]byte, 512)
	for len(line) <= maxReadinessSize {
		n, err := r.Read(buf)
		line = append(line, buf[:n]...)
		if end := bytes.IndexByte(line, '\n'); end >= 0 {
			return line[:end]
		}
		if err != nil {
			return nil
		}
	}
	return nil
}

// authRecord is the first message on the stream, from the client.
type authRecord struct {
	Token []byte `json:"token"`
	Nonce []byte `json:"nonce"`
}

func (a authRecord) erase() {
	clear(a.Token)
	clear(a.Nonce)
}

// Server waits for the one client that holds its Readiness.
type Server struct {
	listener *listener
	expires  time.Time
	// accepting holds one value while an Accept uses the listener.
	accepting chan struct{}
	// closing ends when Close calls stop.
	closing context.Context
	stop    context.CancelFunc

	mu       sync.Mutex
	consumed bool
	// Only the hashes of the credentials are kept.
	tokenHash, nonceHash []byte
}

// NewServer listens on a free UDP port of every network interface, in the range
// of c if it has one, so that the client can connect directly. It makes a new certificate and new credentials,
// valid once and for 15 seconds.
//
// The caller sends the Readiness to the client, after setting SSHAddress if it
// knows it. A zero HandshakeIdleTimeout means 3 s here.
func NewServer(c Config) (*Server, Readiness, error) { return newServerOf(c, 1) }

// newServerOf is NewServer for a client that may have streams streams open.
func newServerOf(c Config, streams int64) (*Server, Readiness, error) {
	if c.HandshakeIdleTimeout == 0 {
		c.HandshakeIdleTimeout = authBudget
	}
	if err := c.Validate(); err != nil {
		return nil, Readiness{}, err
	}
	cert, pin, err := generateCert(c.ServerName)
	if err != nil {
		return nil, Readiness{}, err
	}
	ln, err := listenPorts(cert, c, streams)
	if err != nil {
		return nil, Readiness{}, err
	}
	server, readiness, err := newServer(ln, pin, time.Now().Add(credentialLifetime))
	if err != nil {
		_ = ln.close()
		return nil, Readiness{}, err
	}
	return server, readiness, nil
}

// newServer makes the credentials for a listener whose certificate has the
// fingerprint pin.
func newServer(ln *listener, pin []byte, expires time.Time) (*Server, Readiness, error) {
	addr, ok := ln.ln.Addr().(*net.UDPAddr)
	if !ok {
		return nil, Readiness{}, errors.New("quic: listener has no UDP port")
	}
	record := authRecord{Token: make([]byte, tokenSize), Nonce: make([]byte, nonceSize)}
	defer record.erase()
	for _, secret := range [][]byte{record.Token, record.Nonce} {
		if _, err := rand.Read(secret); err != nil {
			return nil, Readiness{}, err
		}
	}
	closing, stop := context.WithCancel(context.Background())
	server := &Server{
		closing:   closing,
		stop:      stop,
		listener:  ln,
		expires:   expires,
		accepting: make(chan struct{}, 1),
		tokenHash: hash(record.Token),
		nonceHash: hash(record.Nonce),
	}
	return server, Readiness{
		Version:     readinessVersion,
		Port:        addr.Port,
		Token:       base64.StdEncoding.EncodeToString(record.Token),
		Nonce:       base64.StdEncoding.EncodeToString(record.Nonce),
		Fingerprint: hex.EncodeToString(pin),
		ExpiresAt:   expires.Unix(),
	}, nil
}

func hash(secret []byte) []byte {
	sum := sha256.Sum256(secret)
	return sum[:]
}

// Accept waits for the client and returns its connection. It then stops
// listening. It fails with ErrExpired when the credentials expire, or with the
// error of ctx. The credentials work once: a second Accept can only fail. After
// Close, or when Close interrupts it, the error matches net.ErrClosed.
//
// Up to four clients authenticate at the same time, each within 3 seconds. A
// fifth one takes the place of the oldest after at most half a second. The first
// valid client wins, and the others are disconnected.
//
// Anyone who can send packets to the port can connect, and only the client that
// holds the Readiness can authenticate. An attacker can still block it: one burst
// of some tens of silent connections fills the queue, and the client is then
// refused. A client whose Dial or first Recv fails can run the whole bootstrap
// again, with a new server.
func (s *Server) Accept(ctx context.Context) (*Conn, error) {
	if s == nil {
		return nil, errNilServer
	}
	waitCtx, cancel := context.WithDeadline(ctx, s.expires)
	defer cancel()
	defer context.AfterFunc(s.closing, cancel)()
	select {
	case s.accepting <- struct{}{}:
		defer func() { <-s.accepting }()
	case <-waitCtx.Done():
		return nil, s.acceptError(ctx, waitCtx.Err())
	}
	conn, err := s.listener.first(waitCtx, authBudget, s.authenticate)
	if err != nil {
		return nil, s.acceptError(ctx, err)
	}
	_ = s.listener.close()
	return conn, nil
}

// acceptError returns why no client was accepted.
func (s *Server) acceptError(ctx context.Context, err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closing.Err() != nil:
		return errClosed
	case ctx.Err() != nil:
		return ctx.Err()
	case s.consumed:
		return errConsumed
	case !time.Now().Before(s.expires):
		return ErrExpired
	}
	return err
}

// authenticate reads the auth record before ctx ends and consumes the
// credentials. The caller closes conn on failure.
func (s *Server) authenticate(ctx context.Context, conn *Conn) error {
	stop := context.AfterFunc(ctx, func() { conn.abort("not authenticated") })
	payload, err := conn.RecvBounded(maxAuthRecordSize)
	defer clear(payload)
	if !stop() {
		return fmt.Errorf("%w: %w", errAuth, ctx.Err())
	}
	if err != nil {
		return errAuth
	}
	var record authRecord
	err = json.Unmarshal(payload, &record)
	defer record.erase()
	if err != nil {
		return errAuth // the cause could quote the record
	}
	return s.consume(record)
}

// consume accepts the right credentials once, before they expire.
func (s *Server) consume(record authRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing.Err() != nil {
		return errClosed
	}
	if !time.Now().Before(s.expires) {
		return ErrExpired
	}
	if s.consumed {
		return errConsumed
	}
	tokenOK := subtle.ConstantTimeCompare(hash(record.Token), s.tokenHash)
	nonceOK := subtle.ConstantTimeCompare(hash(record.Nonce), s.nonceHash)
	if tokenOK&nonceOK != 1 {
		return errAuth
	}
	s.consumed = true
	return nil
}

// Close stops listening, ends a running Accept, disconnects the clients that
// Accept did not return and invalidates the credentials. The connection returned
// by Accept stays open.
func (s *Server) Close() error {
	s.stop()
	err := s.listener.close()
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.tokenHash)
	clear(s.nonceHash)
	s.tokenHash, s.nonceHash = nil, nil
	return err
}

// Dial connects to the server described by r and sends the credentials. It
// tries r.SSHAddress first, for at most 3 s, then addr, a host and port. c must
// have the server's Protocol. timeout bounds the connection, whatever the number
// of addresses; zero means 15 s.
//
// When no address answers with the right certificate, the error is a *DialError
// and the credentials were not sent. The server does not confirm them: if it
// refuses the client, Dial usually succeeds and the first Recv then returns
// ErrRefused.
func Dial(ctx context.Context, addr string, r Readiness, c Config, timeout time.Duration) (*Conn, error) {
	record, pin, err := r.decode()
	if err != nil {
		return nil, err
	}
	defer record.erase()
	conn, err := readinessDialer(addr, r, pin, c, timeout).dial(ctx)
	if err != nil {
		return nil, err
	}
	message, err := json.Marshal(record)
	defer clear(message)
	if err == nil {
		authCtx, cancel := context.WithTimeout(ctx, authBudget)
		defer cancel()
		err = sendAuthRecord(authCtx, conn.Send, conn.Close, message)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// readinessDialer prefers the SSH address of r. It checks the address again,
// because the caller may have built r itself.
func readinessDialer(addr string, r Readiness, pin []byte, c Config, timeout time.Duration) dialer {
	d := newDialer(addr, c, pin, timeout)
	ip, err := netip.ParseAddr(NormalizeSSHAddress(r.SSHAddress))
	if err == nil && r.Port > 0 && r.Port <= 65535 {
		d.preferred = netip.AddrPortFrom(ip, uint16(r.Port))
	}
	return d
}

// sendAuthRecord sends the record, and closes the connection if ctx ends first.
// It returns only once send has returned, so the caller can then erase the
// record.
func sendAuthRecord(ctx context.Context, send func([]byte) error, closeConn func() error, record []byte) error {
	stop := context.AfterFunc(ctx, func() { _ = closeConn() })
	err := send(record)
	if !stop() {
		return fmt.Errorf("%w: %w", errAuth, ctx.Err())
	}
	return err
}

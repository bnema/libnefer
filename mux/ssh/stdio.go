package ssh

import (
	"bytes"
	"io"
	"os"
	"sync"
)

// Stdio returns the remote half of a connection made by Dial: a Conn over the
// stdin and stdout of this process. Close leaves both open.
//
// One goroutine reads stdin for the life of the process, so a later Stdio
// receives the input that a closed one did not.
func Stdio() *Conn { return NewConn(os.Stdin, os.Stdout, nil) }

// stdinPump is the only reader of the process stdin, which cannot be
// interrupted: a Conn that closes stops waiting for the pump instead.
type stdinPump struct {
	chunks chan readResult
	mu     sync.Mutex
	buf    []byte // received and not yet read
	err    error
}

var stdinPumps struct {
	sync.Mutex
	file *os.File
	pump *stdinPump
}

// stdinPumpFor returns the pump of file, starting it on first use.
func stdinPumpFor(file *os.File) *stdinPump {
	stdinPumps.Lock()
	defer stdinPumps.Unlock()
	if stdinPumps.pump != nil && stdinPumps.file == file {
		return stdinPumps.pump
	}
	pump := &stdinPump{chunks: make(chan readResult, 1)}
	stdinPumps.file = file
	stdinPumps.pump = pump
	go pump.run(file)
	return pump
}

func (p *stdinPump) run(r io.Reader) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			p.chunks <- readResult{data: bytes.Clone(buf[:n])}
		}
		if err != nil {
			p.chunks <- readResult{err: err}
			close(p.chunks)
			return
		}
	}
}

func (p *stdinPump) read(done <-chan struct{}, dst []byte) (int, error) {
	select {
	case <-done:
		return 0, io.ErrClosedPipe
	default:
	}
	p.mu.Lock()
	if len(p.buf) != 0 {
		n := copy(dst, p.buf)
		p.buf = p.buf[n:]
		p.mu.Unlock()
		return n, nil
	}
	if p.err != nil {
		err := p.err
		p.mu.Unlock()
		return 0, err
	}
	p.mu.Unlock()

	select {
	case <-done:
		return 0, io.ErrClosedPipe
	case result, ok := <-p.chunks:
		if !ok {
			return 0, io.EOF
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if len(result.data) == 0 {
			p.err = result.err
			return 0, result.err
		}
		select {
		case <-done:
			// Closed while the chunk arrived: keep it for the next reader.
			p.buf = append(p.buf[:0], result.data...)
			return 0, io.ErrClosedPipe
		default:
		}
		n := copy(dst, result.data)
		p.buf = append(p.buf[:0], result.data[n:]...)
		return n, nil
	}
}

type stdinReader struct {
	pump *stdinPump
	done <-chan struct{}
}

func newStdinReader(file *os.File, done <-chan struct{}) io.Reader {
	return stdinReader{pump: stdinPumpFor(file), done: done}
}

func (r stdinReader) Read(dst []byte) (int, error) { return r.pump.read(r.done, dst) }

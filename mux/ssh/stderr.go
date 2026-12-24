package ssh

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	// defaultStderrLimit is the number of bytes a Stderr keeps by default.
	defaultStderrLimit = 4 << 10
	// diagnosticLimit bounds the text that String returns.
	diagnosticLimit = 512
)

// Stderr keeps the end of what a child process writes to standard error, which
// is where ssh says why it failed. It removes terminal escapes and control
// characters as they arrive; newlines and tabs stay. A newline ends an escape
// sequence, so that a cut one hides no more than its line. It is safe for
// concurrent use, so it can be read while the child still runs. The zero value
// keeps 4 KiB.
type Stderr struct {
	mu    sync.Mutex
	limit int
	// ring holds the last clean bytes. It is full once it has wrapped, and
	// next is then both its start and its end.
	ring []byte
	next int
	full bool

	// Where the input stands, across calls to Write.
	state escapeState
	part  [utf8.UTFMax]byte // start of a rune
	parts int
}

// escapeState is the position of the input in a terminal escape sequence.
type escapeState uint8

const (
	inText      escapeState = iota
	inEscape                // after ESC
	inCSI                   // ESC [ ... final byte in 0x40-0x7E
	inString                // ESC ] P X ^ or _ ... BEL or ST (ESC \)
	inStringEnd             // after an ESC inside a string
)

// NewStderr returns a Stderr that keeps at most limit bytes. A limit of zero or
// less means 4 KiB.
func NewStderr(limit int) *Stderr { return &Stderr{limit: limit} }

// Write keeps the last bytes up to the limit. It always reports the whole of p
// as written, so the child is never blocked.
func (s *Stderr) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ring == nil {
		limit := s.limit
		if limit <= 0 {
			limit = defaultStderrLimit
		}
		s.ring = make([]byte, limit)
	}
	for _, c := range p {
		s.accept(c)
	}
	return len(p), nil
}

// accept takes one byte of the input.
func (s *Stderr) accept(c byte) {
	if c == '\n' {
		s.state = inText
	}
	switch s.state {
	case inText:
		s.text(c)
	case inEscape:
		switch {
		case c == '[':
			s.state = inCSI
		case c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_':
			s.state = inString
		case c == 0x1b || (c >= 0x20 && c <= 0x2f): // the sequence goes on
		default: // its last byte
			s.state = inText
		}
	case inCSI:
		switch {
		case c == 0x1b:
			s.state = inEscape
		case c >= 0x40 && c <= 0x7e:
			s.state = inText
		}
	case inString, inStringEnd:
		switch {
		case c == 0x07 || (s.state == inStringEnd && c == '\\'):
			s.state = inText
		case c == 0x1b:
			s.state = inStringEnd
		default:
			s.state = inString
		}
	}
}

// text takes one byte outside of escape sequences and keeps each complete
// printable rune.
func (s *Stderr) text(c byte) {
	if s.parts > 0 && !utf8.RuneStart(c) {
		s.part[s.parts] = c
		s.parts++
	} else {
		s.parts = 0 // an unfinished rune is dropped
		if c == 0x1b {
			s.state = inEscape
			return
		}
		s.part[0] = c
		s.parts = 1
	}
	if !utf8.FullRune(s.part[:s.parts]) {
		return
	}
	r, size := utf8.DecodeRune(s.part[:s.parts])
	s.parts = 0
	if r == utf8.RuneError && size == 1 {
		return
	}
	if unicode.IsPrint(r) || r == '\t' || r == '\n' {
		for _, b := range s.part[:size] {
			s.ring[s.next] = b
			s.next++
			if s.next == len(s.ring) {
				s.next, s.full = 0, true
			}
		}
	}
}

// kept returns all the text in the ring, from a whole rune. The caller holds mu.
func (s *Stderr) kept() string {
	if !s.full {
		return string(s.ring[:s.next])
	}
	text := string(s.ring[s.next:]) + string(s.ring[:s.next])
	return fromRune(text)
}

// fromRune skips the end of a rune that was cut.
func fromRune(text string) string {
	for text != "" && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return text
}

// String returns the last 512 bytes of the kept text at most, without
// surrounding space. A shortened text starts on a line when it can.
func (s *Stderr) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := strings.TrimSpace(s.kept())
	if cut := len(text) - diagnosticLimit; cut > 0 {
		// From the byte before the cut, to see a cut already on a line start.
		if _, line, found := strings.Cut(text[cut-1:], "\n"); found {
			text = line
		} else {
			text = fromRune(text[cut:])
		}
	}
	return strings.TrimSpace(text)
}

// Failure is Classify of all the kept text, which can be more than String
// returns.
func (s *Stderr) Failure() Failure {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Classify(s.kept())
}

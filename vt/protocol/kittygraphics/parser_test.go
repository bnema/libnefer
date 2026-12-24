package kittygraphics

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// flatten joins adjacent text events, whose boundaries depend on how the
// stream was cut.
func flatten(events []Event) []Event {
	var out []Event
	for _, event := range events {
		if n := len(out); n != 0 && event.Kind == EventText && out[n-1].Kind == EventText {
			out[n-1].Text = append(out[n-1].Text, event.Text...)
			continue
		}
		out = append(out, event)
	}
	return out
}

const mixedStream = "a\x1b\x1b_b\x1b_Ga=t,i=1,m=1;AAAA\x1b\\c\x1b_Gm=0;AA==\x9c\x1b[31m\x1b_Ga=q,a=q;\x1b\\d\x1b_"

func TestParserGivesTheSameEventsForEveryCut(t *testing.T) {
	parse := func(parts ...string) []Event {
		p := NewParser()
		var events []Event
		for _, part := range parts {
			events = append(events, p.Feed([]byte(part))...)
		}
		return flatten(append(events, p.Finish()...))
	}
	want := parse(mixedStream)
	var kinds []EventKind
	var text strings.Builder
	for _, event := range want {
		kinds = append(kinds, event.Kind)
		text.Write(event.Text)
	}
	wantKinds := []EventKind{EventText, EventCommand, EventText, EventCommand, EventText, EventError, EventText}
	if !reflect.DeepEqual(kinds, wantKinds) || text.String() != "a\x1b\x1b_bc\x1b[31md\x1b_" {
		t.Fatalf("kinds = %v, text = %q", kinds, text.String())
	}
	for i := range len(mixedStream) + 1 {
		for j := i; j <= len(mixedStream); j++ {
			got := parse(mixedStream[:i], mixedStream[i:j], mixedStream[j:])
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("cut at %d and %d: %#v", i, j, got)
			}
		}
	}
}

// Only ESC \ ends a command: any other ESC stays in it.
func TestParserKeepsAnEscapeInsideACommand(t *testing.T) {
	events := NewParser().Feed([]byte("\x1b_Ga=t;A\x1bB\x1b\x1b\\"))
	if len(events) != 1 || string(events[0].Command.Payload) != "A\x1bB\x1b" {
		t.Fatalf("events = %#v", events)
	}
}

func TestParseCommandErrors(t *testing.T) {
	for _, tt := range []struct {
		body string
		want error
	}{
		{"a", ErrInvalidCommand},
		{"a=", ErrInvalidCommand},
		{"ab=1", ErrInvalidCommand},
		{"a=t,", ErrInvalidCommand},
		{",a=t", ErrInvalidCommand},
		{"a=tt", ErrUnknownAction},
		{"a=z", ErrUnknownAction},
		{"i=1,i=2", ErrDuplicateControl},
		{"N=1,N=2", ErrDuplicateControl},
		{"i=x", ErrInvalidInteger},
		{"i=-1", ErrInvalidInteger},
		{"i=+1", ErrInvalidInteger},
		{"s=1.5", ErrInvalidInteger},
		{"z=-", ErrInvalidInteger},
		{"z=--1", ErrInvalidInteger},
		{"f=x", ErrInvalidInteger},
		{"q=x", ErrInvalidInteger},
		{"i=4294967296", ErrIntegerOverflow},
		{"p=4294967296", ErrIntegerOverflow},
		{"s=99999999999999999999", ErrIntegerOverflow},
		{"z=-2147483649", ErrIntegerOverflow},
		{"z=-9223372036854775809", ErrIntegerOverflow},
		{"z=9223372036854775808", ErrIntegerOverflow},
		{"f=8", ErrInvalidCommand},
		{"q=3", ErrInvalidCommand},
		{"m=2", ErrInvalidCommand},
		{"C=2", ErrInvalidCommand},
		{"o=zz", ErrInvalidCommand},
		{"t=dd", ErrInvalidCommand},
		{"d=ii", ErrInvalidCommand},
		{"d=?", ErrInvalidCommand},
	} {
		t.Run(tt.body, func(t *testing.T) {
			if _, err := ParseCommand([]byte(tt.body + ";AAAA")); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestParseCommandExtremeValuesAndUnknownKeys(t *testing.T) {
	command, err := ParseCommand([]byte("i=4294967295,z=-2147483648,H=2147483647,N=abc,!=1;pay;load"))
	if err != nil {
		t.Fatal(err)
	}
	c := command.Controls
	if c.ImageID != 4294967295 || c.Layer != -2147483648 || c.CellOffsetX != 2147483647 {
		t.Fatalf("controls = %#v", c)
	}
	// Only the first ';' separates controls from the payload.
	if string(command.Payload) != "pay;load" {
		t.Fatalf("payload = %q", command.Payload)
	}
}

func TestParseAPCFraming(t *testing.T) {
	for _, tt := range []struct {
		apc  string
		want error
	}{
		{"\x1b_Ga=q\x1b\\", nil},
		{"\x1b_Ga=q\x9c", nil},
		{"\x1b_G\x9c", nil},
		{"\x1b_G", ErrInvalidAPC},
		{"\x1b_Xa=q\x1b\\", ErrInvalidAPC},
		{"\x1b_Ga=q", ErrAPCTruncated},
		{"\x1b_Ga=q\x1b", ErrAPCTruncated},
	} {
		if _, err := ParseAPC([]byte(tt.apc)); !errors.Is(err, tt.want) {
			t.Errorf("ParseAPC(%q) = %v, want %v", tt.apc, err, tt.want)
		}
	}
}

func TestParseAPCCopiesPayloadUnlessBorrowed(t *testing.T) {
	data := []byte("\x1b_Ga=q;AAAA\x1b\\")
	owned, err := ParseAPC(data)
	if err != nil {
		t.Fatal(err)
	}
	borrowed, err := ParseAPCBorrowed(data)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[7:], "BBBB")
	if string(owned.Payload) != "AAAA" || string(borrowed.Payload) != "BBBB" {
		t.Fatalf("owned = %q, borrowed = %q", owned.Payload, borrowed.Payload)
	}
}

// An endless APC must not grow the parser past its limit, and the text after
// its terminator must come through.
func TestParserBoundsAnOversizeAPC(t *testing.T) {
	for _, terminator := range []string{"\x1b\\", "\x9c"} {
		p := NewParser(Limits{MaxAPCBytes: 16})
		events := p.Feed([]byte("\x1b_Ga=t;"))
		chunk := bytes.Repeat([]byte("A\x1bA"), 1000)
		for range 100 {
			events = append(events, p.Feed(chunk)...)
		}
		if len(events) != 0 || len(p.apc) > 16 || cap(p.apc) > 32 {
			t.Fatalf("events = %d, buffered = %d/%d", len(events), len(p.apc), cap(p.apc))
		}
		events = p.Feed([]byte(terminator + "tail"))
		if len(events) != 2 || !errors.Is(events[0].Err, ErrAPCTooLarge) || string(events[1].Text) != "tail" {
			t.Fatalf("events = %#v", events)
		}
	}
}

func TestParserLimitBoundaries(t *testing.T) {
	limits := Limits{MaxAPCBytes: 8, MaxPayloadBytes: 3}
	for _, tt := range []struct {
		body string
		want error
	}{
		{"a=t;AAA", nil},
		{"a=t;AAAA", ErrPayloadTooLarge},
		{"a=t,q=1;A", ErrAPCTooLarge},
	} {
		if _, err := ParseCommand([]byte(tt.body), limits); !errors.Is(err, tt.want) {
			t.Errorf("ParseCommand(%q) = %v, want %v", tt.body, err, tt.want)
		}
		events := NewParser(limits).Feed([]byte("\x1b_G" + tt.body + "\x1b\\"))
		if len(events) != 1 || !errors.Is(events[0].Err, tt.want) {
			t.Errorf("Feed(%q) = %#v, want %v", tt.body, events, tt.want)
		}
	}
}

func TestParserFinishReportsAnUnfinishedOversizeAPC(t *testing.T) {
	p := NewParser(Limits{MaxAPCBytes: 4})
	p.Feed([]byte("\x1b_Ga=t;AAAA"))
	got := p.Finish()
	if len(got) != 1 || !errors.Is(got[0].Err, ErrAPCTooLarge) {
		t.Fatalf("events = %#v", got)
	}
	// The parser starts over.
	if got := p.Feed([]byte("ok")); len(got) != 1 || string(got[0].Text) != "ok" {
		t.Fatalf("events after Finish = %#v", got)
	}
}

func FuzzParserCutInvariance(f *testing.F) {
	f.Add([]byte(mixedStream), uint(9))
	f.Add([]byte("\x1b_Ga=t;\x1b\x1b\\"), uint(8))
	f.Add([]byte("\x1b\x1b_G\x9c"), uint(1))
	f.Add([]byte("\x1b_Ga=t;AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\x1b\\x"), uint(20))
	f.Fuzz(func(t *testing.T, data []byte, cut uint) {
		limits := Limits{MaxAPCBytes: 24}
		i := int(cut % uint(len(data)+1))
		whole := NewParser(limits)
		want := flatten(append(whole.Feed(data), whole.Finish()...))
		split := NewParser(limits)
		got := split.Feed(data[:i])
		got = append(got, split.Feed(data[i:])...)
		got = flatten(append(got, split.Finish()...))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("cut at %d: %#v, want %#v", i, got, want)
		}
	})
}

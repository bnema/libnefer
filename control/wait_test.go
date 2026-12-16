package control_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"bnema.dev/libnefer/control"
)

func TestUntilForms(t *testing.T) {
	tests := []struct {
		u    control.Until
		want string
	}{
		{control.WindowMappedApp("foot"), "window-mapped app_id=foot"},
		{control.WindowMappedMark("N"), "window-mapped mark=N"},
		{control.FocusedApp("foot"), "focused app_id=foot"},
		{control.FocusedMark("N"), "focused mark=N"},
		{control.Unmapped(7), "unmapped id=7"},
	}
	for _, tt := range tests {
		if tt.u.String() != tt.want {
			t.Errorf("got %q, want %q", tt.u, tt.want)
		}
		if err := tt.u.Validate(); err != nil {
			t.Errorf("%q: %v", tt.u, err)
		}
	}
}

func TestUntilValidateRejects(t *testing.T) {
	for _, u := range []control.Until{
		control.FocusedApp(""),
		control.FocusedApp("a b"),
		control.FocusedMark("a\nb"),
		control.WindowMappedMark("a/b"),
		"nonsense",
		"focused",
		"focused app_id=a b",
		"focused  app_id=a",       // double space
		" focused app_id=a",       // leading space
		"focused app_id=a\u00a0b", // no-break space
		"focused app_id=a\u2003b", // em space
		"focused window=a",        // unknown selector
		"visible app_id=a",        // unknown predicate
		"unmapped id=0",           // zero is not a window
		"unmapped id=-1",
		"unmapped id=abc",
		"unmapped app_id=a",
		"unmapped id=18446744073709551616", // overflows uint64
		control.WindowMappedMark(strings.Repeat("a", 65)),
		"focused mark=",
	} {
		if err := u.Validate(); !errors.Is(err, control.ErrInvalidArgument) {
			t.Errorf("%q: err = %v", u, err)
		}
	}
}

func TestUntilValidateAccepts(t *testing.T) {
	for _, u := range []control.Until{
		"focused app_id=org.example.App",
		"window-mapped mark=m-1_A",
		"unmapped id=18446744073709551615",
		control.WindowMappedMark(strings.Repeat("a", 64)),
	} {
		if err := u.Validate(); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
}

func TestWaitLevelValid(t *testing.T) {
	for _, l := range []control.WaitLevel{control.Committed, control.Settled, control.Presented} {
		if !l.Valid() {
			t.Errorf("%q invalid", l)
		}
	}
	if control.WaitLevel("later").Valid() || control.WaitLevel("").Valid() {
		t.Error("bogus level valid")
	}
}

func TestValidateTimeout(t *testing.T) {
	for _, d := range []time.Duration{0, time.Millisecond, 5 * time.Minute} {
		if err := control.ValidateTimeout(d); err != nil {
			t.Errorf("%v: %v", d, err)
		}
	}
	for _, d := range []time.Duration{5*time.Minute + time.Nanosecond, time.Hour, -1} {
		if err := control.ValidateTimeout(d); !errors.Is(err, control.ErrInvalidArgument) {
			t.Errorf("%v: err = %v", d, err)
		}
	}
}

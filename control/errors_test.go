package control_test

import (
	"errors"
	"testing"

	"bnema.dev/libnefer/control"
)

func TestReplyErrMapsEveryCode(t *testing.T) {
	sentinels := map[string]error{
		"bad-request":     control.ErrBadRequest,
		"unknown-command": control.ErrUnknownCommand,
		"forbidden":       control.ErrForbidden,
		"locked":          control.ErrLocked,
		"busy":            control.ErrBusy,
		"timeout":         control.ErrTimeout,
		"capture-failed":  control.ErrCaptureFailed,
		"no-target":       control.ErrNoTarget,
	}
	for code, want := range sentinels {
		t.Run(code, func(t *testing.T) {
			err := control.Reply{ErrorCode: code, Detail: "d"}.Err()
			if !errors.Is(err, want) {
				t.Fatalf("errors.Is(%v, sentinel) = false", err)
			}
			for other, o := range sentinels {
				if other != code && errors.Is(err, o) {
					t.Fatalf("also matches %s", other)
				}
			}
			var ce *control.Error
			if !errors.As(err, &ce) || ce.Code != code || ce.Detail != "d" {
				t.Fatalf("errors.As = %+v", ce)
			}
		})
	}
}

func TestReplyErrOK(t *testing.T) {
	if err := (control.Reply{OK: true}).Err(); err != nil {
		t.Fatal(err)
	}
}

func TestErrorString(t *testing.T) {
	if got := (&control.Error{Code: "busy"}).Error(); got != "neferwl: busy" {
		t.Fatal(got)
	}
	if got := (&control.Error{Code: "busy", Detail: "x"}).Error(); got != "neferwl: busy: x" {
		t.Fatal(got)
	}
}

func TestNilErrorIsSafe(t *testing.T) {
	var e *control.Error
	if e.Error() == "" {
		t.Error("nil Error has empty text")
	}
	if errors.Is(e, control.ErrTimeout) || e.Is(control.ErrTimeout) {
		t.Error("nil Error matches a sentinel")
	}
	if (&control.Error{Code: "busy"}).Is(nil) {
		t.Error("matches nil target")
	}
	var typedNil *control.Error
	if errors.Is(&control.Error{Code: "busy"}, typedNil) {
		t.Error("matches typed nil target")
	}
}

func TestClientSideErrorsDistinct(t *testing.T) {
	if errors.Is(control.ErrProtocol, control.ErrBadRequest) {
		t.Fatal("client error matches server sentinel")
	}
}

func TestStreamSentinelsDistinct(t *testing.T) {
	var e *control.Error
	if errors.Is(control.ErrStale, control.ErrReconnect) || errors.Is(control.ErrReconnect, control.ErrStale) {
		t.Fatal("ErrStale and ErrReconnect must be distinct")
	}
	for _, err := range []error{control.ErrStale, control.ErrReconnect} {
		if errors.As(err, &e) {
			t.Fatalf("%v must not be a *Error", err)
		}
	}
}

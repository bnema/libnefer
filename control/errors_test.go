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

func TestClientSideErrorsDistinct(t *testing.T) {
	if errors.Is(control.ErrProtocol, control.ErrBadRequest) {
		t.Fatal("client error matches server sentinel")
	}
}

//go:build linux

package pty

import (
	"os"
	"syscall"
	"testing"

	"bnema.dev/libnefer/mux/rawterm"
)

// real I/O: opens a real PTY.
func TestSetSizePreservesPixelDimensions(t *testing.T) {
	masterFD, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("open /dev/ptmx: %v", err)
	}
	master := os.NewFile(uintptr(masterFD), "pty-master")
	defer func() {
		if err := master.Close(); err != nil {
			t.Errorf("close master: %v", err)
		}
	}()
	slave, err := rawterm.PreparePty(masterFD)
	if err != nil {
		t.Fatalf("PreparePty: %v", err)
	}
	defer func() {
		if err := slave.Close(); err != nil {
			t.Errorf("close slave: %v", err)
		}
	}()

	if err := setSize(masterFD, Size{Cols: 80, Rows: 24, PixelWidth: 640, PixelHeight: 384}); err != nil {
		t.Fatalf("setSize: %v", err)
	}
	got, err := rawterm.GetWinsize(int(slave.Fd()))
	if err != nil {
		t.Fatalf("GetWinsize: %v", err)
	}
	want := rawterm.Winsize{Col: 80, Row: 24, Xpixel: 640, Ypixel: 384}
	if got != want {
		t.Fatalf("winsize = %+v, want %+v", got, want)
	}
}

//go:build unix

package headless

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/session"
)

// Proof is the result of RunProof.
type Proof struct {
	Saved           string
	Shot            []byte
	Colours         int
	BaselineColours int
}

func validPath(p string) error {
	if strings.ContainsAny(p, " ;\t\n") {
		return fmt.Errorf("headless: path %q contains a space or ';': %w", p, control.ErrInvalidArgument)
	}
	return nil
}

// readReady reads one line from f and requires it to be "ready". It stops at
// deadline or when ctx is cancelled.
func readReady(ctx context.Context, f *os.File, deadline time.Time) error {
	stop := context.AfterFunc(ctx, func() { _ = f.SetReadDeadline(time.Now()) })
	defer stop()
	if err := f.SetReadDeadline(deadline); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(line); got != "ready" {
		return fmt.Errorf("headless: readiness signal %q, want %q", got, "ready")
	}
	return nil
}

// OpenEditor spawns nvim in foot under mark, waits for the window to map and
// for nvim's UIEnter signal, and returns the window.
func OpenEditor(ctx context.Context, c *control.Client, s *session.Session, mark, file string) (control.Window, error) {
	if !control.ValidMarkName(mark) {
		return control.Window{}, fmt.Errorf("headless: invalid mark %q: %w", mark, control.ErrInvalidArgument)
	}
	if err := validPath(file); err != nil {
		return control.Window{}, err
	}
	if err := validPath(s.Root); err != nil {
		return control.Window{}, err
	}
	fifo := filepath.Join(s.Root, "ready-"+mark+".fifo")
	vimrc := filepath.Join(s.Root, "vimrc-"+mark)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		return control.Window{}, err
	}
	rc := fmt.Sprintf("autocmd UIEnter * call writefile(['ready'], '%s')\n", fifo)
	if err := os.WriteFile(vimrc, []byte(rc), 0o600); err != nil {
		return control.Window{}, err
	}
	// O_RDWR returns at once and keeps the FIFO open until nvim writes.
	f, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		return control.Window{}, err
	}
	defer f.Close()
	rep, err := c.Do(ctx, "spawn --mark "+mark+" foot -e nvim -u "+vimrc+" -i NONE -n "+file,
		control.WithUntil(control.WindowMappedMark(mark)), control.Timeout(20*time.Second))
	if err != nil {
		return control.Window{}, fmt.Errorf("headless: spawn editor: %w", err)
	}
	dl := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	if err := readReady(ctx, f, dl); err != nil {
		return control.Window{}, fmt.Errorf("headless: waiting for nvim: %w", err)
	}
	for _, w := range rep.State.Windows {
		if slices.Contains(w.Marks, mark) {
			return w, nil
		}
	}
	return control.Window{}, fmt.Errorf("headless: no window with mark %q", mark)
}

// RunProof opens nvim, types marker, captures the screen, saves and quits.
// It does not judge the colour counts.
func RunProof(ctx context.Context, c *control.Client, s *session.Session, marker string) (Proof, error) {
	var p Proof
	shots, err := c.Shot(ctx, nil, true, 10*time.Second)
	if err != nil {
		return p, fmt.Errorf("headless: baseline shot: %w", err)
	}
	if len(shots) == 0 {
		return p, fmt.Errorf("headless: baseline shot is empty")
	}
	if p.BaselineColours, err = DistinctColours(shots[0].PNG); err != nil {
		return p, fmt.Errorf("headless: baseline colours: %w", err)
	}
	file := filepath.Join(s.Root, "proof.txt")
	win, err := OpenEditor(ctx, c, s, "nvh-ed", file)
	if err != nil {
		return p, fmt.Errorf("headless: open editor: %w", err)
	}
	// nvim starts in normal mode: "i" enters insert mode.
	if _, err = c.Type(ctx, "i"+marker); err != nil {
		return p, fmt.Errorf("headless: type marker: %w", err)
	}
	if _, err = c.Key(ctx, "Escape"); err != nil {
		return p, fmt.Errorf("headless: leave insert mode: %w", err)
	}
	shots, err = c.Shot(ctx, nil, true, 10*time.Second)
	if err != nil {
		return p, fmt.Errorf("headless: editor shot: %w", err)
	}
	if len(shots) == 0 {
		return p, fmt.Errorf("headless: editor shot is empty")
	}
	p.Shot = shots[0].PNG
	if p.Colours, err = DistinctColours(p.Shot); err != nil {
		return p, fmt.Errorf("headless: editor colours: %w", err)
	}
	if _, err = c.Type(ctx, ":wq"); err != nil {
		return p, fmt.Errorf("headless: save and quit: %w", err)
	}
	if _, err = c.Key(ctx, "Return", control.WithUntil(control.Unmapped(win.ID)), control.Timeout(10*time.Second)); err != nil {
		return p, fmt.Errorf("headless: save and quit: %w", err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return p, fmt.Errorf("headless: read saved file: %w", err)
	}
	p.Saved = string(b)
	if p.Saved != marker+"\n" {
		return p, fmt.Errorf("headless: saved %q, want %q", p.Saved, marker+"\n")
	}
	return p, nil
}

// DistinctColours decodes a PNG and counts its distinct RGBA values.
func DistinctColours(data []byte) (int, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	seen := map[[4]uint32]struct{}{}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			seen[[4]uint32{r, g, bl, a}] = struct{}{}
		}
	}
	return len(seen), nil
}

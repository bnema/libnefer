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
	"bnema.dev/libnefer/control/unixsock"
	"bnema.dev/libnefer/session"
)

// signalTimeout bounds each wait on the compositor or on nvim.
const signalTimeout = 20 * time.Second

// Proof is the result of RunProof.
type Proof struct {
	Saved string
	// Shot shows the editor with the typed text.
	Shot []byte
	// Colours counts the distinct colours of Shot, and BaselineColours those of
	// the same editor before the text: drawn text adds some.
	Colours, BaselineColours int
}

func validPath(p string) error {
	if strings.ContainsAny(p, " ;\t\n") {
		return fmt.Errorf("headless: path %q contains a space or ';': %w", p, control.ErrInvalidArgument)
	}
	return nil
}

// Editor is an nvim running in foot. It reports its state on a FIFO, one word
// per line: "ready" (UIEnter), "normal" (insert mode left) and "written".
type Editor struct {
	Window  control.Window
	signals *os.File
	lines   *bufio.Reader
}

// Close closes the signal FIFO. The window belongs to the session.
func (e *Editor) Close() error { return e.signals.Close() }

func (e *Editor) wait(ctx context.Context, want string) error {
	return readSignal(ctx, e.signals, e.lines, time.Now().Add(signalTimeout), want)
}

// readSignal reads one line from r, which buffers f, and requires it to be
// want. It stops at deadline, at the context's deadline or when ctx is
// cancelled. A zero deadline means none.
func readSignal(ctx context.Context, f *os.File, r *bufio.Reader, deadline time.Time, want string) error {
	stop := context.AfterFunc(ctx, func() { _ = f.SetReadDeadline(time.Now()) })
	defer stop()
	if err := f.SetReadDeadline(deadline); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return fmt.Errorf("headless: waiting for %q: %w", want, err)
	}
	if got := strings.TrimSpace(line); got != want {
		return fmt.Errorf("headless: signal %q, want %q", got, want)
	}
	return nil
}

// OpenEditor spawns nvim in foot under mark and waits for the window to map
// and for nvim's UIEnter. The caller must close the returned Editor.
//
// UIEnter does not mean that nvim is done talking to the terminal: the replies
// to its queries can still arrive between typed keys. Never send it a bare
// Escape: followed by such a reply, it is lost.
func OpenEditor(ctx context.Context, c *control.Client, s *session.Session, mark, file string) (_ *Editor, err error) {
	if !control.ValidMarkName(mark) {
		return nil, fmt.Errorf("headless: invalid mark %q: %w", mark, control.ErrInvalidArgument)
	}
	if err := validPath(file); err != nil {
		return nil, err
	}
	if err := validPath(s.Root); err != nil {
		return nil, err
	}
	fifo := filepath.Join(s.Root, "signals-"+mark+".fifo")
	vimrc := filepath.Join(s.Root, "vimrc-"+mark)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		return nil, err
	}
	var rc strings.Builder
	for _, on := range [][2]string{{"UIEnter *", "ready"}, {"ModeChanged i*:n*", "normal"}, {"BufWritePost *", "written"}} {
		fmt.Fprintf(&rc, "autocmd %s call writefile(['%s'], '%s')\n", on[0], on[1], fifo)
	}
	if err := os.WriteFile(vimrc, []byte(rc.String()), 0o600); err != nil {
		return nil, err
	}
	// O_RDWR returns at once and keeps the FIFO open between nvim's writes.
	f, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	e := &Editor{signals: f, lines: bufio.NewReader(f)}
	defer func() {
		if err != nil {
			_ = e.Close()
		}
	}()
	rep, err := c.Do(ctx, "spawn --mark "+mark+" foot -e nvim -u "+vimrc+" -i NONE -n "+file,
		control.WithUntil(control.WindowMappedMark(mark)), control.Timeout(signalTimeout))
	if err != nil {
		return nil, fmt.Errorf("headless: spawn editor: %w", err)
	}
	if err := e.wait(ctx, "ready"); err != nil {
		return nil, err
	}
	for _, w := range rep.State.Windows {
		if slices.Contains(w.Marks, mark) {
			e.Window = w
			return e, nil
		}
	}
	return nil, fmt.Errorf("headless: no window with mark %q", mark)
}

// waitOutput waits until the session lists an output: a new session is
// reachable before it has one, and refuses captures until then.
func waitOutput(ctx context.Context, s *session.Session) error {
	ctx, cancel := context.WithTimeout(ctx, signalTimeout)
	defer cancel()
	sub, err := unixsock.Subscribe(ctx, s.ID, control.WithRuntimeDir(s.RuntimeDir))
	if err != nil {
		return err
	}
	defer func() { _ = sub.Close() }()
	for {
		ev, err := sub.Next(ctx)
		if err != nil {
			return err
		}
		if ev.Kind == control.EventEnd {
			return ev.Err
		}
		if len(ev.State.Outputs) > 0 {
			return nil
		}
	}
}

// shot captures the first output.
func shot(ctx context.Context, c *control.Client) ([]byte, int, error) {
	shots, err := c.Shot(ctx, nil, true, 10*time.Second)
	if err != nil {
		return nil, 0, err
	}
	if len(shots) == 0 {
		return nil, 0, fmt.Errorf("empty shot")
	}
	n, err := DistinctColours(shots[0].PNG)
	return shots[0].PNG, n, err
}

// shotAbove captures until the screen has more than colours distinct colours:
// a program can be ready before the terminal has drawn it. After signalTimeout
// it returns the last capture, for the caller to judge.
func shotAbove(ctx context.Context, c *control.Client, colours int) ([]byte, int, error) {
	for deadline := time.Now().Add(signalTimeout); ; {
		png, n, err := shot(ctx, c)
		if err != nil || n > colours || time.Now().After(deadline) {
			return png, n, err
		}
	}
}

// shotStable captures until two captures in a row have the same number of
// colours, above colours: the screen is then fully drawn. After signalTimeout it
// returns the last count.
func shotStable(ctx context.Context, c *control.Client, colours int) (int, error) {
	last := colours
	for deadline := time.Now().Add(signalTimeout); ; {
		_, n, err := shot(ctx, c)
		if err != nil || (n > colours && n == last) || time.Now().After(deadline) {
			return n, err
		}
		last = n
	}
}

// RunProof opens nvim, types marker, captures the screen, saves and quits.
// It does not judge the colour counts. The marker needs several different
// letters: a lone dot adds too few colours to be noticed.
func RunProof(ctx context.Context, c *control.Client, s *session.Session, marker string) (Proof, error) {
	var p Proof
	if err := waitOutput(ctx, s); err != nil {
		return p, fmt.Errorf("headless: waiting for an output: %w", err)
	}
	_, empty, err := shot(ctx, c)
	if err != nil {
		return p, fmt.Errorf("headless: empty shot: %w", err)
	}
	file := filepath.Join(s.Root, "proof.txt")
	ed, err := OpenEditor(ctx, c, s, "nvh-ed", file)
	if err != nil {
		return p, fmt.Errorf("headless: open editor: %w", err)
	}
	defer func() { _ = ed.Close() }()
	if p.BaselineColours, err = shotStable(ctx, c, empty); err != nil {
		return p, fmt.Errorf("headless: baseline shot: %w", err)
	}
	// nvim starts in normal mode: "i" enters insert mode.
	if _, err = c.Type(ctx, "i"+marker); err != nil {
		return p, fmt.Errorf("headless: type marker: %w", err)
	}
	// Ctrl+\ Ctrl+N leaves insert mode once the text is read. Escape can be lost,
	// see OpenEditor, and Ctrl+C discards the text that nvim has not read yet.
	for _, key := range []string{"Ctrl+backslash", "Ctrl+n"} {
		if _, err = c.Key(ctx, key); err != nil {
			return p, fmt.Errorf("headless: leave insert mode: %w", err)
		}
	}
	if err := ed.wait(ctx, "normal"); err != nil {
		return p, fmt.Errorf("headless: leave insert mode: %w", err)
	}
	if p.Shot, p.Colours, err = shotAbove(ctx, c, p.BaselineColours); err != nil {
		return p, fmt.Errorf("headless: editor shot: %w", err)
	}
	if _, err = c.Type(ctx, ":wq"); err != nil {
		return p, fmt.Errorf("headless: save and quit: %w", err)
	}
	if _, err = c.Key(ctx, "Return"); err != nil {
		return p, fmt.Errorf("headless: save and quit: %w", err)
	}
	if err := ed.wait(ctx, "written"); err != nil {
		return p, fmt.Errorf("headless: save: %w", err)
	}
	if _, err = c.Do(ctx, "none", control.WithUntil(control.Unmapped(ed.Window.ID)), control.Timeout(signalTimeout)); err != nil {
		return p, fmt.Errorf("headless: quit: %w", err)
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

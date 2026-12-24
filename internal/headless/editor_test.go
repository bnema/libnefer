//go:build unix

package headless

import (
	"bufio"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encode(t *testing.T, cols []color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for i := 0; i < 4; i++ {
		img.Set(i%2, i/2, cols[i%len(cols)])
	}
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, img))
	return b.Bytes()
}

func TestDistinctColours(t *testing.T) {
	n, err := DistinctColours(encode(t, []color.Color{color.RGBA{1, 2, 3, 255}}))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = DistinctColours(encode(t, []color.Color{
		color.RGBA{1, 0, 0, 255}, color.RGBA{0, 1, 0, 255}, color.RGBA{0, 0, 1, 255}, color.RGBA{9, 9, 9, 255}}))
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	_, err = DistinctColours([]byte("garbage"))
	assert.Error(t, err)
}

func waitReady(path string, deadline time.Time) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return readSignal(context.Background(), f, bufio.NewReader(f), deadline, "ready")
}

func mkfifo(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f.fifo")
	require.NoError(t, syscall.Mkfifo(p, 0o600))
	return p
}

func TestWaitReadyDeadline(t *testing.T) {
	start := time.Now()
	err := waitReady(mkfifo(t), time.Now().Add(100*time.Millisecond))
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	assert.Less(t, time.Since(start), 300*time.Millisecond)
}

func TestWaitReadyWriter(t *testing.T) {
	p := mkfifo(t)
	go func() {
		time.Sleep(50 * time.Millisecond)
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err == nil {
			_, _ = f.WriteString("ready\n")
			time.Sleep(200 * time.Millisecond)
			f.Close()
		}
	}()
	assert.NoError(t, waitReady(p, time.Now().Add(2*time.Second)))
}

func TestWaitReadyWrongContent(t *testing.T) {
	p := mkfifo(t)
	go func() {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err == nil {
			_, _ = f.WriteString("nope\n")
			time.Sleep(200 * time.Millisecond)
			f.Close()
		}
	}()
	assert.Error(t, waitReady(p, time.Now().Add(2*time.Second)))
}

// nvim can write several signals before the first one is read.
func TestReadSignalKeepsBufferedLines(t *testing.T) {
	f, err := os.OpenFile(mkfifo(t), os.O_RDWR, 0)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteString("ready\nnormal\n")
	require.NoError(t, err)
	r := bufio.NewReader(f)
	deadline := time.Now().Add(2 * time.Second)

	require.NoError(t, readSignal(context.Background(), f, r, deadline, "ready"))
	require.NoError(t, readSignal(context.Background(), f, r, deadline, "normal"))
}

func TestValidPath(t *testing.T) {
	assert.NoError(t, validPath("/tmp/nvh-x/proof.txt"))
	assert.ErrorIs(t, validPath("/tmp/a b/proof.txt"), control.ErrInvalidArgument)
	assert.ErrorIs(t, validPath("/tmp/a;b"), control.ErrInvalidArgument)
}

func TestOpenEditorRejectsInvalidMark(t *testing.T) {
	_, err := OpenEditor(context.Background(), nil, &session.Session{Root: "/tmp/x"}, "bad mark", "/tmp/x/f")
	assert.ErrorIs(t, err, control.ErrInvalidArgument)
}

func TestReadReadyCancel(t *testing.T) {
	f, err := os.OpenFile(mkfifo(t), os.O_RDWR, 0)
	require.NoError(t, err)
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	err = readSignal(ctx, f, bufio.NewReader(f), time.Time{}, "ready")
	assert.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)
}

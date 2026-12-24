package capture

import (
	"context"
	"errors"
	"testing"

	"bnema.dev/go-wayland-bindings/client/extimagecapturesource"
	"github.com/stretchr/testify/require"
)

// A source that cannot be created ends the capture before any session.
func TestCaptureReturnsSourceError(t *testing.T) {
	want := errors.New("create source failed")
	cp := &copySession{}
	var dst Frame
	err := cp.capture(context.Background(), &dst,
		func() (*extimagecapturesource.ExtImageCaptureSource, error) { return nil, step("create source", want) }, nil)
	require.ErrorIs(t, err, want)
	require.ErrorContains(t, err, "capture: create source: ")
	require.Empty(t, dst.Pix)
}

func TestOutputCapturerCloseReportsDestroyError(t *testing.T) {
	want := errors.New("destroy failed")
	src := newMockoutputSourceManager(t)
	src.EXPECT().Destroy().Return(want).Once()
	cp := &OutputCapturer{src: src}

	require.ErrorIs(t, cp.Close(), want)
	require.NoError(t, cp.Close(), "nothing is destroyed twice")
}

func TestBufferOfImpossibleSizeIsUnsupported(t *testing.T) {
	for name, size := range map[string][2]int{
		"negative width":     {-1, 4},
		"zero height":        {4, 0},
		"row past int32":     {1 << 29, 1},
		"buffer past int32":  {1 << 15, 1 << 15},
		"huge in both sides": {1<<29 - 1, 1<<32 - 1},
	} {
		t.Run(name, func(t *testing.T) {
			var b shmBuffer
			require.ErrorIs(t, b.ensure(nil, size[0], size[1], formatARGB8888), ErrUnsupported)
			require.Nil(t, b.data)
			require.Nil(t, b.buf)
		})
	}
}

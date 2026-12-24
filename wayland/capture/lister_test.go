package capture

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestListerCloseDestroysFinishedList(t *testing.T) {
	m := newMocktoplevelList(t)
	stop := m.EXPECT().Stop().Return(nil).Once()
	m.EXPECT().Destroy().Return(nil).Once().NotBefore(stop)
	l := newLister(m, nil)
	l.onFinished()

	require.NoError(t, l.Close())
	require.NoError(t, l.Close()) // idempotent: no further requests
}

// Until finished, toplevels already on their way need the list: it is
// destroyed on the owner once finished arrives, and only once.
func TestListerCloseDestroysListWhenFinishedArrives(t *testing.T) {
	m := newMocktoplevelList(t)
	m.EXPECT().Stop().Return(nil).Once()
	q := newMockownerQueue(t)
	l := newLister(m, q)
	require.NoError(t, l.Close()) // strict: Destroy would fail here

	var task func()
	q.EXPECT().Post(mock.Anything).Run(func(f func()) { task = f }).Once()
	l.onFinished()
	l.onFinished()

	m.EXPECT().Destroy().Return(nil).Once() // not before the owner runs it
	task()
	require.NoError(t, l.Close())
}

// finished can be handled by the reader while Close is still sending stop.
func TestListerFinishedDuringStopDestroysOnceAfterIt(t *testing.T) {
	m := newMocktoplevelList(t)
	l := newLister(m, nil)
	stopped := false
	m.EXPECT().Stop().RunAndReturn(func() error {
		l.onFinished()
		stopped = true
		return nil
	}).Once()
	m.EXPECT().Destroy().RunAndReturn(func() error {
		require.True(t, stopped, "destroy before stop was sent")
		return nil
	}).Once()

	require.NoError(t, l.Close())
}

func TestListerCloseReportsFirstError(t *testing.T) {
	want := errors.New("stop failed")
	m := newMocktoplevelList(t)
	m.EXPECT().Stop().Return(want).Once()
	m.EXPECT().Destroy().Return(nil).Once()

	l := newLister(m, nil)
	l.onFinished()
	require.ErrorIs(t, l.Close(), want)
}

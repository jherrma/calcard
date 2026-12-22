package synclog

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type fakePruner struct {
	mu      sync.Mutex
	cutoffs []time.Time
	err     error
}

func (f *fakePruner) PruneChangeLog(_ context.Context, before time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cutoffs = append(f.cutoffs, before)
	return 3, f.err
}

func (f *fakePruner) calls() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.cutoffs...)
}

func TestRunOncePrunesEveryLogAtNowMinusRetention(t *testing.T) {
	cals, books := &fakePruner{}, &fakePruner{}
	j := NewPruneJob(map[string]Pruner{"calendars": cals, "address books": books}, 48*time.Hour, nil)
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.FixedZone("x", 3600))
	j.now = func() time.Time { return now }
	j.RunOnce(context.Background())
	want := []time.Time{time.Date(2026, 6, 8, 11, 0, 0, 0, time.UTC)}
	assert.Equal(t, want, cals.calls())
	assert.Equal(t, want, books.calls())
}

// TestRunOnceGoesOnAfterAFailingLog: every log fails, so whichever the map
// iteration visits first, a sweep that stopped at the first error would leave
// the others uncalled. Independent of iteration order, unlike a test with one
// failing and one healthy log.
func TestRunOnceGoesOnAfterAFailingLog(t *testing.T) {
	logs := map[string]Pruner{}
	fakes := map[string]*fakePruner{}
	for _, name := range []string{"calendars", "address books", "third"} {
		f := &fakePruner{err: errors.New("boom")}
		logs[name], fakes[name] = f, f
	}
	NewPruneJob(logs, time.Hour, nil).RunOnce(context.Background())
	for name, f := range fakes {
		assert.Len(t, f.calls(), 1, "%s: a failing log does not stop the others", name)
	}
}

func TestRunSweepsAfterFirstDelayAndStops(t *testing.T) {
	p := &fakePruner{}
	j := NewPruneJob(map[string]Pruner{"calendars": p}, 24*time.Hour, nil)
	j.firstDelay, j.interval = time.Millisecond, 5*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { j.Run(ctx); close(done) }()
	assert.Eventually(t, func() bool { return len(p.calls()) >= 2 }, time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestRunDisabledWithoutRetention(t *testing.T) {
	p := &fakePruner{}
	j := NewPruneJob(map[string]Pruner{"calendars": p}, 0, nil)
	j.firstDelay = time.Millisecond
	j.Run(context.Background()) // returns at once
	assert.Empty(t, p.calls())
}

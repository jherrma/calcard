// Package synclog keeps the WebDAV-Sync change logs bounded (#268, finding 6).
package synclog

import (
	"context"
	"log/slog"
	"time"
)

const (
	// pruneInterval is how often the job runs.
	pruneInterval = 24 * time.Hour
	// pruneFirstDelay is how long Run waits before its first sweep, so a
	// process redeployed more often than the interval still prunes.
	pruneFirstDelay = time.Minute
	// pruneTimeout bounds one sweep.
	pruneTimeout = 5 * time.Minute
)

// Pruner deletes the change-log rows written before a cutoff, except each
// collection's newest such row and its current-token row. calendar.CalendarRepository and
// addressbook.Repository implement it.
type Pruner interface {
	PruneChangeLog(ctx context.Context, before time.Time) (int64, error)
}

// PruneJob deletes change-log rows older than the retention from every log it
// is given. The DELETEs are idempotent, so several server instances running
// it are harmless.
type PruneJob struct {
	logs      map[string]Pruner // name (for the log line) -> log
	retention time.Duration
	logger    *slog.Logger

	// now, interval and firstDelay are injectable for tests.
	now        func() time.Time
	interval   time.Duration
	firstDelay time.Duration
}

// NewPruneJob builds the job; retention <= 0 makes Run a no-op. A nil logger
// is slog.Default().
func NewPruneJob(logs map[string]Pruner, retention time.Duration, logger *slog.Logger) *PruneJob {
	if logger == nil {
		logger = slog.Default()
	}
	return &PruneJob{logs: logs, retention: retention, logger: logger, now: time.Now, interval: pruneInterval, firstDelay: pruneFirstDelay}
}

// Run prunes once after the first delay and then every interval until ctx is
// cancelled. It blocks, so the caller owns the goroutine.
func (j *PruneJob) Run(ctx context.Context) {
	if j.retention <= 0 {
		j.logger.Info("sync change-log pruning disabled")
		return
	}
	j.logger.Info("sync change-log pruning started", "interval", j.interval.String(), "retention", j.retention.String())

	first := time.NewTimer(j.firstDelay)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
		j.RunOnce(ctx)
	}
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			j.RunOnce(ctx)
		}
	}
}

// RunOnce prunes every log once. Errors are logged and retried next time.
func (j *PruneJob) RunOnce(ctx context.Context) {
	cutoff := j.now().UTC().Add(-j.retention)
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	for name, log := range j.logs {
		n, err := log.PruneChangeLog(ctx, cutoff)
		if err != nil {
			j.logger.Error("sync change-log pruning failed", "log", name, "error", err)
			continue
		}
		if n > 0 {
			j.logger.Info("pruned sync change-log rows", "log", name, "count", n, "cutoff", cutoff)
		}
	}
}

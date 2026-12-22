package birthday

import (
	"context"
	"log/slog"
	"time"
)

// DailyInterval is how often Job rebuilds every birthday calendar: the window
// moves by a day, and a revoked share or a deleted account is caught by the
// next run at the latest.
const DailyInterval = 24 * time.Hour

// Job rebuilds every user's birthday calendar at start (boot) and then once
// per interval (#254). One user's failure is logged and the others go on.
type Job struct {
	service  *Service
	interval time.Duration
}

// NewJob builds the job; an interval <= 0 is DailyInterval.
func NewJob(service *Service, interval time.Duration) *Job {
	if interval <= 0 {
		interval = DailyInterval
	}
	return &Job{service: service, interval: interval}
}

// Run blocks until ctx is cancelled.
func (j *Job) Run(ctx context.Context) {
	j.RunOnce(ctx)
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

// RunOnce rebuilds every calendar once.
func (j *Job) RunOnce(ctx context.Context) {
	failed, err := j.service.RegenerateAll(ctx)
	if err != nil && ctx.Err() == nil {
		slog.Error("birthday calendars: regeneration run failed", slog.Any("error", err))
		return
	}
	if failed > 0 {
		slog.Warn("birthday calendars: some users could not be regenerated", slog.Int("failed", failed))
	}
}

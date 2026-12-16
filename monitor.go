package backup

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/number"
)

// Health is the state of the backups on one disk.
type Health struct {
	// Disk is the disk's name.
	Disk string
	// Backups are the disk's backups, newest first.
	Backups []File
	// Problems describe what is wrong, one sentence each. A healthy disk
	// has none.
	Problems []string
}

// Healthy reports whether the disk has no problems.
func (h Health) Healthy() bool {
	return len(h.Problems) == 0
}

// Monitor checks the backups on every disk: a disk is unhealthy when it
// can't be read, has no backups, its newest backup is older than
// Config.MaxAge, or its backups use more than Config.MaxStorageMB. It
// dispatches [Unhealthy] for each unhealthy disk.
func (b *Backup) Monitor(ctx context.Context) []Health {
	now := date.Now(ctx)
	var all []Health
	for _, listed := range b.List(ctx) {
		health := Health{Disk: listed.Disk, Backups: listed.Backups}
		switch newest, ok := listed.Newest(); {
		case listed.Err != nil:
			health.Problems = append(health.Problems, fmt.Sprintf("The backups can't be read: %v.", listed.Err))
		case !ok:
			health.Problems = append(health.Problems, "There are no backups.")
		case now.Sub(newest.Date) > b.cfg.MaxAge:
			health.Problems = append(health.Problems, fmt.Sprintf(
				"The newest backup was made %s, more than %s ago.",
				newest.Date.UTC().Format(time.DateTime+" MST"), describeAge(b.cfg.MaxAge)))
		}
		if limit := int64(b.cfg.MaxStorageMB) * 1024 * 1024; limit > 0 && listed.Size() > limit {
			health.Problems = append(health.Problems, fmt.Sprintf(
				"The backups use %s, more than the limit of %s.", number.FileSize(listed.Size()), number.FileSize(limit)))
		}
		if !health.Healthy() {
			b.emit(ctx, Unhealthy{Name: b.cfg.Name, Disk: listed.Disk, Problems: health.Problems})
		}
		all = append(all, health)
	}

	return all
}

// describeAge describes a whole number of days, or else a duration.
func describeAge(d time.Duration) string {
	day := 24 * time.Hour
	switch {
	case d == day:
		return "1 day"
	case d%day == 0:
		return fmt.Sprintf("%d days", d/day)
	}

	return d.String()
}

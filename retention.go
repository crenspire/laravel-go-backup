package backup

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Strategy decides which backups on a disk backup:clean deletes. Set
// Config.Strategy to use a strategy of your own.
type Strategy interface {
	// Delete returns the backups to delete from backups, which are one
	// disk's backups, newest first, at the time now.
	Delete(now time.Time, backups []File) []File
}

// Retention is the default [Strategy], which thins out older backups as
// spatie/laravel-backup does. It keeps:
//
//   - every backup from the last KeepAllDays days,
//   - then the newest backup of each day for KeepDailyDays days,
//   - then the newest backup of each week for KeepWeeklyWeeks weeks,
//   - then the newest backup of each month for KeepMonthlyMonths months,
//
// and deletes every older backup. Then, while the backups that are left use
// more than MaxStorageMB megabytes, it deletes the oldest. It never deletes
// the newest backup.
type Retention struct {
	// KeepAllDays is set by BACKUP_KEEP_ALL_DAYS, and is 7 unless set.
	KeepAllDays int
	// KeepDailyDays is set by BACKUP_KEEP_DAILY_DAYS, and is 16 unless set.
	KeepDailyDays int
	// KeepWeeklyWeeks is set by BACKUP_KEEP_WEEKLY_WEEKS, and is 8 unless
	// set.
	KeepWeeklyWeeks int
	// KeepMonthlyMonths is set by BACKUP_KEEP_MONTHLY_MONTHS, and is 4
	// unless set.
	KeepMonthlyMonths int
	// MaxStorageMB is set by BACKUP_MAX_STORAGE_MB, and is 5000 unless set.
	// Zero turns the limit off.
	MaxStorageMB int
}

func (r Retention) check() error {
	var errs []error
	for variable, value := range map[string]int{
		"BACKUP_KEEP_ALL_DAYS":       r.KeepAllDays,
		"BACKUP_KEEP_DAILY_DAYS":     r.KeepDailyDays,
		"BACKUP_KEEP_WEEKLY_WEEKS":   r.KeepWeeklyWeeks,
		"BACKUP_KEEP_MONTHLY_MONTHS": r.KeepMonthlyMonths,
		"BACKUP_MAX_STORAGE_MB":      r.MaxStorageMB,
	} {
		if value < 0 {
			errs = append(errs, fmt.Errorf("backup: %s can't be negative, but it is %d", variable, value))
		}
	}

	return errors.Join(errs...)
}

// Delete returns the backups that the retention periods and the storage
// limit don't keep.
func (r Retention) Delete(now time.Time, backups []File) []File {
	if len(backups) <= 1 {
		return nil
	}
	sorted := slices.Clone(backups)
	slices.SortStableFunc(sorted, func(a, b File) int { return b.Date.Compare(a.Date) })

	now = now.UTC()
	allEnd := now.AddDate(0, 0, -r.KeepAllDays)
	dailyEnd := allEnd.AddDate(0, 0, -r.KeepDailyDays)
	weeklyEnd := dailyEnd.AddDate(0, 0, -7*r.KeepWeeklyWeeks)
	monthlyEnd := weeklyEnd.AddDate(0, -r.KeepMonthlyMonths, 0)

	var deleted, kept []File
	periods := map[string]bool{}
	kept = append(kept, sorted[0])
	for _, backup := range sorted[1:] {
		date := backup.Date.UTC()
		var period string
		switch {
		case date.After(allEnd):
			kept = append(kept, backup)
			continue
		case date.After(dailyEnd):
			period = "day " + date.Format("2006-01-02")
		case date.After(weeklyEnd):
			year, week := date.ISOWeek()
			period = fmt.Sprintf("week %d-%02d", year, week)
		case date.After(monthlyEnd):
			period = "month " + date.Format("2006-01")
		default:
			deleted = append(deleted, backup)
			continue
		}
		if periods[period] {
			deleted = append(deleted, backup)
			continue
		}
		periods[period] = true
		kept = append(kept, backup)
	}

	if r.MaxStorageMB > 0 {
		limit := int64(r.MaxStorageMB) * 1024 * 1024
		var total int64
		for _, backup := range kept {
			total += backup.Size
		}
		for total > limit && len(kept) > 1 {
			oldest := kept[len(kept)-1]
			kept = kept[:len(kept)-1]
			deleted = append(deleted, oldest)
			total -= oldest.Size
		}
	}
	slices.SortStableFunc(deleted, func(a, b File) int {
		return cmp.Or(a.Date.Compare(b.Date), cmp.Compare(a.Path, b.Path))
	})

	return deleted
}

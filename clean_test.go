package backup_test

import (
	"slices"
	"testing"
	"time"

	"go.laravel.com/eventtest"

	"github.com/crenspire/laravel-go-backup"
)

// at returns the path of a backup of shop made at the given UTC time.
func at(year int, month time.Month, day, hour int) string {
	return "shop/" + time.Date(year, month, day, hour, 0, 0, 0, time.UTC).Format("2006-01-02-15-04-05") + ".zip"
}

func TestRetentionThinsOutOlderBackups(t *testing.T) {
	retention := backup.Retention{KeepAllDays: 1, KeepDailyDays: 2, KeepWeeklyWeeks: 1, KeepMonthlyMonths: 1}
	file := func(path string) backup.File {
		date, err := time.Parse("2006-01-02-15-04-05", path[len("shop/"):len("shop/")+19])
		must(t, err)
		return backup.File{Path: path, Date: date, Size: 1}
	}
	var backups []backup.File
	for _, path := range []string{
		at(2026, 12, 15, 1),  // within a day: kept
		at(2026, 12, 14, 13), // within a day: kept
		at(2026, 12, 14, 1),  // newest of Dec 14: kept
		at(2026, 12, 13, 20), // newest of Dec 13: kept
		at(2026, 12, 13, 2),  // deleted
		at(2026, 12, 9, 1),   // newest of week 50: kept
		at(2026, 12, 8, 1),   // deleted
		at(2026, 11, 20, 1),  // newest of November: kept
		at(2026, 11, 10, 1),  // deleted
		at(2026, 10, 1, 1),   // older than every period: deleted
	} {
		backups = append(backups, file(path))
	}

	deleted := retention.Delete(now, backups)

	var paths []string
	for _, gone := range deleted {
		paths = append(paths, gone.Path)
	}
	want := []string{at(2026, 10, 1, 1), at(2026, 11, 10, 1), at(2026, 12, 8, 1), at(2026, 12, 13, 2)}
	if !slices.Equal(paths, want) {
		t.Fatalf("got deleted %v, want %v", paths, want)
	}
}

func TestRetentionDeletesTheOldestOverTheStorageLimit(t *testing.T) {
	retention := backup.Retention{KeepAllDays: 30, MaxStorageMB: 1}
	backups := []backup.File{
		{Path: "c", Date: now.Add(-1 * time.Hour), Size: 600 << 10},
		{Path: "b", Date: now.Add(-2 * time.Hour), Size: 600 << 10},
		{Path: "a", Date: now.Add(-3 * time.Hour), Size: 600 << 10},
	}

	deleted := retention.Delete(now, backups)

	if len(deleted) != 2 || deleted[0].Path != "a" || deleted[1].Path != "b" {
		t.Fatalf("got deleted %v, want a and b", deleted)
	}
	single := retention.Delete(now, backups[:1])
	equal(t, "deleted of one backup", len(single), 0)
}

func TestCleanDeletesWhatTheRetentionDoesNotKeep(t *testing.T) {
	client := newApp(t, map[string]string{
		"BACKUP_KEEP_ALL_DAYS":       "1",
		"BACKUP_KEEP_DAILY_DAYS":     "2",
		"BACKUP_KEEP_WEEKLY_WEEKS":   "1",
		"BACKUP_KEEP_MONTHLY_MONTHS": "1",
	})
	ctx := client.Context()
	kept := []string{at(2026, 12, 15, 1), at(2026, 12, 14, 13), at(2026, 12, 14, 1), at(2026, 12, 13, 20), at(2026, 12, 9, 1), at(2026, 11, 20, 1)}
	deleted := []string{at(2026, 12, 13, 2), at(2026, 12, 8, 1), at(2026, 11, 10, 1), at(2026, 10, 1, 1)}
	put(t, ctx, "backups", append(slices.Clone(kept), deleted...)...)
	put(t, ctx, "backups", "shop/notes.txt", "other-app/2020-01-01-00-00-00.zip")
	dispatched := eventtest.New(client)

	client.Command("backup:clean").
		AssertSuccessful().
		AssertErrorOutputContains("Deleted 4 backups from the backups disk; 6 are left.").
		AssertErrorOutputContains("Deleted 0 backups from the offsite disk; 0 are left.")

	disk := client.Disk("backups")
	for _, path := range kept {
		disk.AssertExists(path)
	}
	for _, path := range deleted {
		disk.AssertMissing(path)
	}
	disk.AssertExists("shop/notes.txt").AssertExists("other-app/2020-01-01-00-00-00.zip")
	dispatched.AssertDispatched(func(e backup.CleanupSucceeded) bool {
		return e.Disk == "backups" && len(e.Deleted) == 4 && e.Kept == 6 && e.Size == 6*3
	})
	dispatched.AssertDispatchedTimes[backup.CleanupSucceeded](2)
	dispatched.AssertNotDispatched[backup.CleanupFailed]()
}

// keepNothing is a strategy that deletes every backup.
type keepNothing struct{}

func (keepNothing) Delete(_ time.Time, backups []backup.File) []backup.File { return backups }

func TestCleanNeverDeletesTheNewestBackup(t *testing.T) {
	client := newAppWith(t, nil, func(cfg *backup.Config) { cfg.Strategy = keepNothing{} })
	ctx := client.Context()
	put(t, ctx, "backups", at(2026, 12, 15, 1), at(2026, 12, 14, 1))

	client.Command("backup:clean").AssertSuccessful()

	client.Disk("backups").AssertExists(at(2026, 12, 15, 1)).AssertMissing(at(2026, 12, 14, 1))
}

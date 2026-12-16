package backup_test

import (
	"strings"
	"testing"
	"time"

	"go.laravel.com/eventtest"
	"go.laravel.com/notificationtest"
	"go.laravel.com/storage"

	"github.com/crenspire/laravel-go-backup"
)

func TestMonitorReportsMissingAndOldBackups(t *testing.T) {
	client := newApp(t, map[string]string{"BACKUP_NOTIFY_MAIL": "ops@example.com"})
	ctx := client.Context()
	put(t, ctx, "backups", at(2026, 12, 15, 1))
	put(t, ctx, "offsite", at(2026, 12, 10, 1))
	dispatched := eventtest.New(client)
	sent := notificationtest.New(client)

	client.Command("backup:monitor").
		AssertExitCode(1).
		AssertErrorOutputContains("The backups on the backups disk are healthy.").
		AssertErrorOutputContains("The newest backup was made 2026-12-10 01:00:00 UTC, more than 1 day ago.")

	dispatched.AssertDispatchedTimes[backup.Unhealthy](1)
	dispatched.AssertDispatched(func(e backup.Unhealthy) bool { return e.Disk == "offsite" })
	sent.AssertSent(func(s notificationtest.Sent[backup.Notification]) bool {
		return s.Mail != nil && strings.Contains(s.Mail.Subject, "unhealthy")
	})

	client.Travel(48 * time.Hour)
	health := backup.From(ctx).Monitor(ctx)
	for _, disk := range health {
		if disk.Healthy() {
			t.Errorf("the %s disk is healthy two days after its last backup", disk.Disk)
		}
	}
}

func TestMonitorReportsAnEmptyDiskAndTooMuchStorage(t *testing.T) {
	client := newApp(t, map[string]string{"BACKUP_MONITOR_MAX_STORAGE_MB": "1"})
	ctx := client.Context()
	big := strings.Repeat("x", 2<<20)
	if err := storage.Use("backups").Put(ctx, at(2026, 12, 15, 1), []byte(big)); err != nil {
		t.Fatal(err)
	}

	health := backup.From(ctx).Monitor(ctx)

	equal(t, "disks", len(health), 2)
	equal(t, "backups problems", strings.Join(health[0].Problems, " "), "The backups use 2 MB, more than the limit of 1 MB.")
	equal(t, "offsite problems", strings.Join(health[1].Problems, " "), "There are no backups.")
}

func TestListShowsEachDisk(t *testing.T) {
	client := newApp(t, nil)
	ctx := client.Context()
	put(t, ctx, "backups", at(2026, 12, 15, 1), at(2026, 12, 14, 1))

	client.Command("backup:list").
		AssertSuccessful().
		AssertOutputContains("backups").
		AssertOutputContains("offsite").
		AssertOutputContains("11 hours ago")
	client.Command("backup:list --all").
		AssertSuccessful().
		AssertOutputContains(at(2026, 12, 14, 1))

	listed := backup.From(ctx).List(ctx)
	equal(t, "backups on backups", len(listed[0].Backups), 2)
	equal(t, "newest", listed[0].Backups[0].Path, at(2026, 12, 15, 1))
	equal(t, "size", listed[0].Size(), int64(6))
	equal(t, "backups on offsite", len(listed[1].Backups), 0)
}

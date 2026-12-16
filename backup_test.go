package backup_test

import (
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/crenspire/laravel-go-backup"
)

func TestConfigComesFromTheEnvironment(t *testing.T) {
	client := newApp(t, map[string]string{
		"BACKUP_PATHS":                "storage/app,public/uploads",
		"BACKUP_EXCLUDE":              "*.log",
		"BACKUP_KEEP_ALL_DAYS":        "3",
		"BACKUP_MAX_STORAGE_MB":       "100",
		"BACKUP_DUMP_TIMEOUT":         "900",
		"BACKUP_NOTIFY_MAIL":          "ops@example.com, cto@example.com",
		"BACKUP_ENCRYPTION_KEY":       testKey,
		"BACKUP_SCHEDULE_RUN":         "true",
		"BACKUP_RUN_AT":               "02:15",
		"BACKUP_MONITOR_MAX_AGE_DAYS": "2",
	})

	cfg := backup.From(client.Context()).Config()

	equal(t, "name", cfg.Name, "shop")
	equal(t, "disks", strings.Join(cfg.Disks, ","), "backups,offsite")
	equal(t, "databases", strings.Join(cfg.Databases, ","), "default")
	equal(t, "paths", strings.Join(cfg.Paths, ","), "storage/app,public/uploads")
	equal(t, "keep all days", cfg.Retention.KeepAllDays, 3)
	equal(t, "keep daily days", cfg.Retention.KeepDailyDays, 16)
	equal(t, "max storage", cfg.Retention.MaxStorageMB, 100)
	equal(t, "dump timeout", cfg.DumpTimeout.String(), "15m0s")
	equal(t, "notify", strings.Join(cfg.NotifyMail, ","), "ops@example.com,cto@example.com")
	equal(t, "max age", cfg.MaxAge.Hours(), 48.0)
	equal(t, "run at", cfg.RunAt, "02:15")
}

func TestScheduledTasksAreToggledByTheEnvironment(t *testing.T) {
	client := newApp(t, map[string]string{"BACKUP_SCHEDULE_RUN": "true", "BACKUP_SCHEDULE_MONITOR": "true"})

	client.Command("schedule:list").
		AssertSuccessful().
		AssertOutputContains("backup:run").
		AssertOutputContains("backup:monitor").
		AssertOutputMissing("backup:clean")

	off := newApp(t, nil)
	off.Command("schedule:list").AssertSuccessful().AssertOutputMissing("backup:run")
}

func TestABadSettingStopsTheApplication(t *testing.T) {
	for _, test := range []struct {
		vars map[string]string
		want string
	}{
		{map[string]string{"BACKUP_DISKS": "nowhere"}, `the disk "nowhere"`},
		{map[string]string{"BACKUP_DATABASES": "reporting"}, `the connection "reporting"`},
		{map[string]string{"BACKUP_NAME": "a/b"}, "without slashes"},
		{map[string]string{"BACKUP_ENCRYPTION_KEY": "too-short"}, "AES-256 needs 32"},
		{map[string]string{"BACKUP_RUN_AT": "25:00"}, "isn't a time of day"},
		{map[string]string{"BACKUP_KEEP_DAILY_DAYS": "-1"}, "BACKUP_KEEP_DAILY_DAYS can't be negative"},
	} {
		env := map[string]string{"BACKUP_DATABASES": "default"}
		for name, value := range test.vars {
			env[name] = value
		}
		cfg := laraveltest.Config()
		cfg.Database.URL = "sqlite::memory:"
		_, err := laravel.New(laravel.Options{
			Config:   cfg,
			Env:      config.NewEnv(env),
			Drivers:  []db.Driver{sqlite.Driver},
			Packages: []laravel.Package{backup.New()},
		})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("with %v: got %v, want an error about %q", test.vars, err, test.want)
		}
	}
}

func TestNothingToBackUpStopsTheApplication(t *testing.T) {
	cfg := laraveltest.Config()
	cfg.Database.URL = "sqlite::memory:"
	_, err := laravel.New(laravel.Options{
		Config:  cfg,
		Env:     config.NewEnv(map[string]string{}),
		Drivers: []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{backup.New(func(cfg *backup.Config) {
			cfg.Databases = nil
			cfg.Paths = nil
		})},
	})
	if err == nil || !strings.Contains(err.Error(), "nothing to back up") {
		t.Errorf("got %v, want an error about %q", err, "nothing to back up")
	}
}
